package npm

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"artifact-registry/internal/domain"
	"artifact-registry/internal/infrastructure/database"
	"artifact-registry/internal/infrastructure/storage"
	"artifact-registry/internal/security/audit"
	"artifact-registry/internal/security/rbac"
	"artifact-registry/internal/transport/http/middleware"
	"artifact-registry/pkg/singleflight"

	"github.com/google/uuid"
)

var (
	// Валидация имен пакетов NPM (поддержка обычных "lodash" и scoped "@types/node" пакетов)
	validNPMPackageRegex = regexp.MustCompile(`^(@[a-z0-9-~][a-z0-9-._~]*/)?[a-z0-9-~][a-z0-9-._~]*$`)
	validTarballRegex    = regexp.MustCompile(`^[a-zA-Z0-9._-]+\.tgz$`)
)

// Handler реализует протокол NPM Registry (Hosted и Proxy режимы).
type Handler struct {
	db         *database.PostgresDB
	blobStore  storage.BlobStore
	enforcer   *rbac.Enforcer
	auditLog   *audit.Logger
	httpClient *http.Client
	sfGroup    *singleflight.Group[string]
}

// NewHandler инициализирует обработчик NPM-реестра.
func NewHandler(
	db *database.PostgresDB,
	blobStore storage.BlobStore,
	enforcer *rbac.Enforcer,
	auditLog *audit.Logger,
) *Handler {
	return &Handler{
		db:        db,
		blobStore: blobStore,
		enforcer:  enforcer,
		auditLog:  auditLog,
		httpClient: &http.Client{
			Timeout: 5 * time.Minute,
		},
		sfGroup: singleflight.NewGroup[string](),
	}
}

// ServeHTTP обрабатывает запросы по префиксу /npm/{repoKey}/...
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	trimmed := strings.TrimPrefix(r.URL.Path, "/npm/")
	slashIdx := strings.IndexByte(trimmed, '/')
	if slashIdx <= 0 {
		writeNPMError(w, http.StatusNotFound, "репозиторий npm не указан в пути")
		return
	}

	repoKey := trimmed[:slashIdx]
	rest := trimmed[slashIdx+1:]

	// Поддержка URL-кодированного слеша для scoped-пакетов (@scope%2fpkg -> @scope/pkg)
	if decoded, err := url.PathUnescape(rest); err == nil {
		rest = decoded
	}

	repo, err := h.db.GetRepositoryByKey(r.Context(), repoKey)
	if err != nil || repo.Format != "npm" {
		writeNPMError(w, http.StatusNotFound, "npm-репозиторий не найден")
		return
	}

	// Проверяем, является ли запрос скачиванием .tgz архива: {pkgName}/-/{tarball}.tgz
	if idx := strings.LastIndex(rest, "/-/"); idx > 0 {
		pkgName := rest[:idx]
		tarballFile := rest[idx+len("/-/"):]
		h.handleTarballDownload(w, r, repo, pkgName, tarballFile)
		return
	}

	// Иначе это работа с метаданными пакета (GET метаданных или PUT публикации)
	pkgName := strings.TrimSuffix(rest, "/")
	if !validNPMPackageRegex.MatchString(pkgName) {
		writeNPMError(w, http.StatusBadRequest, "некорректное имя npm-пакета")
		return
	}

	switch r.Method {
	case http.MethodGet:
		h.handleGetPackageMetadata(w, r, repo, pkgName)
	case http.MethodPut:
		h.handlePublishPackage(w, r, repo, pkgName)
	default:
		writeNPMError(w, http.StatusMethodNotAllowed, "метод не поддерживается")
	}
}

// publishPayload отражает структуру JSON-документа, отправляемого командой `npm publish`.
type publishPayload struct {
	Name        string                       `json:"name"`
	DistTags    map[string]string            `json:"dist-tags"`
	Versions    map[string]map[string]any    `json:"versions"`
	Attachments map[string]publishAttachment `json:"_attachments"`
}

