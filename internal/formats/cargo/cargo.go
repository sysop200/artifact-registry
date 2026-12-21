package cargo

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"artifact-registry/internal/formats/shared"
	"artifact-registry/internal/repository"
)

const (
	FormatName = "cargo"

	kindCrate = "cargo_crate"
	kindIndex = "cargo_index"

	kvCatProxyDL = "cargo_proxy_dl"
)

// Plugin реализует Cargo Sparse HTTP Registry (RFC 2789, hosted и proxy).
type Plugin struct {
	locks *shared.RepoLockMap
}

func New() *Plugin {
	return &Plugin{locks: shared.NewRepoLockMap()}
}

func (p *Plugin) Name() string { return FormatName }

func (p *Plugin) Info() repository.FormatInfo {
	return repository.FormatInfo{
		Name:          FormatName,
		DisplayName:   "Cargo (Rust Sparse Registry)",
		SupportedType: []string{repository.TypeHosted, repository.TypeProxy},
		SupportsGPG:   false,
	}
}

func (p *Plugin) ValidateConfig(_ string, _ *repository.RepositoryConfig) error {
	return nil
}

func repoBaseURL(rt *repository.PluginRuntime, repo *repository.Repository) string {
	return fmt.Sprintf("%s/repository/%s", strings.TrimRight(rt.BaseURL, "/"), repo.Name)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (p *Plugin) HandleHTTP(w http.ResponseWriter, r *http.Request, repo *repository.Repository, assetPath string, rt *repository.PluginRuntime) {
	clean := strings.Trim(strings.TrimSpace(assetPath), "/")
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		switch {
		case clean == "config.json":
			p.handleConfigJSON(w, r, repo, rt)
		case clean == "api/v1/crates":
			p.handleSearch(w, r, repo, rt)
		case strings.HasPrefix(clean, "api/v1/crates/") && strings.HasSuffix(clean, "/download"):
			p.handleDownload(w, r, repo, strings.TrimPrefix(clean, "api/v1/crates/"), rt)
		case strings.HasSuffix(clean, "/download"):
			p.handleDownload(w, r, repo, clean, rt)
		case IsSparseIndexPath(clean):
			p.handleGetIndex(w, r, repo, clean, rt)
		default:
			http.NotFound(w, r)
		}

	case http.MethodPut:
		if repo.Type != repository.TypeHosted {
			http.Error(w, "PUT не поддерживается для proxy-репозитория", http.StatusMethodNotAllowed)
			return
		}
		switch {
		case clean == "api/v1/crates/new":
			p.handlePublish(w, r, repo, rt)
		case strings.HasPrefix(clean, "api/v1/crates/") && strings.HasSuffix(clean, "/unyank"):
			p.handleYank(w, r, repo, strings.TrimPrefix(clean, "api/v1/crates/"), false, rt)
		default:
			http.Error(w, "неподдерживаемый PUT-путь Cargo", http.StatusNotFound)
		}

	case http.MethodDelete:
		if repo.Type != repository.TypeHosted {
			http.Error(w, "DELETE не поддерживается для proxy-репозитория", http.StatusMethodNotAllowed)
			return
		}
		if strings.HasPrefix(clean, "api/v1/crates/") && strings.HasSuffix(clean, "/yank") {
			p.handleYank(w, r, repo, strings.TrimPrefix(clean, "api/v1/crates/"), true, rt)
			return
		}
		http.Error(w, "ожидается DELETE /api/v1/crates/{name}/{version}/yank", http.StatusBadRequest)

	default:
		w.Header().Set("Allow", "GET, HEAD, PUT, DELETE")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (p *Plugin) handleConfigJSON(w http.ResponseWriter, r *http.Request, repo *repository.Repository, rt *repository.PluginRuntime) {
	base := repoBaseURL(rt, repo)
	if repo.Type == repository.TypeProxy {
		// Загружаем upstream config.json, кэшируя его dl (например, https://static.crates.io/crates)
		_, _ = rt.Proxy.Fetch(r.Context(), repo, "config.json", "", repository.ProxyFetchOptions{
			IsMetadata: true,
			Kind:       kindIndex,
			Transform: func(body io.Reader, _ string) (io.Reader, error) {
				raw, err := io.ReadAll(io.LimitReader(body, 1<<20))
				if err != nil {
					return nil, err
				}
				var upCfg struct {
					DL string `json:"dl"`
				}
				if err := json.Unmarshal(raw, &upCfg); err == nil && strings.TrimSpace(upCfg.DL) != "" && rt.Manager != nil {
					_ = rt.Manager.SetKV(r.Context(), repo.ID, kvCatProxyDL, "dl", strings.TrimRight(strings.TrimSpace(upCfg.DL), "/"))
				}
				return bytes.NewReader(raw), nil
			},
		})
	}

	authReq := !repository.CanAnonymousReadRepo(r.Context(), rt, repo)
	cfg := map[string]any{
		"dl":            base + "/api/v1/crates",
		"api":           base,
		"auth-required": authReq,
	}
	if repo.Type == repository.TypeProxy {
		delete(cfg, "api")
	}
	writeJSON(w, http.StatusOK, cfg)
}

func (p *Plugin) handleGetIndex(w http.ResponseWriter, r *http.Request, repo *repository.Repository, clean string, rt *repository.PluginRuntime) {
	if repo.Type == repository.TypeProxy {
		ab, err := rt.Proxy.Fetch(r.Context(), repo, clean, r.URL.RawQuery, repository.ProxyFetchOptions{
			IsMetadata: true,
			Kind:       kindIndex,
		})
		if err != nil {
			repository.WriteDomainHTTPError(w, err)
			return
		}
		repository.ServeAsset(w, r, rt, ab, repository.ServeOptions{ContentDisposition: repository.DispositionInline})
		return
	}
	ab, err := rt.Content.GetAssetByPath(r.Context(), repo.ID, clean)
	if err != nil {
		repository.WriteDomainHTTPError(w, err)
		return
	}
	repository.ServeAsset(w, r, rt, ab, repository.ServeOptions{ContentDisposition: repository.DispositionInline})
}

func (p *Plugin) handleDownload(w http.ResponseWriter, r *http.Request, repo *repository.Repository, tail string, rt *repository.PluginRuntime) {
	// Формат tail: {name}/{vers}/download
	trimmed := strings.TrimSuffix(strings.Trim(tail, "/"), "/download")
	parts := strings.Split(trimmed, "/")
	if len(parts) != 2 {
		http.Error(w, "ожидается /{name}/{version}/download", http.StatusBadRequest)
		return
	}
	name, vers := parts[0], parts[1]
	if err := ValidateCrateName(name); err != nil || vers == "" || strings.Contains(vers, "..") {
		http.Error(w, "некорректные координаты crate", http.StatusBadRequest)
		return
	}

	assetPath := fmt.Sprintf("crates/%s/%s-%s.crate", strings.ToLower(name), strings.ToLower(name), vers)
	if repo.Type == repository.TypeProxy {
		dlBase := ""
		if rt.Manager != nil {
			dlBase, _, _ = rt.Manager.GetKV(r.Context(), repo.ID, kvCatProxyDL, "dl")
		}
		if dlBase == "" {
			// Пробуем автоматически загрузить upstream config.json
			_, _ = rt.Proxy.Fetch(r.Context(), repo, "config.json", "", repository.ProxyFetchOptions{
				IsMetadata: true,
				Kind:       kindIndex,
				Transform: func(body io.Reader, _ string) (io.Reader, error) {
					raw, err := io.ReadAll(io.LimitReader(body, 1<<20))
					if err != nil {
						return nil, err
					}
					var upCfg struct {
						DL string `json:"dl"`
					}
					if err := json.Unmarshal(raw, &upCfg); err == nil && strings.TrimSpace(upCfg.DL) != "" && rt.Manager != nil {
						dlBase = strings.TrimRight(strings.TrimSpace(upCfg.DL), "/")
						_ = rt.Manager.SetKV(r.Context(), repo.ID, kvCatProxyDL, "dl", dlBase)
					}
					return bytes.NewReader(raw), nil
				},
			})
		}
		var overrideURL string
		if dlBase != "" {
			overrideURL = fmt.Sprintf("%s/%s/%s/download", strings.TrimRight(dlBase, "/"), name, vers)
		}
		ab, err := rt.Proxy.Fetch(r.Context(), repo, assetPath, "", repository.ProxyFetchOptions{
			IsMetadata:  false,
			Kind:        kindCrate,
			OverrideURL: overrideURL,
			Component: &repository.ComponentCoord{
				Name:              name,
				Version:           vers,
				NormalizedVersion: strings.ToLower(vers),
				BaseVersion:       vers,
				Kind:              kindCrate,
				Prerelease:        strings.Contains(vers, "-"),
			},
		})
		if err != nil {
			repository.WriteDomainHTTPError(w, err)
			return
		}
		repository.ServeAsset(w, r, rt, ab, repository.ServeOptions{ContentDisposition: repository.DispositionAttachment})
		return
	}

	ab, err := rt.Content.GetAssetByPath(r.Context(), repo.ID, assetPath)
	if err != nil {
		repository.WriteDomainHTTPError(w, err)
		return
	}
	repository.ServeAsset(w, r, rt, ab, repository.ServeOptions{ContentDisposition: repository.DispositionAttachment})
}

func (p *Plugin) handlePublish(w http.ResponseWriter, r *http.Request, repo *repository.Repository, rt *repository.PluginRuntime) {
	meta, crateBytes, err := ParsePublishPayload(repository.NewLimitedUploadReader(r.Body, maxCrateBytes+maxIndexJSONBytes+16))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"errors": []map[string]string{{"detail": err.Error()}}})
		return
	}
	actor := repository.ActorFromContext(r.Context())
	if _, err := p.storeCrate(r.Context(), repo, meta, crateBytes, actor.Username, actor.ClientIP, rt); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"errors": []map[string]string{{"detail": err.Error()}}})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"warnings": map[string]any{
			"invalid_categories": []string{},
			"invalid_badges":     []string{},
			"other":              []string{},
		},
	})
}

