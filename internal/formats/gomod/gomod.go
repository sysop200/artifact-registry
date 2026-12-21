package gomod

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"artifact-registry/internal/formats/shared"
	"artifact-registry/internal/repository"
)

const (
	FormatName = "go"

	kindZip      = "go_zip"
	kindMod      = "go_mod"
	kindInfo     = "go_info"
	kindMetadata = "go_metadata"

	maxModuleZipBytes = 256 << 20
)

// Plugin реализует формат Go Module Proxy (GOPROXY, hosted и proxy).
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
		DisplayName:   "Go Modules (GOPROXY)",
		SupportedType: []string{repository.TypeHosted, repository.TypeProxy},
		SupportsGPG:   false,
	}
}

func (p *Plugin) ValidateConfig(_ string, _ *repository.RepositoryConfig) error {
	return nil
}

func (p *Plugin) HandleHTTP(w http.ResponseWriter, r *http.Request, repo *repository.Repository, assetPath string, rt *repository.PluginRuntime) {
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		p.handleGet(w, r, repo, assetPath, rt)
	case http.MethodPut:
		p.handlePut(w, r, repo, assetPath, rt)
	case http.MethodDelete:
		p.handleDelete(w, r, repo, assetPath, rt)
	default:
		w.Header().Set("Allow", "GET, HEAD, PUT, DELETE")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (p *Plugin) handleGet(w http.ResponseWriter, r *http.Request, repo *repository.Repository, assetPath string, rt *repository.PluginRuntime) {
	req, err := ParseGoProxyPath(assetPath)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}

	if repo.Type == repository.TypeProxy {
		isMeta := req.Kind == ReqList || req.Kind == ReqLatest
		kind := kindZip
		switch req.Kind {
		case ReqList, ReqLatest:
			kind = kindMetadata
		case ReqInfo:
			kind = kindInfo
		case ReqMod:
			kind = kindMod
		}
		ns, name := splitModuleNamespace(req.Module)
		var comp *repository.ComponentCoord
		if req.Version != "" {
			comp = &repository.ComponentCoord{
				Namespace:         ns,
				Name:              name,
				Version:           req.Version,
				NormalizedVersion: strings.ToLower(req.Version),
				BaseVersion:       req.Version,
				Kind:              kindZip,
				Prerelease:        strings.Contains(req.Version, "-"),
				Attributes:        map[string]any{"go.module": req.Module, "go.version": req.Version},
			}
		}
		ab, err := rt.Proxy.Fetch(r.Context(), repo, assetPath, r.URL.RawQuery, repository.ProxyFetchOptions{
			IsMetadata: isMeta,
			Kind:       kind,
			Component:  comp,
		})
		if err != nil {
			repository.WriteDomainHTTPError(w, err)
			return
		}
		repository.ServeAsset(w, r, rt, ab, repository.ServeOptions{ContentDisposition: repository.DispositionInline})
		return
	}

	// Hosted
	ab, err := rt.Content.GetAssetByPath(r.Context(), repo.ID, assetPath)
	if err != nil {
		repository.WriteDomainHTTPError(w, err)
		return
	}
	repository.ServeAsset(w, r, rt, ab, repository.ServeOptions{ContentDisposition: repository.DispositionInline})
}

func (p *Plugin) handlePut(w http.ResponseWriter, r *http.Request, repo *repository.Repository, assetPath string, rt *repository.PluginRuntime) {
	if repo.Type != repository.TypeHosted {
		http.Error(w, "PUT не поддерживается для proxy-репозитория", http.StatusMethodNotAllowed)
		return
	}
	req, err := ParseGoProxyPath(assetPath)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if req.Kind != ReqZip {
		http.Error(w, "для публикации Go-модуля загружайте .zip по пути <module>/@v/<version>.zip", http.StatusBadRequest)
		return
	}
	raw, err := io.ReadAll(repository.NewLimitedUploadReader(r.Body, maxModuleZipBytes))
	if err != nil {
		repository.WriteDomainHTTPError(w, err)
		return
	}
	actor := repository.ActorFromContext(r.Context())
	asset, err := p.storeModuleZip(r.Context(), repo, raw, req.Module, req.Version, actor.Username, actor.ClientIP, rt)
	if err != nil {
		repository.WriteDomainHTTPError(w, err)
		return
	}
	w.Header().Set("ETag", fmt.Sprintf(`"%s"`, asset.ID.String()))
	w.WriteHeader(http.StatusCreated)
}

