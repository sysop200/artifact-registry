package repository

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"artifact-registry/internal/database"
	"artifact-registry/internal/httpclient"
	"artifact-registry/internal/security"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

type actorCtxKey struct{}

// Actor описывает инициатора HTTP-операции в репозитории.
type Actor struct {
	Username string
	ClientIP string
}

// ActorFromContext возвращает инициатора запроса, добавленного HTTPBridge.
func ActorFromContext(ctx context.Context) Actor {
	if a, ok := ctx.Value(actorCtxKey{}).(Actor); ok {
		return a
	}
	return Actor{Username: "anonymous"}
}

func extractRemoteIP(r *http.Request) string {
	if ip := security.ClientIPFromContext(r.Context()); ip != "" {
		return ip
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// PrincipalExtractor извлекает текущего субъекта из контекста HTTP-запроса.
type PrincipalExtractor func(r *http.Request) *security.Principal

// RoutingChecker проверяет, разрешён ли запрос правилом маршрутизации proxy-репозитория.
type RoutingChecker interface {
	Check(ruleID *uuid.UUID, pathWithQuery string) bool
}

// HTTPBridge обслуживает протокольный маршрут /repository/{repoName}/{path...}.
type HTTPBridge struct {
	rt        *PluginRuntime
	db        *database.DB
	principal PrincipalExtractor
	routing   RoutingChecker
}

func NewHTTPBridge(rt *PluginRuntime, db *database.DB, principalFn PrincipalExtractor, routing RoutingChecker) *HTTPBridge {
	return &HTTPBridge{
		rt:        rt,
		db:        db,
		principal: principalFn,
		routing:   routing,
	}
}

// hasPathTraversal проверяет сегменты raw/decoded путей на "..", backslash и control-символы.
func hasPathTraversal(candidates ...string) bool {
	for _, raw := range candidates {
		if raw == "" {
			continue
		}
		if hasTraversalSegments(raw) {
			return true
		}
	}
	return false
}

func hasTraversalSegments(raw string) bool {
	if strings.ContainsRune(raw, 0) || strings.Contains(raw, "\\") {
		return true
	}
	for _, seg := range strings.Split(raw, "/") {
		if seg == ".." {
			return true
		}
		if strings.ContainsRune(seg, '%') {
			unescaped, err := url.PathUnescape(seg)
			if err != nil {
				continue
			}
			if strings.ContainsRune(unescaped, 0) || strings.Contains(unescaped, "\\") {
				return true
			}
			for _, sub := range strings.Split(unescaped, "/") {
				if sub == ".." {
					return true
				}
			}
		}
	}
	return false
}

// ServeHTTP реализует единый конвейер ТЗ §4.1.1 для /repository/{repoName}/{path...}.
func (h *HTTPBridge) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// 1. Заголовки безопасности для артефактов
	w.Header().Set("Content-Security-Policy", "sandbox")
	w.Header().Set("X-Content-Type-Options", "nosniff")

	repoName := chi.URLParam(r, "repoName")
	rawPath := chi.URLParam(r, "*")
	if repoName == "" {
		http.NotFound(w, r)
		return
	}

	// Защита от path traversal по сегментам пути (допускает легитимные имена вида file..name.zip)
	if hasPathTraversal(r.URL.RawPath, r.URL.Path, rawPath) {
		http.Error(w, "invalid path", http.StatusBadRequest)
		return
	}
	cleanPath, err := NormalizeAssetPath(rawPath)
	if err != nil {
		http.Error(w, "invalid path", http.StatusBadRequest)
		return
	}

	repo, err := h.rt.Manager.Get(repoName)
	if err != nil {
		http.NotFound(w, r)
		return
	}

	// 2. RBAC проверка ar:repository-view:<format>:<repo>:<action>
	// Исключение: npm login (PUT /-/user/org.couchdb.user:<name>) передаёт учётные данные в теле JSON
	isNPMLogin := repo.Format == "npm" && r.Method == http.MethodPut && strings.HasPrefix(cleanPath, "-/user/org.couchdb.user:")
	action := methodToRBACAction(r.Method)
	reqPerm := fmt.Sprintf("ar:repository-view:%s:%s:%s", repo.Format, repo.Name, action)
	p := h.principal(r)
	if !isNPMLogin && (p == nil || !p.HasPermission(reqPerm)) {
		if p == nil || p.Anonymous {
			w.Header().Set("WWW-Authenticate", `Basic realm="Artifact Registry"`)
			http.Error(w, "authentication required", http.StatusUnauthorized)
			return
		}
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}

	// 3. Проверка online и Read-Only Freeze
	if !repo.Online {
		http.Error(w, "repository is offline", http.StatusServiceUnavailable)
		return
	}
	isWrite := r.Method == http.MethodPut || r.Method == http.MethodPost || r.Method == http.MethodPatch || r.Method == http.MethodDelete
	if isWrite && repo.Type == TypeMirroring {
		http.Error(w, "mirroring repository is read-only for clients", http.StatusForbidden)
		return
	}
	if isWrite && h.db.Freeze.IsFrozen() {
		http.Error(w, "system is in read-only (frozen) mode", http.StatusServiceUnavailable)
		return
	}

	// 3.5. Проверка Routing Rules (для proxy-репозиториев)
	if repo.Type == TypeProxy && repo.RoutingRuleID != nil && h.routing != nil {
		checkPath := "/" + cleanPath
		if r.URL.RawQuery != "" {
			checkPath += "?" + r.URL.RawQuery
		}
		if !h.routing.Check(repo.RoutingRuleID, checkPath) {
			http.Error(w, "blocked by repository routing rule", http.StatusForbidden)
			return
		}
	}

	// 4. Режим диагностики (?describe=json — только для администраторов)
	if r.URL.Query().Get("describe") == "json" {
		adminPerm := fmt.Sprintf("ar:repository-admin:%s:%s:read", repo.Format, repo.Name)
		if !p.HasPermission(adminPerm) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		h.writeDescribe(w, r, repo, cleanPath)
		return
	}

	// 5. Делегирование плагину формата
	plugin, ok := h.rt.Manager.Registry().Get(repo.Format)
	if !ok {
		http.Error(w, "format plugin not available", http.StatusInternalServerError)
		return
	}
	actorName := "anonymous"
	if p != nil {
		actorName = p.Username
	}
	ctx := context.WithValue(r.Context(), actorCtxKey{}, Actor{
		Username: actorName,
		ClientIP: extractRemoteIP(r),
	})
	plugin.HandleHTTP(w, r.WithContext(ctx), repo, cleanPath, h.rt)
}

func methodToRBACAction(method string) string {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return "read"
	case http.MethodPut, http.MethodPost, http.MethodPatch:
		return "add"
	case http.MethodDelete:
		return "delete"
	default:
		return "read"
	}
}

