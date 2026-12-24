package helm

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"sort"
	"strings"
	"time"

	"artifact-registry/internal/formats/shared"
	"artifact-registry/internal/repository"

	"go.yaml.in/yaml/v3"
)

const (
	FormatName = "helm"

	kindChart = "helm_chart"
	kindIndex = "helm_index"

	kvCategoryProxyURL = "helm_proxy_url"
	maxChartBytes      = 256 << 20
)

// Plugin реализует классический репозиторий Helm (index.yaml + .tgz чарты, hosted и proxy).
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
		DisplayName:   "Helm Charts (Classic index.yaml)",
		SupportedType: []string{repository.TypeHosted, repository.TypeProxy},
		SupportsGPG:   false,
	}
}

func (p *Plugin) ValidateConfig(_ string, _ *repository.RepositoryConfig) error {
	return nil
}

func (p *Plugin) HandleHTTP(w http.ResponseWriter, r *http.Request, repo *repository.Repository, assetPath string, rt *repository.PluginRuntime) {
	clean := strings.Trim(strings.TrimSpace(assetPath), "/")
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		if clean == "index.yaml" {
			p.handleGetIndex(w, r, repo, rt)
			return
		}
		if repo.Type == repository.TypeHosted && strings.HasPrefix(clean, "api/charts") {
			p.handleListChartsAPI(w, r, repo, strings.TrimPrefix(clean, "api/charts"), rt)
			return
		}
		p.handleGetChart(w, r, repo, clean, rt)

	case http.MethodPut:
		if repo.Type != repository.TypeHosted {
			http.Error(w, "PUT не поддерживается для proxy-репозитория", http.StatusMethodNotAllowed)
			return
		}
		p.handlePutChart(w, r, repo, rt, false)

	case http.MethodPost:
		if repo.Type != repository.TypeHosted {
			http.Error(w, "POST не поддерживается для proxy-репозитория", http.StatusMethodNotAllowed)
			return
		}
		if clean == "api/charts" {
			p.handlePutChart(w, r, repo, rt, true)
			return
		}
		http.Error(w, "неподдерживаемый POST-путь Helm", http.StatusNotFound)

	case http.MethodDelete:
		if repo.Type != repository.TypeHosted {
			http.Error(w, "DELETE не поддерживается для proxy-репозитория", http.StatusMethodNotAllowed)
			return
		}
		p.handleDeleteChart(w, r, repo, clean, rt)

	default:
		w.Header().Set("Allow", "GET, HEAD, PUT, POST, DELETE")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (p *Plugin) handleGetIndex(w http.ResponseWriter, r *http.Request, repo *repository.Repository, rt *repository.PluginRuntime) {
	if repo.Type == repository.TypeProxy {
		baseURL := strings.TrimRight(rt.BaseURL, "/")
		ab, err := rt.Proxy.Fetch(r.Context(), repo, "index.yaml", r.URL.RawQuery, repository.ProxyFetchOptions{
			IsMetadata: true,
			Kind:       kindIndex,
			Transform: func(body io.Reader, _ string) (io.Reader, error) {
				raw, err := io.ReadAll(io.LimitReader(body, 64<<20))
				if err != nil {
					return nil, err
				}
				rewritten, err := rewriteProxyIndexYAML(r.Context(), rt, repo, baseURL, raw)
				if err != nil {
					return nil, err
				}
				return bytes.NewReader(rewritten), nil
			},
		})
		if err != nil {
			repository.WriteDomainHTTPError(w, err)
			return
		}
		repository.ServeAsset(w, r, rt, ab, repository.ServeOptions{ContentDisposition: repository.DispositionInline})
		return
	}

	ab, err := rt.Content.GetAssetByPath(r.Context(), repo.ID, "index.yaml")
	if err != nil {
		if err := p.RebuildIndex(r.Context(), repo, rt); err != nil {
			repository.WriteDomainHTTPError(w, err)
			return
		}
		ab, err = rt.Content.GetAssetByPath(r.Context(), repo.ID, "index.yaml")
		if err != nil {
			repository.WriteDomainHTTPError(w, err)
			return
		}
	}
	repository.ServeAsset(w, r, rt, ab, repository.ServeOptions{ContentDisposition: repository.DispositionInline})
}

func (p *Plugin) handleGetChart(w http.ResponseWriter, r *http.Request, repo *repository.Repository, clean string, rt *repository.PluginRuntime) {
	if clean == "" {
		http.NotFound(w, r)
		return
	}
	if repo.Type == repository.TypeProxy {
		var overrideURL string
		fname := path.Base(clean)
		if val, ok, err := rt.Manager.GetKV(r.Context(), repo.ID, kvCategoryProxyURL, fname); err == nil && ok && val != "" {
			overrideURL = val
		} else if val, ok, err := rt.Manager.GetKV(r.Context(), repo.ID, kvCategoryProxyURL, clean); err == nil && ok && val != "" {
			overrideURL = val
		}
		ab, err := rt.Proxy.Fetch(r.Context(), repo, clean, r.URL.RawQuery, repository.ProxyFetchOptions{
			IsMetadata:  false,
			Kind:        kindChart,
			OverrideURL: overrideURL,
		})
		if err != nil {
			repository.WriteDomainHTTPError(w, err)
			return
		}
		repository.ServeAsset(w, r, rt, ab, repository.ServeOptions{ContentDisposition: repository.DispositionAttachment})
		return
	}

	// В hosted допускаем обращение и к /charts/foo-1.0.0.tgz, и к /foo-1.0.0.tgz
	ab, err := rt.Content.GetAssetByPath(r.Context(), repo.ID, clean)
	if err != nil && !strings.HasPrefix(clean, "charts/") {
		ab, err = rt.Content.GetAssetByPath(r.Context(), repo.ID, "charts/"+clean)
	}
	if err != nil {
		repository.WriteDomainHTTPError(w, err)
		return
	}
	repository.ServeAsset(w, r, rt, ab, repository.ServeOptions{ContentDisposition: repository.DispositionAttachment})
}

func (p *Plugin) handlePutChart(w http.ResponseWriter, r *http.Request, repo *repository.Repository, rt *repository.PluginRuntime, chartMuseumJSON bool) {
	var bodyReader io.Reader = r.Body
	if strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "multipart/") {
		r.Body = http.MaxBytesReader(w, r.Body, maxChartBytes)
		if err := r.ParseMultipartForm(4 << 20); err != nil {
			http.Error(w, "ошибка разбора multipart-формы: "+err.Error(), http.StatusBadRequest)
			return
		}
		defer func() {
			if r.MultipartForm != nil {
				_ = r.MultipartForm.RemoveAll()
			}
		}()
		f, _, err := r.FormFile("chart")
		if err != nil {
			http.Error(w, "отсутствует файл chart в multipart-форме", http.StatusBadRequest)
			return
		}
		defer func() { _ = f.Close() }()
		bodyReader = f
	}

	raw, err := io.ReadAll(repository.NewLimitedUploadReader(bodyReader, maxChartBytes))
	if err != nil {
		repository.WriteDomainHTTPError(w, err)
		return
	}
	actor := repository.ActorFromContext(r.Context())
	asset, err := p.storeChart(r.Context(), repo, raw, actor.Username, actor.ClientIP, rt)
	if err != nil {
		repository.WriteDomainHTTPError(w, err)
		return
	}
	if chartMuseumJSON {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{"saved": true, "path": asset.Path})
		return
	}
	w.Header().Set("ETag", fmt.Sprintf(`"%s"`, asset.ID.String()))
	w.WriteHeader(http.StatusCreated)
}