func (p *Plugin) handleDelete(w http.ResponseWriter, r *http.Request, repo *repository.Repository, assetPath string, rt *repository.PluginRuntime) {
	if repo.Type != repository.TypeHosted {
		http.Error(w, "DELETE не поддерживается для proxy-репозитория", http.StatusMethodNotAllowed)
		return
	}
	req, err := ParseGoProxyPath(assetPath)
	if err != nil || req.Version == "" {
		http.Error(w, "ожидается путь <module>/@v/<version>.zip", http.StatusBadRequest)
		return
	}
	base := fmt.Sprintf("%s/@v/%s", req.EscapedModule, req.EscapedVersion)
	if err := rt.Content.DeleteAsset(r.Context(), repo, base+".zip"); err != nil {
		repository.WriteDomainHTTPError(w, err)
		return
	}
	_ = rt.Content.DeleteAsset(r.Context(), repo, base+".mod")
	_ = rt.Content.DeleteAsset(r.Context(), repo, base+".info")
	p.OnAssetDeleted(r.Context(), repo, base+".zip", rt)
	w.WriteHeader(http.StatusNoContent)
}

func (p *Plugin) HandleUpload(ctx context.Context, repo *repository.Repository, in repository.UploadInput, rt *repository.PluginRuntime) (*repository.Asset, error) {
	if repo.Type != repository.TypeHosted {
		return nil, repository.ErrWriteDenied
	}
	raw, err := io.ReadAll(repository.NewLimitedUploadReader(in.Body, maxModuleZipBytes))
	if err != nil {
		return nil, err
	}
	return p.storeModuleZip(ctx, repo, raw, "", "", in.UploadedBy, in.ClientIP, rt)
}

func (p *Plugin) storeModuleZip(ctx context.Context, repo *repository.Repository, raw []byte, expectMod, expectVer, user, ip string, rt *repository.PluginRuntime) (*repository.Asset, error) {
	info, err := ParseModuleZip(raw)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", repository.ErrInvalidConfiguration, err)
	}
	if expectMod != "" && expectMod != info.Module {
		return nil, fmt.Errorf("%w: путь модуля %q не совпадает с архивом %q", repository.ErrInvalidConfiguration, expectMod, info.Module)
	}
	if expectVer != "" && expectVer != info.Version {
		return nil, fmt.Errorf("%w: версия %q не совпадает с архивом %q", repository.ErrInvalidConfiguration, expectVer, info.Version)
	}

	escMod, err := EscapePath(info.Module)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", repository.ErrInvalidPath, err)
	}
	escVer, err := EscapePath(info.Version)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", repository.ErrInvalidPath, err)
	}

	ns, name := splitModuleNamespace(info.Module)
	attrs := map[string]any{
		"go.module":  info.Module,
		"go.version": info.Version,
	}
	comp := &repository.ComponentCoord{
		Namespace:         ns,
		Name:              name,
		Version:           info.Version,
		NormalizedVersion: strings.ToLower(info.Version),
		BaseVersion:       info.Version,
		Kind:              kindZip,
		Prerelease:        strings.Contains(info.Version, "-"),
		Attributes:        attrs,
	}

	base := fmt.Sprintf("%s/@v/%s", escMod, escVer)
	ab, err := rt.Content.PutAsset(ctx, repo, repository.PutAssetRequest{
		Path:        base + ".zip",
		Kind:        kindZip,
		ContentType: "application/zip",
		Body:        bytes.NewReader(raw),
		Component:   comp,
		Attributes:  attrs,
		CreatedBy:   user,
		CreatedByIP: ip,
	})
	if err != nil {
		return nil, err
	}

	// Сохраняем .mod и .info
	_, _ = rt.Content.PutAsset(ctx, repo, repository.PutAssetRequest{
		Path:             base + ".mod",
		Kind:             kindMod,
		ContentType:      "text/plain; charset=utf-8",
		Body:             bytes.NewReader(info.GoMod),
		Attributes:       attrs,
		CreatedBy:        user,
		CreatedByIP:      ip,
		InternalMetadata: true,
		SkipMIMECheck:    true,
	})
	infoJSON, _ := json.Marshal(versionInfo{
		Version: info.Version,
		Time:    time.Now().UTC(),
	})
	_, _ = rt.Content.PutAsset(ctx, repo, repository.PutAssetRequest{
		Path:             base + ".info",
		Kind:             kindInfo,
		ContentType:      "application/json; charset=utf-8",
		Body:             bytes.NewReader(infoJSON),
		Attributes:       attrs,
		CreatedBy:        user,
		CreatedByIP:      ip,
		InternalMetadata: true,
		SkipMIMECheck:    true,
	})

	if err := p.rebuildModuleIndex(ctx, repo, escMod, rt); err != nil && rt.Logger != nil {
		rt.Logger.Warn("go module index rebuild failed", "repo", repo.Name, "module", info.Module, "error", err)
	}
	return &ab.Asset, nil
}

type versionInfo struct {
	Version string    `json:"Version"`
	Time    time.Time `json:"Time"`
}

func (p *Plugin) OnAssetDeleted(ctx context.Context, repo *repository.Repository, assetPath string, rt *repository.PluginRuntime) {
	if repo.Type != repository.TypeHosted {
		return
	}
	req, err := ParseGoProxyPath(assetPath)
	if err != nil || req.Kind != ReqZip {
		return
	}
	_ = p.rebuildModuleIndex(ctx, repo, req.EscapedModule, rt)
}