func (h *HTTPBridge) writeDescribe(w http.ResponseWriter, r *http.Request, repo *Repository, cleanPath string) {
	ab, _ := h.rt.Content.GetAssetByPath(r.Context(), repo.ID, cleanPath)
	resp := map[string]any{
		"repository": map[string]any{
			"name":        repo.Name,
			"format":      repo.Format,
			"type":        repo.Type,
			"online":      repo.Online,
			"blob_store":  repo.BlobStoreName,
			"cache_token": repo.CacheToken,
		},
		"request": map[string]any{
			"method":          r.Method,
			"normalized_path": cleanPath,
			"query":           r.URL.RawQuery,
		},
		"cached_asset_found": ab != nil,
	}
	if ab != nil {
		resp["asset"] = ab.Asset
	}
	if repo.ProxyStatus != nil {
		resp["proxy_status"] = repo.ProxyStatus
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(resp)
}

// ServeOptions настраивает отдачу файла клиенту.
type ServeOptions struct {
	ContentDisposition string // INLINE | ATTACHMENT | ""
}

// ServeAsset отдаёт ассет потоково с поддержкой ETag, Last-Modified, 304, 412, Range (206 Partial Content) и HEAD.
func ServeAsset(w http.ResponseWriter, r *http.Request, rt *PluginRuntime, ab *AssetWithBlob, opts ServeOptions) {
	etag := fmt.Sprintf(`"%s"`, ab.Blob.Checksums.SHA256)
	if ab.Blob.Checksums.SHA256 == "" {
		etag = fmt.Sprintf(`"%s"`, ab.Blob.ID.String())
	}
	lastMod := ab.Asset.UpdatedAt.UTC().Truncate(time.Second)

	// Проверка условных заголовков (If-Match / If-Unmodified-Since -> 412)
	if im := strings.TrimSpace(r.Header.Get("If-Match")); im != "" && im != "*" && im != etag {
		w.WriteHeader(http.StatusPreconditionFailed)
		return
	}
	if ius := strings.TrimSpace(r.Header.Get("If-Unmodified-Since")); ius != "" {
		if t, err := http.ParseTime(ius); err == nil && lastMod.After(t) {
			w.WriteHeader(http.StatusPreconditionFailed)
			return
		}
	}

	w.Header().Set("ETag", etag)
	w.Header().Set("Last-Modified", lastMod.Format(http.TimeFormat))
	w.Header().Set("Accept-Ranges", "bytes")
	ct := ab.Blob.ContentType
	if ct == "" {
		ct = "application/octet-stream"
	}
	w.Header().Set("Content-Type", ct)
	if ab.Blob.Checksums.SHA256 != "" {
		w.Header().Set("X-Checksum-SHA256", ab.Blob.Checksums.SHA256)
	}
	if ab.Blob.Checksums.SHA1 != "" {
		w.Header().Set("X-Checksum-SHA1", ab.Blob.Checksums.SHA1)
	}
	if ab.Blob.Checksums.MD5 != "" {
		w.Header().Set("X-Checksum-MD5", ab.Blob.Checksums.MD5)
	}
	if opts.ContentDisposition != "" {
		disp := strings.ToLower(opts.ContentDisposition)
		if disp == "attachment" || disp == "inline" {
			w.Header().Set("Content-Disposition", fmt.Sprintf(`%s; filename=%q`, disp, filepath.Base(ab.Asset.Path)))
		}
	}

	// Проверка кэш-заголовков (If-None-Match / If-Modified-Since -> 304)
	if inm := strings.TrimSpace(r.Header.Get("If-None-Match")); inm != "" {
		if inm == "*" || strings.Contains(inm, etag) {
			w.WriteHeader(http.StatusNotModified)
			return
		}
	} else if ims := strings.TrimSpace(r.Header.Get("If-Modified-Since")); ims != "" {
		if t, err := http.ParseTime(ims); err == nil && !lastMod.After(t) {
			w.WriteHeader(http.StatusNotModified)
			return
		}
	}

	totalSize := ab.Blob.BlobSize
	if r.Method == http.MethodHead {
		w.Header().Set("Content-Length", strconv.FormatInt(totalSize, 10))
		w.WriteHeader(http.StatusOK)
		return
	}

	// Асинхронно фиксируем время последнего скачивания
	rt.Content.TouchLastDownloaded(ab.Asset.ID)

	// Поддержка Range: bytes=start-end (206 Partial Content)
	if rangeHdr := strings.TrimSpace(r.Header.Get("Range")); rangeHdr != "" {
		start, end, ok := parseSingleByteRange(rangeHdr, totalSize)
		if !ok {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", totalSize))
			w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
			return
		}
		length := end - start + 1
		rc, _, err := rt.Content.OpenAssetBlobRange(r.Context(), ab, start, length)
		if err != nil {
			http.Error(w, "failed to open blob range", http.StatusInternalServerError)
			return
		}
		defer func() { _ = rc.Close() }()

		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, totalSize))
		w.Header().Set("Content-Length", strconv.FormatInt(length, 10))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = io.Copy(w, rc)
		return
	}

	rc, _, err := rt.Content.OpenAssetBlob(r.Context(), ab)
	if err != nil {
		http.Error(w, "failed to open blob", http.StatusInternalServerError)
		return
	}
	defer func() { _ = rc.Close() }()

	w.Header().Set("Content-Length", strconv.FormatInt(totalSize, 10))
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, rc)
}