func (p *Plugin) handleYank(w http.ResponseWriter, r *http.Request, repo *repository.Repository, tail string, yanked bool, rt *repository.PluginRuntime) {
	suffix := "/unyank"
	if yanked {
		suffix = "/yank"
	}
	trimmed := strings.TrimSuffix(strings.Trim(tail, "/"), suffix)
	parts := strings.Split(trimmed, "/")
	if len(parts) != 2 {
		http.Error(w, "ожидается /api/v1/crates/{name}/{version}"+suffix, http.StatusBadRequest)
		return
	}
	name, vers := parts[0], parts[1]
	idxPath, err := IndexPath(name)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	mu := p.locks.Mutex(repo.ID)
	mu.Lock()
	defer mu.Unlock()

	ab, err := rt.Content.GetAssetByPath(r.Context(), repo.ID, idxPath)
	if err != nil {
		repository.WriteDomainHTTPError(w, err)
		return
	}
	rc, _, err := rt.Content.OpenAssetBlob(r.Context(), ab)
	if err != nil {
		repository.WriteDomainHTTPError(w, err)
		return
	}
	raw, err := io.ReadAll(io.LimitReader(rc, maxIndexJSONBytes*4))
	_ = rc.Close()
	if err != nil {
		repository.WriteDomainHTTPError(w, err)
		return
	}

	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	updated := false
	outLines := make([]string, 0, len(lines))
	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var e IndexEntry
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			outLines = append(outLines, line)
			continue
		}
		if e.Vers == vers {
			e.Yanked = yanked
			updated = true
			if b, merr := json.Marshal(e); merr == nil {
				outLines = append(outLines, string(b))
				continue
			}
		}
		outLines = append(outLines, line)
	}
	if !updated {
		http.Error(w, "версия crate не найдена в индексе", http.StatusNotFound)
		return
	}
	_, err = rt.Content.PutAsset(r.Context(), repo, repository.PutAssetRequest{
		Path:             idxPath,
		Kind:             kindIndex,
		ContentType:      "text/plain; charset=utf-8",
		Body:             strings.NewReader(strings.Join(outLines, "\n") + "\n"),
		InternalMetadata: true,
		SkipMIMECheck:    true,
	})
	if err != nil {
		repository.WriteDomainHTTPError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (p *Plugin) handleSearch(w http.ResponseWriter, r *http.Request, repo *repository.Repository, rt *repository.PluginRuntime) {
	if repo.Type == repository.TypeProxy {
		writeJSON(w, http.StatusOK, map[string]any{"crates": []any{}, "meta": map[string]int{"total": 0}})
		return
	}
	q := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
	perPage, _ := strconv.Atoi(r.URL.Query().Get("per_page"))
	if perPage <= 0 || perPage > 100 {
		perPage = 10
	}

	assets, err := rt.Content.ListAssetsByRepo(r.Context(), repo.ID, kindCrate, "crates/")
	if err != nil {
		repository.WriteDomainHTTPError(w, err)
		return
	}
	type item struct {
		name string
		vers string
		desc string
	}
	byName := make(map[string]item)
	for _, a := range assets {
		n, _ := a.Asset.Attributes["cargo.name"].(string)
		v, _ := a.Asset.Attributes["cargo.version"].(string)
		d, _ := a.Asset.Attributes["cargo.description"].(string)
		if n == "" {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(n), q) && !strings.Contains(strings.ToLower(d), q) {
			continue
		}
		if cur, ok := byName[strings.ToLower(n)]; !ok || v > cur.vers {
			byName[strings.ToLower(n)] = item{name: n, vers: v, desc: d}
		}
	}
	keys := make([]string, 0, len(byName))
	for k := range byName {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	total := len(keys)
	if len(keys) > perPage {
		keys = keys[:perPage]
	}
	out := make([]map[string]any, 0, len(keys))
	for _, k := range keys {
		it := byName[k]
		out = append(out, map[string]any{
			"name":        it.name,
			"max_version": it.vers,
			"description": it.desc,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"crates": out,
		"meta":   map[string]int{"total": total},
	})
}

func (p *Plugin) HandleUpload(ctx context.Context, repo *repository.Repository, in repository.UploadInput, rt *repository.PluginRuntime) (*repository.Asset, error) {
	if repo.Type != repository.TypeHosted {
		return nil, repository.ErrWriteDenied
	}
	raw, err := io.ReadAll(repository.NewLimitedUploadReader(in.Body, maxCrateBytes))
	if err != nil {
		return nil, err
	}
	meta, err := ParseCrateArchive(raw)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", repository.ErrInvalidConfiguration, err)
	}
	return p.storeCrate(ctx, repo, meta, raw, in.UploadedBy, in.ClientIP, rt)
}

func (p *Plugin) storeCrate(ctx context.Context, repo *repository.Repository, meta *PublishMeta, crateBytes []byte, user, ip string, rt *repository.PluginRuntime) (*repository.Asset, error) {
	lowerName := strings.ToLower(meta.Name)
	assetPath := fmt.Sprintf("crates/%s/%s-%s.crate", lowerName, lowerName, meta.Vers)
	idxPath, err := IndexPath(meta.Name)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", repository.ErrInvalidPath, err)
	}

	sum := sha256.Sum256(crateBytes)
	cksum := hex.EncodeToString(sum[:])
	entry := toIndexEntry(meta, cksum, false)

	attrs := map[string]any{
		"cargo.name":        meta.Name,
		"cargo.version":     meta.Vers,
		"cargo.description": meta.Description,
		"cargo.cksum":       cksum,
		"cargo.entry":       entry,
	}
	ab, err := rt.Content.PutAsset(ctx, repo, repository.PutAssetRequest{
		Path:        assetPath,
		Kind:        kindCrate,
		ContentType: "application/gzip",
		Body:        bytes.NewReader(crateBytes),
		Component: &repository.ComponentCoord{
			Name:              meta.Name,
			Version:           meta.Vers,
			NormalizedVersion: strings.ToLower(meta.Vers),
			BaseVersion:       meta.Vers,
			Kind:              kindCrate,
			Prerelease:        strings.Contains(meta.Vers, "-"),
			Attributes:        attrs,
		},
		Attributes:  attrs,
		CreatedBy:   user,
		CreatedByIP: ip,
	})
	if err != nil {
		return nil, err
	}

	// Обновляем JSONL Sparse Index
	mu := p.locks.Mutex(repo.ID)
	mu.Lock()
	defer mu.Unlock()

	var existingLines []string
	if oldAB, gerr := rt.Content.GetAssetByPath(ctx, repo.ID, idxPath); gerr == nil {
		if rc, _, oerr := rt.Content.OpenAssetBlob(ctx, oldAB); oerr == nil {
			raw, _ := io.ReadAll(io.LimitReader(rc, maxIndexJSONBytes*4))
			_ = rc.Close()
			for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
				if strings.TrimSpace(line) == "" {
					continue
				}
				var e IndexEntry
				if json.Unmarshal([]byte(line), &e) == nil && e.Vers == entry.Vers {
					continue
				}
				existingLines = append(existingLines, line)
			}
		}
	}
	newLine, err := json.Marshal(entry)
	if err != nil {
		return nil, err
	}
	existingLines = append(existingLines, string(newLine))
	_, err = rt.Content.PutAsset(ctx, repo, repository.PutAssetRequest{
		Path:             idxPath,
		Kind:             kindIndex,
		ContentType:      "text/plain; charset=utf-8",
		Body:             strings.NewReader(strings.Join(existingLines, "\n") + "\n"),
		InternalMetadata: true,
		SkipMIMECheck:    true,
	})
	if err != nil {
		return nil, err
	}
	return &ab.Asset, nil
}

