package npm

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"strings"
	"sync"
	"time"

	"artifact-registry/internal/repository"

	"github.com/google/uuid"
)

const (
	FormatName           = "npm"
	kvCategoryPackument  = "npm_packument"
	kvCategoryUpstreamTB = "npm_upstream_tarball"
)

// Plugin реализует npm Registry HTTP API (обычные и @scope/pkg, packument, dist-tags, npm login/publish/unpublish, proxy).
type Plugin struct {
	mu        sync.Mutex
	repoLocks map[uuid.UUID]*sync.Mutex
}

func New() *Plugin {
	return &Plugin{
		repoLocks: make(map[uuid.UUID]*sync.Mutex),
	}
}

func (p *Plugin) lockRepo(id uuid.UUID) *sync.Mutex {
	p.mu.Lock()
	defer p.mu.Unlock()
	m, ok := p.repoLocks[id]
	if !ok {
		m = &sync.Mutex{}
		p.repoLocks[id] = m
	}
	return m
}

func (p *Plugin) Name() string { return FormatName }

func (p *Plugin) Info() repository.FormatInfo {
	return repository.FormatInfo{
		Name:          FormatName,
		DisplayName:   "npm (JavaScript / TypeScript)",
		SupportedType: []string{repository.TypeHosted, repository.TypeProxy},
		SupportsGPG:   false,
	}
}

func (p *Plugin) ValidateConfig(_ string, _ *repository.RepositoryConfig) error {
	return nil
}

// normalizePkgName декодирует @scope%2fpkg -> @scope/pkg.
func normalizePkgName(raw string) string {
	decoded, err := url.PathUnescape(raw)
	if err == nil {
		raw = decoded
	}
	return strings.Trim(raw, "/")
}