func parseSingleByteRange(hdr string, totalSize int64) (start, end int64, ok bool) {
	if totalSize <= 0 || !strings.HasPrefix(hdr, "bytes=") {
		return 0, 0, false
	}
	spec := strings.TrimSpace(strings.TrimPrefix(hdr, "bytes="))
	// Поддерживаем одиночный диапазон (стандартно для apt/curl/wget)
	if strings.Contains(spec, ",") {
		return 0, 0, false
	}
	sStr, eStr, found := strings.Cut(spec, "-")
	if !found {
		return 0, 0, false
	}
	sStr = strings.TrimSpace(sStr)
	eStr = strings.TrimSpace(eStr)

	if sStr == "" {
		// Suffix range: bytes=-500
		n, err := strconv.ParseInt(eStr, 10, 64)
		if err != nil || n <= 0 {
			return 0, 0, false
		}
		if n > totalSize {
			n = totalSize
		}
		return totalSize - n, totalSize - 1, true
	}
	s, err := strconv.ParseInt(sStr, 10, 64)
	if err != nil || s < 0 || s >= totalSize {
		return 0, 0, false
	}
	if eStr == "" {
		return s, totalSize - 1, true
	}
	e, err := strconv.ParseInt(eStr, 10, 64)
	if err != nil || e < s {
		return 0, 0, false
	}
	if e >= totalSize {
		e = totalSize - 1
	}
	return s, e, true
}

// WriteDomainHTTPError переводит доменные ошибки репозитория в корректный HTTP-статус.
func WriteDomainHTTPError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrAssetNotFound), errors.Is(err, ErrRepositoryNotFound):
		http.Error(w, err.Error(), http.StatusNotFound)
	case errors.Is(err, ErrWriteDenied),
		errors.Is(err, httpclient.ErrSSRFBlocked),
		errors.Is(err, httpclient.ErrMetadataAccess):
		http.Error(w, err.Error(), http.StatusForbidden)
	case errors.Is(err, ErrAssetAlreadyExists):
		http.Error(w, err.Error(), http.StatusConflict)
	case errors.Is(err, ErrPayloadTooLarge):
		http.Error(w, err.Error(), http.StatusRequestEntityTooLarge)
	case errors.Is(err, ErrQuotaExceeded):
		http.Error(w, err.Error(), http.StatusInsufficientStorage)
	case errors.Is(err, ErrInvalidPath), errors.Is(err, ErrInvalidConfiguration):
		http.Error(w, err.Error(), http.StatusBadRequest)
	case errors.Is(err, ErrRepositoryOffline), errors.Is(err, database.ErrReadOnlyFrozen):
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
	case errors.Is(err, ErrUpstreamUnavailable):
		http.Error(w, err.Error(), http.StatusBadGateway)
	default:
		http.Error(w, "internal server error", http.StatusInternalServerError)
	}
}