type publishAttachment struct {
	ContentType string `json:"content_type"`
	Data        string `json:"data"`
	Length      int64  `json:"length"`
}

// handlePublishPackage обрабатывает публикацию пакета (`npm publish`) в Hosted-репозиторий.
func (h *Handler) handlePublishPackage(w http.ResponseWriter, r *http.Request, repo *domain.Repository, pkgName string) {
	if repo.Type != domain.RepoTypeHosted {
		writeNPMError(w, http.StatusMethodNotAllowed, "публикация разрешена только в hosted-репозиторий")
		return
	}

	actor := middleware.GetActor(r.Context())
	if err := h.enforcer.Authorize(actor, rbac.PermWrite, repo); err != nil {
		w.Header().Set("WWW-Authenticate", `Basic realm="Artifact Registry NPM"`)
		writeNPMError(w, http.StatusUnauthorized, err.Error())
		return
	}

	var payload publishPayload
	if err := json.NewDecoder(io.LimitReader(r.Body, 64*1024*1024)).Decode(&payload); err != nil {
		writeNPMError(w, http.StatusBadRequest, "некорректный JSON-манифест публикации npm")
		return
	}

	if len(payload.Versions) == 0 || len(payload.Attachments) == 0 {
		writeNPMError(w, http.StatusBadRequest, "отсутствуют версии или вложения пакета")
		return
	}

	// Определяем dist-tag (по умолчанию "latest")
	tagByVersion := make(map[string]string)
	for tag, ver := range payload.DistTags {
		tagByVersion[ver] = tag
	}

	baseURL := resolveBaseRequestURL(r)

	for version, verMeta := range payload.Versions {
		tarballFile := fmt.Sprintf("%s-%s.tgz", shortPackageName(pkgName), version)
		att, ok := payload.Attachments[tarballFile]
		if !ok {
			// Берем первое доступное вложение, если имя в ключе отличается
			for k, v := range payload.Attachments {
				tarballFile = k
				att = v
				break
			}
		}

		rawTarball, err := base64.StdEncoding.DecodeString(att.Data)
		if err != nil {
			writeNPMError(w, http.StatusBadRequest, "ошибка декодирования base64 вложения тарбола")
			return
		}

		sha256Hex, md5Hex, sizeBytes, err := h.blobStore.Put(r.Context(), bytes.NewReader(rawTarball), "")
		if err != nil {
			writeNPMError(w, http.StatusInternalServerError, "ошибка сохранения архива пакета в хранилище")
			return
		}

		// Обновляем URL скачивания в объекте dist.tarball
		tarballURL := fmt.Sprintf("%s/npm/%s/%s/-/%s", baseURL, repo.Key, pkgName, tarballFile)
		if distObj, ok := verMeta["dist"].(map[string]any); ok {
			distObj["tarball"] = tarballURL
		} else {
			verMeta["dist"] = map[string]any{
				"tarball": tarballURL,
			}
		}

		metaBytes, err := json.Marshal(verMeta)
		if err != nil {
			writeNPMError(w, http.StatusInternalServerError, "ошибка сериализации метаданных версии")
			return
		}

		distTag := tagByVersion[version]
		if distTag == "" {
			distTag = "latest"
		}

		pkgRecord := &database.NPMPackageVersion{
			RepositoryID:    repo.ID,
			PackageName:     pkgName,
			Version:         version,
			DistTag:         distTag,
			TarballFilename: tarballFile,
			BlobSHA256:      sha256Hex,
			MetadataJSON:    metaBytes,
		}

		if err := h.db.SaveNPMPackageVersion(r.Context(), pkgRecord, repo.IsImmutable); err != nil {
			if errors.Is(err, domain.ErrArtifactAlreadyExists) {
				writeNPMError(w, http.StatusConflict, fmt.Sprintf("версия %s@%s уже существует (репозиторий immutable)", pkgName, version))
				return
			}
			writeNPMError(w, http.StatusInternalServerError, "ошибка сохранения метаданных пакета в БД")
			return
		}

		art := &domain.Artifact{
			ID:          uuid.New(),
			SHA256:      sha256Hex,
			MD5:         md5Hex,
			SizeBytes:   sizeBytes,
			StoragePath: sha256Hex,
		}
		_ = h.db.LinkArtifactToRepository(r.Context(), repo.ID, fmt.Sprintf("%s/-/%s", pkgName, tarballFile), art)

		h.auditLog.Log(domain.AuditEvent{
			ActorID:        actor.UserID,
			ActorUsername:  actor.Username,
			Action:         domain.AuditActionUpload,
			RepositoryKey:  repo.Key,
			ArtifactSHA256: sha256Hex,
			Path:           fmt.Sprintf("%s@%s", pkgName, version),
			ClientIP:       extractClientIP(r),
			UserAgent:      r.UserAgent(),
		})
	}

	writeNPMJSON(w, http.StatusCreated, map[string]any{"ok": true, "success": true})
}