func (p *Plugin) handleListChartsAPI(w http.ResponseWriter, r *http.Request, repo *repository.Repository, tail string, rt *repository.PluginRuntime) {
	tail = strings.Trim(tail, "/")
	idx, err := p.buildIndexStruct(r.Context(), repo, rt)
	if err != nil {
		repository.WriteDomainHTTPError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if tail == "" {
		_ = json.NewEncoder(w).Encode(idx.Entries)
		return
	}
	parts := strings.Split(tail, "/")
	name := parts[0]
	entries, ok := idx.Entries[name]
	if !ok {
		http.NotFound(w, r)
		return
	}
	if len(parts) == 1 {
		_ = json.NewEncoder(w).Encode(entries)
		return
	}
	ver := parts[1]
	for _, e := range entries {
		if e.Version == ver {
			_ = json.NewEncoder(w).Encode(e)
			return
		}
	}
	http.NotFound(w, r)
}

func (p *Plugin) handleDeleteChart(w http.ResponseWriter, r *http.Request, repo *repository.Repository, clean string, rt *repository.PluginRuntime) {
	target := clean
	if strings.HasPrefix(clean, "api/charts/") {
		parts := strings.Split(strings.TrimPrefix(clean, "api/charts/"), "/")
		if len(parts) != 2 {
			http.Error(w, "ожидается /api/charts/<name>/<version>", http.StatusBadRequest)
			return
		}
		target = fmt.Sprintf("charts/%s-%s.tgz", parts[0], parts[1])
	} else if !strings.HasPrefix(target, "charts/") && strings.HasSuffix(target, ".tgz") {
		target = "charts/" + target
	}
	if err := rt.Content.DeleteAsset(r.Context(), repo, target); err != nil {
		repository.WriteDomainHTTPError(w, err)
		return
	}
	p.OnAssetDeleted(r.Context(), repo, target, rt)
	if strings.HasPrefix(clean, "api/charts/") {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"deleted":true}`))
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (p *Plugin) HandleUpload(ctx context.Context, repo *repository.Repository, in repository.UploadInput, rt *repository.PluginRuntime) (*repository.Asset, error) {
	if repo.Type != repository.TypeHosted {
		return nil, repository.ErrWriteDenied
	}
	raw, err := io.ReadAll(repository.NewLimitedUploadReader(in.Body, maxChartBytes))
	if err != nil {
		return nil, err
	}
	return p.storeChart(ctx, repo, raw, in.UploadedBy, in.ClientIP, rt)
}

func (p *Plugin) storeChart(ctx context.Context, repo *repository.Repository, raw []byte, user, ip string, rt *repository.PluginRuntime) (*repository.Asset, error) {
	meta, err := ParseChartArchive(raw)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", repository.ErrInvalidConfiguration, err)
	}
	targetPath := fmt.Sprintf("charts/%s-%s.tgz", meta.Name, meta.Version)
	clean, err := repository.NormalizeAssetPath(targetPath)
	if err != nil {
		return nil, repository.ErrInvalidPath
	}

	attrs := map[string]any{
		"helm.name":        meta.Name,
		"helm.version":     meta.Version,
		"helm.api_version": meta.APIVersion,
		"helm.app_version": meta.AppVersion,
		"helm.description": meta.Description,
		"helm.meta":        meta,
	}
	ab, err := rt.Content.PutAsset(ctx, repo, repository.PutAssetRequest{
		Path:        clean,
		Kind:        kindChart,
		ContentType: "application/gzip",
		Body:        bytes.NewReader(raw),
		Component: &repository.ComponentCoord{
			Name:              meta.Name,
			Version:           meta.Version,
			NormalizedVersion: strings.ToLower(meta.Version),
			BaseVersion:       meta.Version,
			Kind:              kindChart,
			Prerelease:        strings.Contains(meta.Version, "-"),
			Attributes:        attrs,
		},
		Attributes:  attrs,
		CreatedBy:   user,
		CreatedByIP: ip,
	})
	if err != nil {
		return nil, err
	}
	if err := p.RebuildIndex(ctx, repo, rt); err != nil && rt.Logger != nil {
		rt.Logger.Warn("helm index rebuild failed after upload", "repo", repo.Name, "error", err)
	}
	return &ab.Asset, nil
}

func (p *Plugin) OnAssetDeleted(ctx context.Context, repo *repository.Repository, assetPath string, rt *repository.PluginRuntime) {
	if repo.Type != repository.TypeHosted || assetPath == "index.yaml" {
		return
	}
	_ = p.RebuildIndex(ctx, repo, rt)
}

func (p *Plugin) buildIndexStruct(ctx context.Context, repo *repository.Repository, rt *repository.PluginRuntime) (*IndexFile, error) {
	assets, err := rt.Content.ListAssetsByRepo(ctx, repo.ID, kindChart, "")
	if err != nil {
		return nil, err
	}
	base := strings.TrimRight(rt.BaseURL, "/")
	idx := &IndexFile{
		APIVersion: "v1",
		Entries:    make(map[string][]IndexEntry),
		Generated:  time.Now().UTC().Format(time.RFC3339),
	}
	for i := range assets {
		a := &assets[i]
		if !strings.HasSuffix(a.Asset.Path, ".tgz") {
			continue
		}
		var meta ChartMeta
		if rawMeta, ok := a.Asset.Attributes["helm.meta"]; ok && rawMeta != nil {
			if b, err := json.Marshal(rawMeta); err == nil {
				_ = json.Unmarshal(b, &meta)
			}
		}
		if meta.Name == "" || meta.Version == "" {
			if rc, _, err := rt.Content.OpenAssetBlob(ctx, a); err == nil {
				if raw, rerr := io.ReadAll(io.LimitReader(rc, maxChartBytes)); rerr == nil {
					if parsed, perr := ParseChartArchive(raw); perr == nil {
						meta = *parsed
					}
				}
				_ = rc.Close()
			}
		}
		if meta.Name == "" || meta.Version == "" {
			continue
		}
		digest := a.Blob.Checksums.SHA256
		entryURL := fmt.Sprintf("%s/repository/%s/%s", base, repo.Name, a.Asset.Path)
		idx.Entries[meta.Name] = append(idx.Entries[meta.Name], IndexEntry{
			ChartMeta: meta,
			URLs:      []string{entryURL},
			Created:   a.Asset.CreatedAt.UTC().Format(time.RFC3339),
			Digest:    digest,
		})
	}
	for name := range idx.Entries {
		sort.Slice(idx.Entries[name], func(i, j int) bool {
			if idx.Entries[name][i].Created != idx.Entries[name][j].Created {
				return idx.Entries[name][i].Created > idx.Entries[name][j].Created
			}
			return idx.Entries[name][i].Version > idx.Entries[name][j].Version
		})
	}
	return idx, nil
}

func (p *Plugin) RebuildIndex(ctx context.Context, repo *repository.Repository, rt *repository.PluginRuntime) error {
	if repo.Type != repository.TypeHosted {
		return nil
	}
	mu := p.locks.Mutex(repo.ID)
	mu.Lock()
	defer mu.Unlock()

	idx, err := p.buildIndexStruct(ctx, repo, rt)
	if err != nil {
		return err
	}
	raw, err := yaml.Marshal(idx)
	if err != nil {
		return err
	}
	_, err = rt.Content.PutAsset(ctx, repo, repository.PutAssetRequest{
		Path:             "index.yaml",
		Kind:             kindIndex,
		ContentType:      "application/yaml",
		Body:             bytes.NewReader(raw),
		InternalMetadata: true,
		SkipMIMECheck:    true,
	})
	return err
}

func rewriteProxyIndexYAML(ctx context.Context, rt *repository.PluginRuntime, repo *repository.Repository, baseURL string, raw []byte) ([]byte, error) {
	var idx IndexFile
	if err := yaml.Unmarshal(raw, &idx); err != nil {
		return nil, fmt.Errorf("некорректный upstream index.yaml: %w", err)
	}
	upstreamBase, _ := url.Parse(strings.TrimRight(repo.Config.Proxy.RemoteURL, "/") + "/")
	proxyPrefix := fmt.Sprintf("%s/repository/%s/charts/", strings.TrimRight(baseURL, "/"), repo.Name)

	for _, entries := range idx.Entries {
		for i := range entries {
			newURLs := make([]string, 0, len(entries[i].URLs))
			for _, uStr := range entries[i].URLs {
				uStr = strings.TrimSpace(uStr)
				if uStr == "" {
					continue
				}
				resolved := uStr
				if u, err := url.Parse(uStr); err == nil && upstreamBase != nil {
					if !u.IsAbs() {
						resolved = upstreamBase.ResolveReference(u).String()
					}
				}
				fname := path.Base(uStr)
				if qIdx := strings.IndexByte(fname, '?'); qIdx >= 0 {
					fname = fname[:qIdx]
				}
				if fname == "" || fname == "/" || fname == "." {
					continue
				}
				if rt != nil && rt.Manager != nil {
					_ = rt.Manager.SetKV(ctx, repo.ID, kvCategoryProxyURL, fname, resolved)
				}
				newURLs = append(newURLs, proxyPrefix+fname)
			}
			entries[i].URLs = newURLs
		}
	}
	return yaml.Marshal(&idx)
}

func (p *Plugin) BuildSnippets(baseURL string, repo *repository.Repository, asset *repository.Asset) []repository.Snippet {
	return p.buildSnippets(baseURL, repo, asset, true)
}

func (p *Plugin) BuildSnippetsWithContext(ctx context.Context, baseURL string, repo *repository.Repository, asset *repository.Asset, rt *repository.PluginRuntime) []repository.Snippet {
	return p.buildSnippets(baseURL, repo, asset, repository.CanAnonymousReadRepo(ctx, rt, repo))
}

func (p *Plugin) buildSnippets(baseURL string, repo *repository.Repository, _ *repository.Asset, allowAnon bool) []repository.Snippet {
	base := strings.TrimRight(baseURL, "/")
	repoURL := fmt.Sprintf("%s/repository/%s", base, repo.Name)
	addCmd := fmt.Sprintf("helm repo add %s %s\nhelm repo update\nhelm search repo %s", repo.Name, repoURL, repo.Name)
	if !allowAnon {
		addCmd = fmt.Sprintf("helm repo add %s %s --username YOUR_USER --password YOUR_PAT\nhelm repo update\nhelm search repo %s", repo.Name, repoURL, repo.Name)
	}
	out := []repository.Snippet{
		{
			Title:    "Подключение Helm-репозитория (classic index.yaml)",
			Language: "bash",
			Command:  addCmd,
		},
	}
	if repo.Type == repository.TypeHosted {
		out = append(out, repository.Snippet{
			Title:    "Публикация чарта (ChartMuseum API / PUT)",
			Language: "bash",
			Command:  fmt.Sprintf("helm package ./mychart\ncurl -fsS -u YOUR_USER:YOUR_PAT -F \"chart=@mychart-0.1.0.tgz\" %s/api/charts", repoURL),
		})
	}
	return out
}