func (p *Plugin) rebuildModuleIndex(ctx context.Context, repo *repository.Repository, escMod string, rt *repository.PluginRuntime) error {
	mu := p.locks.Mutex(repo.ID)
	mu.Lock()
	defer mu.Unlock()

	assets, err := rt.Content.ListAssetsByRepo(ctx, repo.ID, kindZip, escMod+"/@v/")
	if err != nil {
		return err
	}
	var versions []string
	var latestVer string
	var latestTime time.Time
	for _, a := range assets {
		req, err := ParseGoProxyPath(a.Asset.Path)
		if err != nil || req.EscapedModule != escMod || req.Kind != ReqZip {
			continue
		}
		versions = append(versions, req.Version)
		if latestVer == "" || compareSemver(req.Version, latestVer) > 0 {
			latestVer = req.Version
			latestTime = a.Asset.CreatedAt.UTC()
		}
	}
	sort.Slice(versions, func(i, j int) bool {
		return compareSemver(versions[i], versions[j]) < 0
	})

	listBody := strings.Join(versions, "\n")
	if listBody != "" {
		listBody += "\n"
	}
	_, err = rt.Content.PutAsset(ctx, repo, repository.PutAssetRequest{
		Path:             escMod + "/@v/list",
		Kind:             kindMetadata,
		ContentType:      "text/plain; charset=utf-8",
		Body:             strings.NewReader(listBody),
		InternalMetadata: true,
		SkipMIMECheck:    true,
	})
	if err != nil {
		return err
	}
	if latestVer != "" {
		raw, _ := json.Marshal(versionInfo{Version: latestVer, Time: latestTime})
		_, err = rt.Content.PutAsset(ctx, repo, repository.PutAssetRequest{
			Path:             escMod + "/@latest",
			Kind:             kindMetadata,
			ContentType:      "application/json; charset=utf-8",
			Body:             bytes.NewReader(raw),
			InternalMetadata: true,
			SkipMIMECheck:    true,
		})
		if err != nil {
			return err
		}
	} else {
		_ = rt.Content.DeleteAsset(ctx, repo, escMod+"/@latest")
	}
	return nil
}

func (p *Plugin) RebuildIndex(ctx context.Context, repo *repository.Repository, rt *repository.PluginRuntime) error {
	if repo.Type != repository.TypeHosted {
		return nil
	}
	assets, err := rt.Content.ListAssetsByRepo(ctx, repo.ID, kindZip, "")
	if err != nil {
		return err
	}
	seen := make(map[string]struct{})
	for _, a := range assets {
		req, err := ParseGoProxyPath(a.Asset.Path)
		if err != nil || req.Kind != ReqZip {
			continue
		}
		seen[req.EscapedModule] = struct{}{}
	}
	for escMod := range seen {
		if err := p.rebuildModuleIndex(ctx, repo, escMod, rt); err != nil {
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
	repoURL := fmt.Sprintf("%s/repository/%s", base, repo.Name)
	cmd := fmt.Sprintf("go env -w GOPROXY=%s", repoURL)
	if repo.Type == repository.TypeHosted {
		cmd += "\ngo env -w GONOSUMDB=example.com/*"
	} else {
		cmd += ",direct"
	}
	if !allowAnon {
		cmd += "\n# Добавьте учётные данные или PAT в ~/.netrc:\n# machine <host> login YOUR_USER password YOUR_PAT"
	}
	out := []repository.Snippet{
		{
			Title:    "Подключение Go Module Proxy (GOPROXY)",
			Language: "bash",
			Command:  cmd,
		},
	}
	if repo.Type == repository.TypeHosted {
		out = append(out, repository.Snippet{
			Title:    "Публикация модуля (curl PUT .zip)",
			Language: "bash",
			Command:  fmt.Sprintf("curl -fsS -u YOUR_USER:YOUR_PAT -T mymod@v1.0.0.zip %s/example.com/mymod/@v/v1.0.0.zip", repoURL),
		})
	}
	return out
}

// compareSemver выполняет лёгкое сравнение версий вида vMAJOR.MINOR.PATCH[-prerelease].
func compareSemver(a, b string) int {
	aCore, aPre, _ := strings.Cut(strings.TrimPrefix(a, "v"), "-")
	bCore, bPre, _ := strings.Cut(strings.TrimPrefix(b, "v"), "-")
	ap := strings.Split(aCore, ".")
	bp := strings.Split(bCore, ".")
	for i := 0; i < 3; i++ {
		var ai, bi int
		if i < len(ap) {
			ai, _ = strconv.Atoi(ap[i])
		}
		if i < len(bp) {
			bi, _ = strconv.Atoi(bp[i])
		}
		if ai != bi {
			if ai < bi {
				return -1
			}
			return 1
		}
	}
	if aPre == bPre {
		return 0
	}
	if aPre == "" {
		return 1
	}
	if bPre == "" {
		return -1
	}
	if aPre < bPre {
		return -1
	}
	return 1
}