// handleGetPackageMetadata возвращает JSON-описание пакета для `npm install` / `npm view`.
func (h *Handler) handleGetPackageMetadata(w http.ResponseWriter, r *http.Request, repo *domain.Repository, pkgName string) {
	actor := middleware.GetActor(r.Context())
	if err := h.enforcer.Authorize(actor, rbac.PermRead, repo); err != nil {
		w.Header().Set("WWW-Authenticate", `Basic realm="Artifact Registry NPM"`)
		writeNPMError(w, http.StatusUnauthorized, err.Error())
		return
	}

	// Режим Proxy: запрашиваем метаданные из upstream и подменяем ссылки dist.tarball на наш реестр
	if repo.Type == domain.RepoTypeProxy {
		h.proxyPackageMetadata(w, r, repo, pkgName)
		return
	}

	// Режим Hosted: собираем манифест из сохраненных версий в БД
	versions, err := h.db.ListNPMPackageVersions(r.Context(), repo.ID, pkgName)
	if err != nil {
		writeNPMError(w, http.StatusInternalServerError, "ошибка чтения метаданных пакета")
		return
	}
	if len(versions) == 0 {
		writeNPMError(w, http.StatusNotFound, "пакет не найден")
		return
	}

	baseURL := resolveBaseRequestURL(r)
	versionsMap := make(map[string]any, len(versions))
	distTags := make(map[string]string)

	for _, v := range versions {
		var verObj map[string]any
		if err := json.Unmarshal(v.MetadataJSON, &verObj); err == nil {
			// Гарантируем актуальный URL скачивания для текущего хоста
			if distObj, ok := verObj["dist"].(map[string]any); ok {
				distObj["tarball"] = fmt.Sprintf("%s/npm/%s/%s/-/%s", baseURL, repo.Key, pkgName, v.TarballFilename)
			}
			versionsMap[v.Version] = verObj
		}
		if v.DistTag != "" {
			distTags[v.DistTag] = v.Version
		}
	}

	doc := map[string]any{
		"name":      pkgName,
		"dist-tags": distTags,
		"versions":  versionsMap,
	}

	writeNPMJSON(w, http.StatusOK, doc)
}