func (p *Plugin) OnAssetDeleted(ctx context.Context, repo *repository.Repository, assetPath string, rt *repository.PluginRuntime) {
	if repo.Type != repository.TypeHosted || !strings.HasSuffix(assetPath, ".crate") {
		return
	}
	_ = p.RebuildIndex(ctx, repo, rt)
}

func (p *Plugin) RebuildIndex(ctx context.Context, repo *repository.Repository, rt *repository.PluginRuntime) error {
	if repo.Type != repository.TypeHosted {
		return nil
	}
	mu := p.locks.Mutex(repo.ID)
	mu.Lock()
	defer mu.Unlock()

	assets, err := rt.Content.ListAssetsByRepo(ctx, repo.ID, kindCrate, "crates/")
	if err != nil {
		return err
	}
	grouped := make(map[string][]IndexEntry)
	for _, a := range assets {
		if !strings.HasSuffix(a.Asset.Path, ".crate") {
			continue
		}
		var e IndexEntry
		if rawEntry, ok := a.Asset.Attributes["cargo.entry"]; ok && rawEntry != nil {
			if b, err := json.Marshal(rawEntry); err == nil {
				_ = json.Unmarshal(b, &e)
			}
		}
		if e.Name == "" || e.Vers == "" {
			continue
		}
		if e.Cksum == "" {
			e.Cksum = a.Blob.Checksums.SHA256
		}
		grouped[strings.ToLower(e.Name)] = append(grouped[strings.ToLower(e.Name)], e)
	}
	for name, entries := range grouped {
		sort.Slice(entries, func(i, j int) bool {
			return entries[i].Vers < entries[j].Vers
		})
		idxPath, err := IndexPath(name)
		if err != nil {
			continue
		}
		var lines []string
		for _, e := range entries {
			if b, err := json.Marshal(e); err == nil {
				lines = append(lines, string(b))
			}
		}
		_, err = rt.Content.PutAsset(ctx, repo, repository.PutAssetRequest{
			Path:             idxPath,
			Kind:             kindIndex,
			ContentType:      "text/plain; charset=utf-8",
			Body:             strings.NewReader(strings.Join(lines, "\n") + "\n"),
			InternalMetadata: true,
			SkipMIMECheck:    true,
		})
		if err != nil {
			return err
		}
	}
	return nil
}