func splitNPMPackage(pkg string) (scope, name string) {
	if strings.HasPrefix(pkg, "@") {
		if sc, nm, ok := strings.Cut(pkg, "/"); ok {
			return sc, nm
		}
	}
	return "", pkg
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (p *Plugin) HandleHTTP(w http.ResponseWriter, r *http.Request, repo *repository.Repository, assetPath string, rt *repository.PluginRuntime) {
	// 1. Системные эндпоинты npm (/-/ping, /-/whoami, /-/v1/search, /-/user/..., /-/package/<pkg>/dist-tags)
	if assetPath == "-/ping" {
		writeJSON(w, http.StatusOK, map[string]any{})
		return
	}
	if assetPath == "-/whoami" {
		actor := repository.ActorFromContext(r.Context())
		if actor.Username == "" || actor.Username == "anonymous" {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "authentication required"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"username": actor.Username})
		return
	}
	if strings.HasPrefix(assetPath, "-/user/org.couchdb.user:") && r.Method == http.MethodPut {
		p.handleLogin(w, r, rt)
		return
	}
	if assetPath == "-/v1/search" && r.Method == http.MethodGet {
		p.handleSearch(w, r, repo, rt)
		return
	}
	if strings.HasPrefix(assetPath, "-/package/") {
		p.handleDistTags(w, r, repo, strings.TrimPrefix(assetPath, "-/package/"), rt)
		return
	}

	// 2. Разделяем маршруты tarballs (<pkg>/-/<tarball>.tgz) и packuments (<pkg>)
	if idx := strings.Index(assetPath, "/-/"); idx > 0 {
		pkg := normalizePkgName(assetPath[:idx])
		rest := assetPath[idx+3:]
		// DELETE <pkg>/-/<tarball>/-rev/<rev>
		if r.Method == http.MethodDelete {
			if repo.Type != repository.TypeHosted {
				http.Error(w, "DELETE не поддерживается для proxy-репозитория", http.StatusMethodNotAllowed)
				return
			}
			tbName, _, _ := strings.Cut(rest, "/-rev/")
			tbPath := fmt.Sprintf("%s/-/%s", pkg, tbName)
			if err := rt.Content.DeleteAsset(r.Context(), repo, tbPath); err != nil {
				repository.WriteDomainHTTPError(w, err)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"ok": true})
			return
		}
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			p.handleGetTarball(w, r, repo, pkg, rest, rt)
			return
		}
	}

	// 3. DELETE <pkg>/-rev/<rev> (unpublish всего пакета)
	if idx := strings.Index(assetPath, "/-rev/"); idx > 0 && r.Method == http.MethodDelete {
		if repo.Type != repository.TypeHosted {
			http.Error(w, "DELETE не поддерживается для proxy-репозитория", http.StatusMethodNotAllowed)
			return
		}
		pkg := normalizePkgName(assetPath[:idx])
		p.handleUnpublish(w, r, repo, pkg, rt)
		return
	}

	pkg := normalizePkgName(assetPath)
	if pkg == "" {
		writeJSON(w, http.StatusOK, map[string]any{"db_name": repo.Name, "format": "npm"})
		return
	}

	switch r.Method {
	case http.MethodGet, http.MethodHead:
		if repo.Type == repository.TypeProxy {
			p.handleProxyPackument(w, r, repo, pkg, rt)
			return
		}
		p.handleHostedPackument(w, r, repo, pkg, rt)

	case http.MethodPut:
		if repo.Type != repository.TypeHosted {
			http.Error(w, "PUT не поддерживается для proxy-репозитория", http.StatusMethodNotAllowed)
			return
		}
		p.handlePublish(w, r, repo, pkg, rt)

	default:
		w.Header().Set("Allow", "GET, HEAD, PUT, DELETE")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (p *Plugin) handleLogin(w http.ResponseWriter, r *http.Request, rt *repository.PluginRuntime) {
	var body struct {
		Name     string `json:"name"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 64*1024)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	username := strings.TrimSpace(body.Name)
	ip := repository.ActorFromContext(r.Context()).ClientIP
	if err := rt.Sec.CheckLoginRateLimit(ip, username); err != nil {
		w.Header().Set("Retry-After", "60")
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": err.Error()})
		return
	}
	principal, err := rt.Sec.Authenticate(r.Context(), username, body.Password)
	if err != nil {
		rt.Sec.RecordAuthResult(ip, username, false)
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid username or password"})
		return
	}
	rt.Sec.RecordAuthResult(ip, username, true)
	rnd := make([]byte, 4)
	_, _ = rand.Read(rnd)
	tokName := fmt.Sprintf("npm-cli-%s", hex.EncodeToString(rnd))
	_, plain, err := rt.Sec.CreateToken(r.Context(), principal.UserID, tokName, []string{"*"}, nil)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"ok":    true,
		"id":    "org.couchdb.user:" + principal.Username,
		"token": plain,
	})
}

func (p *Plugin) handleSearch(w http.ResponseWriter, r *http.Request, repo *repository.Repository, rt *repository.PluginRuntime) {
	text := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("text")))
	comps, err := rt.Content.ListComponents(r.Context(), repo.ID, 100, 0)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	type searchObj struct {
		Package map[string]any `json:"package"`
	}
	objects := make([]searchObj, 0)
	seen := make(map[string]bool)
	for _, c := range comps {
		fullName := c.Name
		if c.Namespace != "" {
			fullName = c.Namespace + "/" + c.Name
		}
		if seen[fullName] {
			continue
		}
		desc, _ := c.Attributes["description"].(string)
		if text != "" && !strings.Contains(strings.ToLower(fullName), text) && !strings.Contains(strings.ToLower(desc), text) {
			continue
		}
		seen[fullName] = true
		objects = append(objects, searchObj{
			Package: map[string]any{
				"name":        fullName,
				"version":     c.Version,
				"description": desc,
				"date":        c.UpdatedAt.UTC().Format(time.RFC3339),
			},
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"objects": objects,
		"total":   len(objects),
		"time":    time.Now().UTC().Format(time.RFC3339),
	})
}

func (p *Plugin) handleDistTags(w http.ResponseWriter, r *http.Request, repo *repository.Repository, tail string, rt *repository.PluginRuntime) {
	// Формат tail: <pkg>/dist-tags или <pkg>/dist-tags/<tag>
	idx := strings.Index(tail, "/dist-tags")
	if idx <= 0 {
		http.NotFound(w, r)
		return
	}
	pkg := normalizePkgName(tail[:idx])
	tag := strings.TrimPrefix(tail[idx+len("/dist-tags"):], "/")

	mu := p.lockRepo(repo.ID)
	mu.Lock()
	defer mu.Unlock()

	raw, found, err := rt.Manager.GetKV(r.Context(), repo.ID, kvCategoryPackument, pkg)
	if err != nil || !found {
		http.NotFound(w, r)
		return
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		http.Error(w, "corrupt packument", http.StatusInternalServerError)
		return
	}
	tags, _ := doc["dist-tags"].(map[string]any)
	if tags == nil {
		tags = map[string]any{}
	}

	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, tags)
	case http.MethodPut:
		if repo.Type != repository.TypeHosted || tag == "" {
			http.Error(w, "forbidden", http.StatusMethodNotAllowed)
			return
		}
		var ver string
		if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&ver); err != nil {
			http.Error(w, "expected JSON string version", http.StatusBadRequest)
			return
		}
		tags[tag] = ver
		doc["dist-tags"] = tags
		updated, _ := json.Marshal(doc)
		if err := rt.Manager.SetKV(r.Context(), repo.ID, kvCategoryPackument, pkg, string(updated)); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	case http.MethodDelete:
		if repo.Type != repository.TypeHosted || tag == "" {
			http.Error(w, "forbidden", http.StatusMethodNotAllowed)
			return
		}
		delete(tags, tag)
		doc["dist-tags"] = tags
		updated, _ := json.Marshal(doc)
		_ = rt.Manager.SetKV(r.Context(), repo.ID, kvCategoryPackument, pkg, string(updated))
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (p *Plugin) handlePublish(w http.ResponseWriter, r *http.Request, repo *repository.Repository, pkg string, rt *repository.PluginRuntime) {
	var payload map[string]any
	if err := json.NewDecoder(io.LimitReader(r.Body, 256<<20)).Decode(&payload); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid publish JSON: " + err.Error()})
		return
	}
	if n, _ := payload["name"].(string); n != "" {
		pkg = normalizePkgName(n)
	}
	versions, _ := payload["versions"].(map[string]any)
	attachments, _ := payload["_attachments"].(map[string]any)
	incomingTags, _ := payload["dist-tags"].(map[string]any)
	actor := repository.ActorFromContext(r.Context())

	mu := p.lockRepo(repo.ID)
	mu.Lock()
	defer mu.Unlock()

	// Загружаем существующий packument (если есть)
	var doc map[string]any
	if raw, found, err := rt.Manager.GetKV(r.Context(), repo.ID, kvCategoryPackument, pkg); err == nil && found {
		_ = json.Unmarshal([]byte(raw), &doc)
	}
	if doc == nil {
		doc = map[string]any{
			"_id":       pkg,
			"name":      pkg,
			"dist-tags": map[string]any{},
			"versions":  map[string]any{},
			"time":      map[string]any{"created": time.Now().UTC().Format(time.RFC3339)},
		}
	}
	if desc, _ := payload["description"].(string); desc != "" {
		doc["description"] = desc
	}
	if readme, _ := payload["readme"].(string); readme != "" {
		doc["readme"] = readme
	}

	docVersions, _ := doc["versions"].(map[string]any)
	if docVersions == nil {
		docVersions = map[string]any{}
	}
	docTags, _ := doc["dist-tags"].(map[string]any)
	if docTags == nil {
		docTags = map[string]any{}
	}
	docTime, _ := doc["time"].(map[string]any)
	if docTime == nil {
		docTime = map[string]any{}
	}

	// Сохраняем бинарные вложения _attachments (tarballs) в FileBlobStore
	scope, shortName := splitNPMPackage(pkg)
	savedTarballs := make(map[string]*repository.AssetWithBlob)

	for attName, attRaw := range attachments {
		attMap, ok := attRaw.(map[string]any)
		if !ok {
			continue
		}
		b64, _ := attMap["data"].(string)
		data, err := base64.StdEncoding.DecodeString(b64)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid base64 attachment: " + err.Error()})
			return
		}
		tbFile := path.Base(attName)
		tbPath := fmt.Sprintf("%s/-/%s", pkg, tbFile)

		// Вычисляем shasum (SHA-1) и integrity (sha512-<base64>)
		s1 := sha1.Sum(data)
		shasum := hex.EncodeToString(s1[:])
		s512 := sha512.Sum512(data)
		integrity := "sha512-" + base64.StdEncoding.EncodeToString(s512[:])

		// Определяем версию для данного вложения (по имени tarball / dist.tarball / имени-версии)
		verStr, vMap, matchErr := resolveNPMAttachmentVersion(shortName, tbFile, versions)
		if matchErr != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": matchErr.Error()})
			return
		}
		verDesc, _ := vMap["description"].(string)
		if dist, ok := vMap["dist"].(map[string]any); ok {
			if wantSha, _ := dist["shasum"].(string); wantSha != "" && !strings.EqualFold(wantSha, shasum) {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "shasum mismatch"})
				return
			}
			if wantInt, _ := dist["integrity"].(string); wantInt != "" && strings.HasPrefix(wantInt, "sha512-") && wantInt != integrity {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "integrity sha512 mismatch"})
				return
			}
		}

		ab, err := rt.Content.PutAsset(r.Context(), repo, repository.PutAssetRequest{
			Path:        tbPath,
			Kind:        "npm_tarball",
			ContentType: "application/gzip",
			Body:        bytes.NewReader(data),
			Component: &repository.ComponentCoord{
				Namespace: scope,
				Name:      shortName,
				Version:   verStr,
				Kind:      "npm",
				Attributes: map[string]any{
					"scope":       scope,
					"description": verDesc,
					"shasum":      shasum,
					"integrity":   integrity,
				},
			},
			Attributes: map[string]any{
				"npm.package":   pkg,
				"npm.scope":     scope,
				"npm.version":   verStr,
				"npm.tarball":   tbFile,
				"npm.shasum":    shasum,
				"npm.integrity": integrity,
			},
			CreatedBy:   actor.Username,
			CreatedByIP: actor.ClientIP,
		})
		if err != nil {
			repository.WriteDomainHTTPError(w, err)
			return
		}
		savedTarballs[tbFile] = ab
	}

	nowStr := time.Now().UTC().Format(time.RFC3339)
	repoBase := fmt.Sprintf("%s/repository/%s", strings.TrimRight(rt.BaseURL, "/"), repo.Name)

	for ver, vRaw := range versions {
		vMap, ok := vRaw.(map[string]any)
		if !ok {
			continue
		}
		dist, _ := vMap["dist"].(map[string]any)
		if dist == nil {
			dist = map[string]any{}
		}
		tbFile := fmt.Sprintf("%s-%s.tgz", shortName, ver)
		if tbURL, _ := dist["tarball"].(string); tbURL != "" {
			if parsed, err := url.Parse(tbURL); err == nil && path.Base(parsed.Path) != "" {
				tbFile = path.Base(parsed.Path)
			}
		}
		dist["tarball"] = fmt.Sprintf("%s/%s/-/%s", repoBase, pkg, tbFile)
		if ab, ok := savedTarballs[tbFile]; ok {
			dist["shasum"] = ab.Asset.Attributes["npm.shasum"]
			dist["integrity"] = ab.Asset.Attributes["npm.integrity"]
		}
		vMap["dist"] = dist
		docVersions[ver] = vMap
		docTime[ver] = nowStr
	}
	for k, v := range incomingTags {
		docTags[k] = v
	}
	docTime["modified"] = nowStr
	doc["versions"] = docVersions
	doc["dist-tags"] = docTags
	doc["time"] = docTime
	doc["_rev"] = fmt.Sprintf("1-%d", time.Now().UnixNano())

	outBytes, _ := json.Marshal(doc)
	if err := rt.Manager.SetKV(r.Context(), repo.ID, kvCategoryPackument, pkg, string(outBytes)); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"ok":  true,
		"id":  pkg,
		"rev": doc["_rev"],
	})
}

func (p *Plugin) handleHostedPackument(w http.ResponseWriter, r *http.Request, repo *repository.Repository, pkg string, rt *repository.PluginRuntime) {
	raw, found, err := rt.Manager.GetKV(r.Context(), repo.ID, kvCategoryPackument, pkg)
	if err != nil || !found {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "Not found"})
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = io.WriteString(w, raw)
	}
}

func (p *Plugin) handleProxyPackument(w http.ResponseWriter, r *http.Request, repo *repository.Repository, pkg string, rt *repository.PluginRuntime) {
	// Кодируем scoped-имя для upstream (например @scope%2fpkg)
	upstreamPath := pkg
	if strings.HasPrefix(pkg, "@") {
		upstreamPath = strings.Replace(pkg, "/", "%2f", 1)
	}
	upstreamURL := strings.TrimRight(repo.Config.Proxy.RemoteURL, "/") + "/" + upstreamPath
	repoBase := fmt.Sprintf("%s/repository/%s", strings.TrimRight(rt.BaseURL, "/"), repo.Name)
	cachePath := fmt.Sprintf("_packuments/%s.json", strings.ReplaceAll(pkg, "/", "__"))

	ab, err := rt.Proxy.Fetch(r.Context(), repo, cachePath, "", repository.ProxyFetchOptions{
		IsMetadata:  true,
		Kind:        "npm_metadata",
		OverrideURL: upstreamURL,
		Transform: func(body io.Reader, _ string) (io.Reader, error) {
			raw, err := io.ReadAll(io.LimitReader(body, 32*1024*1024))
			if err != nil {
				return nil, err
			}
			var doc map[string]any
			if err := json.Unmarshal(raw, &doc); err != nil {
				return bytes.NewReader(raw), nil
			}
			if versions, ok := doc["versions"].(map[string]any); ok {
				for _, vVal := range versions {
					vMap, ok := vVal.(map[string]any)
					if !ok {
						continue
					}
					dist, ok := vMap["dist"].(map[string]any)
					if !ok {
						continue
					}
					origTB, _ := dist["tarball"].(string)
					if origTB == "" {
						continue
					}
					parsed, err := url.Parse(origTB)
					if err != nil {
						continue
					}
					tbFile := path.Base(parsed.Path)
					localRel := fmt.Sprintf("%s/-/%s", pkg, tbFile)
					_ = rt.Manager.SetKV(r.Context(), repo.ID, kvCategoryUpstreamTB, localRel, origTB)
					dist["tarball"] = fmt.Sprintf("%s/%s", repoBase, localRel)
				}
			}
			out, _ := json.Marshal(doc)
			return bytes.NewReader(out), nil
		},
	})
	if err != nil {
		repository.WriteDomainHTTPError(w, err)
		return
	}
	repository.ServeAsset(w, r, rt, ab, repository.ServeOptions{})
}

func (p *Plugin) handleGetTarball(w http.ResponseWriter, r *http.Request, repo *repository.Repository, pkg, tbFile string, rt *repository.PluginRuntime) {
	tbPath := fmt.Sprintf("%s/-/%s", pkg, tbFile)
	if repo.Type == repository.TypeHosted {
		ab, err := rt.Content.GetAssetByPath(r.Context(), repo.ID, tbPath)
		if err != nil {
			repository.WriteDomainHTTPError(w, err)
			return
		}
		repository.ServeAsset(w, r, rt, ab, repository.ServeOptions{})
		return
	}

	overrideURL, found, _ := rt.Manager.GetKV(r.Context(), repo.ID, kvCategoryUpstreamTB, tbPath)
	if !found {
		overrideURL = strings.TrimRight(repo.Config.Proxy.RemoteURL, "/") + "/" + tbPath
	}
	scope, shortName := splitNPMPackage(pkg)
	ver := strings.TrimSuffix(strings.TrimPrefix(tbFile, shortName+"-"), ".tgz")
	ab, err := rt.Proxy.Fetch(r.Context(), repo, tbPath, "", repository.ProxyFetchOptions{
		IsMetadata:  false,
		Kind:        "npm_tarball",
		OverrideURL: overrideURL,
		Component: &repository.ComponentCoord{
			Namespace: scope,
			Name:      shortName,
			Version:   ver,
			Kind:      "npm",
		},
	})
	if err != nil {
		repository.WriteDomainHTTPError(w, err)
		return
	}
	repository.ServeAsset(w, r, rt, ab, repository.ServeOptions{})
}

func (p *Plugin) handleUnpublish(w http.ResponseWriter, r *http.Request, repo *repository.Repository, pkg string, rt *repository.PluginRuntime) {
	mu := p.lockRepo(repo.ID)
	mu.Lock()
	defer mu.Unlock()

	assets, _ := rt.Content.ListAssetsByRepo(r.Context(), repo.ID, "npm_tarball", pkg+"/-/")
	for _, a := range assets {
		_ = rt.Content.DeleteAsset(r.Context(), repo, a.Asset.Path)
	}
	_ = rt.Manager.DeleteKV(r.Context(), repo.ID, kvCategoryPackument, pkg)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// HandleUpload позволяет загружать .tgz npm-пакет через Web UI (извлекая package/package.json).
func (p *Plugin) HandleUpload(ctx context.Context, repo *repository.Repository, in repository.UploadInput, rt *repository.PluginRuntime) (*repository.Asset, error) {
	if repo.Type != repository.TypeHosted {
		return nil, repository.ErrWriteDenied
	}
	tmp, err := os.CreateTemp("", "ar-npm-*.tgz")
	if err != nil {
		return nil, err
	}
	tmpPath := tmp.Name()
	defer func() {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
	}()

	const maxNPMUploadBytes = 256 << 20
	h1 := sha1.New() //nolint:gosec
	h512 := sha512.New()
	written, err := io.Copy(io.MultiWriter(tmp, h1, h512), io.LimitReader(in.Body, maxNPMUploadBytes+1))
	if err != nil {
		return nil, err
	}
	if written > maxNPMUploadBytes {
		return nil, fmt.Errorf("размер npm-пакета превышает лимит %d байт", maxNPMUploadBytes)
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}

	pkgJSON, err := extractPackageJSONFromReader(tmp)
	if err != nil {
		return nil, fmt.Errorf("некорректный npm .tgz архив: %w", err)
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	pkgName, _ := pkgJSON["name"].(string)
	ver, _ := pkgJSON["version"].(string)
	if pkgName == "" || ver == "" {
		return nil, errors.New("в package.json отсутствуют обязательные поля name и version")
	}
	pkgName = normalizePkgName(pkgName)
	scope, shortName := splitNPMPackage(pkgName)
	tbFile := fmt.Sprintf("%s-%s.tgz", shortName, ver)
	tbPath := fmt.Sprintf("%s/-/%s", pkgName, tbFile)

	shasum := hex.EncodeToString(h1.Sum(nil))
	integrity := "sha512-" + base64.StdEncoding.EncodeToString(h512.Sum(nil))
	desc, _ := pkgJSON["description"].(string)

	ab, err := rt.Content.PutAsset(ctx, repo, repository.PutAssetRequest{
		Path:        tbPath,
		Kind:        "npm_tarball",
		ContentType: "application/gzip",
		Body:        tmp,
		Component: &repository.ComponentCoord{
			Namespace: scope,
			Name:      shortName,
			Version:   ver,
			Kind:      "npm",
			Attributes: map[string]any{
				"scope":       scope,
				"description": desc,
				"shasum":      shasum,
				"integrity":   integrity,
			},
		},
		Attributes: map[string]any{
			"npm.package":   pkgName,
			"npm.scope":     scope,
			"npm.version":   ver,
			"npm.tarball":   tbFile,
			"npm.shasum":    shasum,
			"npm.integrity": integrity,
		},
		CreatedBy:   in.UploadedBy,
		CreatedByIP: in.ClientIP,
	})
	if err != nil {
		return nil, err
	}

	// Обновляем packument
	mu := p.lockRepo(repo.ID)
	mu.Lock()
	defer mu.Unlock()
	var doc map[string]any
	if raw, found, err := rt.Manager.GetKV(ctx, repo.ID, kvCategoryPackument, pkgName); err == nil && found {
		_ = json.Unmarshal([]byte(raw), &doc)
	}
	if doc == nil {
		doc = map[string]any{
			"_id":       pkgName,
			"name":      pkgName,
			"dist-tags": map[string]any{},
			"versions":  map[string]any{},
			"time":      map[string]any{"created": time.Now().UTC().Format(time.RFC3339)},
		}
	}
	versions, _ := doc["versions"].(map[string]any)
	tags, _ := doc["dist-tags"].(map[string]any)
	timeMap, _ := doc["time"].(map[string]any)
	repoBase := fmt.Sprintf("%s/repository/%s", strings.TrimRight(rt.BaseURL, "/"), repo.Name)
	pkgJSON["dist"] = map[string]any{
		"tarball":   fmt.Sprintf("%s/%s", repoBase, tbPath),
		"shasum":    shasum,
		"integrity": integrity,
	}
	versions[ver] = pkgJSON
	tags["latest"] = ver
	nowStr := time.Now().UTC().Format(time.RFC3339)
	timeMap[ver] = nowStr
	timeMap["modified"] = nowStr
	doc["versions"] = versions
	doc["dist-tags"] = tags
	doc["time"] = timeMap
	if desc != "" {
		doc["description"] = desc
	}
	outBytes, _ := json.Marshal(doc)
	_ = rt.Manager.SetKV(ctx, repo.ID, kvCategoryPackument, pkgName, string(outBytes))
	return &ab.Asset, nil
}

func extractPackageJSON(tgz []byte) (map[string]any, error) {
	return extractPackageJSONFromReader(bytes.NewReader(tgz))
}

func extractPackageJSONFromReader(r io.Reader) (map[string]any, error) {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return nil, err
	}
	defer func() { _ = gz.Close() }()
	tr := tar.NewReader(io.LimitReader(gz, 256*1024*1024))
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		clean := strings.TrimPrefix(hdr.Name, "./")
		if clean == "package/package.json" || clean == "package.json" {
			raw, err := io.ReadAll(io.LimitReader(tr, 2*1024*1024))
			if err != nil {
				return nil, err
			}
			var m map[string]any
			if err := json.Unmarshal(raw, &m); err != nil {
				return nil, err
			}
			return m, nil
		}
	}
	return nil, errors.New("package/package.json not found in tarball")
}

func (p *Plugin) RebuildIndex(_ context.Context, _ *repository.Repository, _ *repository.PluginRuntime) error {
	return nil
}

func (p *Plugin) OnAssetDeleted(_ context.Context, _ *repository.Repository, _ string, _ *repository.PluginRuntime) {
}

func (p *Plugin) BuildSnippets(baseURL string, repo *repository.Repository, asset *repository.Asset) []repository.Snippet {
	base := strings.TrimRight(baseURL, "/")
	repoURL := fmt.Sprintf("%s/repository/%s/", base, repo.Name)
	pkgName := "<package>"
	if asset != nil {
		if n, _ := asset.Attributes["npm.package"].(string); n != "" {
			pkgName = n
		}
	}
	out := []repository.Snippet{
		{
			Title:    "Настройка npm в ОС (~/.npmrc)",
			Language: "bash",
			Command:  fmt.Sprintf("npm config set registry %s", repoURL),
		},
		{
			Title:    "Установить пакет через npm",
			Language: "bash",
			Command:  fmt.Sprintf("npm install %s --registry=%s", pkgName, repoURL),
		},
	}
	if repo.Type == repository.TypeHosted {
		out = append(out, repository.Snippet{
			Title:    "Авторизация и публикация (npm login / publish)",
			Language: "bash",
			Command:  fmt.Sprintf("npm login --registry=%s\nnpm publish --registry=%s", repoURL, repoURL),
		})
	}
	return out
}

func resolveNPMAttachmentVersion(shortName, tbFile string, versions map[string]any) (string, map[string]any, error) {
	for vKey, vVal := range versions {
		vMap, ok := vVal.(map[string]any)
		if !ok {
			continue
		}
		if dist, ok := vMap["dist"].(map[string]any); ok {
			if tbURL, _ := dist["tarball"].(string); tbURL != "" && path.Base(tbURL) == tbFile {
				return vKey, vMap, nil
			}
		}
	}
	for vKey, vVal := range versions {
		vMap, ok := vVal.(map[string]any)
		if !ok {
			continue
		}
		if tbFile == fmt.Sprintf("%s-%s.tgz", shortName, vKey) || strings.HasSuffix(tbFile, "-"+vKey+".tgz") {
			return vKey, vMap, nil
		}
	}
	if len(versions) == 1 {
		for vKey, vVal := range versions {
			vMap, _ := vVal.(map[string]any)
			return vKey, vMap, nil
		}
	}
	return "", nil, fmt.Errorf("cannot match tarball %q to package version", tbFile)
}