// proxyPackageMetadata запрашивает метаданные из upstream NPM и переписывает ссылки на архивы.
func (h *Handler) proxyPackageMetadata(w http.ResponseWriter, r *http.Request, repo *domain.Repository, pkgName string) {
	targetURL, err := buildSafeNPMURL(repo.UpstreamURL, pkgName)
	if err != nil {
		writeNPMError(w, http.StatusBadGateway, "некорректный upstream URL")
		return
	}

	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, targetURL, nil) // #nosec G107 G704 -- Базовый URL задан администратором, имя пакета прошло строгую валидацию
	if err != nil {
		writeNPMError(w, http.StatusInternalServerError, "ошибка формирования upstream-запроса")
		return
	}
	req.Header.Set("Accept", "application/json")

	resp, err := h.httpClient.Do(req) // #nosec G107 G704 -- Запрос строго к настроенному upstream-реестру NPM
	if err != nil {
		writeNPMError(w, http.StatusBadGateway, "upstream-реестр NPM недоступен")
		return
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusNotFound {
		writeNPMError(w, http.StatusNotFound, "пакет не найден в upstream")
		return
	}
	if resp.StatusCode != http.StatusOK {
		writeNPMError(w, http.StatusBadGateway, fmt.Sprintf("upstream вернул статус %d", resp.StatusCode))
		return
	}

	var doc map[string]any
	if err := json.NewDecoder(io.LimitReader(resp.Body, 32*1024*1024)).Decode(&doc); err != nil {
		writeNPMError(w, http.StatusBadGateway, "ошибка разбора ответа от upstream NPM")
		return
	}

	// Переписываем dist.tarball во всех версиях, чтобы клиент скачивал архивы через наш реестр
	baseURL := resolveBaseRequestURL(r)
	if versionsMap, ok := doc["versions"].(map[string]any); ok {
		for _, rawVer := range versionsMap {
			if verObj, ok := rawVer.(map[string]any); ok {
				if distObj, ok := verObj["dist"].(map[string]any); ok {
					if origTarball, ok := distObj["tarball"].(string); ok {
						if lastSlash := strings.LastIndexByte(origTarball, '/'); lastSlash >= 0 {
							filename := origTarball[lastSlash+1:]
							distObj["tarball"] = fmt.Sprintf("%s/npm/%s/%s/-/%s", baseURL, repo.Key, pkgName, filename)
						}
					}
				}
			}
		}
	}

	writeNPMJSON(w, http.StatusOK, doc)
}