func (p *Plugin) BuildSnippets(baseURL string, repo *repository.Repository, asset *repository.Asset) []repository.Snippet {
	return p.buildSnippets(baseURL, repo, asset, true)
}

func (p *Plugin) BuildSnippetsWithContext(ctx context.Context, baseURL string, repo *repository.Repository, asset *repository.Asset, rt *repository.PluginRuntime) []repository.Snippet {
	return p.buildSnippets(baseURL, repo, asset, repository.CanAnonymousReadRepo(ctx, rt, repo))
}

func (p *Plugin) buildSnippets(baseURL string, repo *repository.Repository, _ *repository.Asset, allowAnon bool) []repository.Snippet {
	base := strings.TrimRight(baseURL, "/")
	repoURL := fmt.Sprintf("sparse+%s/repository/%s/", base, repo.Name)
	tomlCfg := fmt.Sprintf(`[registries.%s]
index = "%s"`, repo.Name, repoURL)
	if !allowAnon {
		tomlCfg += "\n# Выполните: cargo login --registry " + repo.Name + " (передайте PAT ar_pat_...)"
	}
	out := []repository.Snippet{
		{
			Title:    "Подключение Cargo Sparse Registry (~/.cargo/config.toml)",
			Language: "toml",
			Command:  tomlCfg,
		},
	}
	if repo.Type == repository.TypeHosted {
		out = append(out, repository.Snippet{
			Title:    "Публикация crate (cargo publish)",
			Language: "bash",
			Command:  fmt.Sprintf("cargo login --registry %s ar_pat_YOUR_TOKEN\ncargo publish --registry %s", repo.Name, repo.Name),
		})
	}
	return out
}