// handleTarballDownload отдает .tgz архив пакета (из локального хранилища или через proxy-кэш).
func (h *Handler) handleTarballDownload(w http.ResponseWriter, r *http.Request, repo *domain.Repository, pkgName, tarballFile string) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeNPMError(w, http.StatusMethodNotAllowed, "метод не поддерживается")
		return
	}

	if !validNPMPackageRegex.MatchString(pkgName) || !validTarballRegex.MatchString(tarballFile) {
		writeNPMError(w, http.StatusBadRequest, "некорректное имя пакета или архива")
		return
	}

	actor := middleware.GetActor(r.Context())
	if err := h.enforcer.Authorize(actor, rbac.PermRead, repo); err != nil {
		w.Header().Set("WWW-Authenticate", `Basic realm="Artifact Registry NPM"`)
		writeNPMError(w, http.StatusUnauthorized, err.Error())
		return
	}

	logicalPath := fmt.Sprintf("%s/-/%s", pkgName, tarballFile)

	// 1. Проверяем наличие архива в локальных артефактах репозитория
	art, err := h.db.GetArtifactByPath(r.Context(), repo.ID, logicalPath)
	if err != nil && repo.Type == domain.RepoTypeProxy {
		// 2. При отсутствии в Proxy-репозитории — скачиваем и кэшируем из upstream с singleflight
		sfKey := fmt.Sprintf("npm-tgz:%s:%s", repo.Key, logicalPath)
		_, sfErr := h.sfGroup.Do(sfKey, func() (string, error) {
			if existing, _ := h.db.GetArtifactByPath(r.Context(), repo.ID, logicalPath); existing != nil {
				return existing.SHA256, nil
			}

			upstreamTarballURL, urlErr := buildSafeNPMURL(repo.UpstreamURL, pkgName, "-", tarballFile)
			if urlErr != nil {
				return "", urlErr
			}

			upReq, reqErr := http.NewRequestWithContext(r.Context(), http.MethodGet, upstreamTarballURL, nil) // #nosec G107 G704 -- URL провалидирован через validNPMPackageRegex и validTarballRegex
			if reqErr != nil {
				return "", reqErr
			}

			upResp, doErr := h.httpClient.Do(upReq) // #nosec G107 G704 -- Скачивание тарбола из настроенного upstream NPM
			if doErr != nil {
				return "", doErr
			}
			defer func() { _ = upResp.Body.Close() }()

			if upResp.StatusCode == http.StatusNotFound {
				return "", domain.ErrArtifactNotFound
			}
			if upResp.StatusCode != http.StatusOK {
				return "", fmt.Errorf("upstream tarball returned status %d", upResp.StatusCode)
			}

			sha256Hex, md5Hex, sizeBytes, putErr := h.blobStore.Put(r.Context(), upResp.Body, "")
			if putErr != nil {
				return "", putErr
			}

			cachedArt := &domain.Artifact{
				ID:          uuid.New(),
				SHA256:      sha256Hex,
				MD5:         md5Hex,
				SizeBytes:   sizeBytes,
				StoragePath: sha256Hex,
			}
			if linkErr := h.db.LinkArtifactToRepository(r.Context(), repo.ID, logicalPath, cachedArt); linkErr != nil {
				return "", linkErr
			}

			return sha256Hex, nil
		})

		if sfErr != nil {
			if errors.Is(sfErr, domain.ErrArtifactNotFound) {
				writeNPMError(w, http.StatusNotFound, "архив пакета не найден в upstream")
				return
			}
			writeNPMError(w, http.StatusBadGateway, fmt.Sprintf("ошибка кэширования архива из upstream: %v", sfErr))
			return
		}

		art, err = h.db.GetArtifactByPath(r.Context(), repo.ID, logicalPath)
	}

	if err != nil {
		if errors.Is(err, domain.ErrArtifactNotFound) {
			writeNPMError(w, http.StatusNotFound, "архив пакета не найден")
			return
		}
		writeNPMError(w, http.StatusInternalServerError, "ошибка поиска архива")
		return
	}

	stream, size, err := h.blobStore.Get(r.Context(), art.SHA256)
	if err != nil {
		writeNPMError(w, http.StatusNotFound, "файл блоба отсутствует в хранилище")
		return
	}
	defer func() { _ = stream.Close() }()

	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	w.Header().Set("X-Checksum-Sha256", art.SHA256)
	w.WriteHeader(http.StatusOK)

	if r.Method == http.MethodGet {
		_, _ = io.Copy(w, stream)
		h.auditLog.Log(domain.AuditEvent{
			ActorID:        actor.UserID,
			ActorUsername:  actor.Username,
			Action:         domain.AuditActionDownload,
			RepositoryKey:  repo.Key,
			ArtifactSHA256: art.SHA256,
			Path:           logicalPath,
			ClientIP:       extractClientIP(r),
			UserAgent:      r.UserAgent(),
		})
	}
}

func buildSafeNPMURL(rawBaseURL string, segments ...string) (string, error) {
	parsedBase, err := url.Parse(strings.TrimSpace(rawBaseURL))
	if err != nil {
		return "", fmt.Errorf("invalid upstream base url: %w", err)
	}
	if parsedBase.Scheme != "http" && parsedBase.Scheme != "https" {
		return "", fmt.Errorf("unsupported upstream scheme: %s", parsedBase.Scheme)
	}
	if parsedBase.Host == "" {
		return "", errors.New("empty upstream host")
	}

	joined, err := url.JoinPath(parsedBase.Path, segments...)
	if err != nil {
		return "", err
	}
	parsedBase.Path = joined
	parsedBase.RawQuery = ""
	parsedBase.Fragment = ""
	return parsedBase.String(), nil
}

func resolveBaseRequestURL(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}
	return fmt.Sprintf("%s://%s", scheme, r.Host)
}

func shortPackageName(pkgName string) string {
	if idx := strings.LastIndexByte(pkgName, '/'); idx >= 0 {
		return pkgName[idx+1:]
	}
	return pkgName
}

func writeNPMJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

func writeNPMError(w http.ResponseWriter, status int, msg string) {
	writeNPMJSON(w, status, map[string]string{"error": msg})
}

func extractClientIP(req *http.Request) string {
	host, _, err := net.SplitHostPort(req.RemoteAddr)
	if err != nil {
		return req.RemoteAddr
	}
	return host
}
