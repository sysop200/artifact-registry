package nuget

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"artifact-registry/internal/repository"
)

const (
	FormatName = "nuget"

	kindPackage  = "nuget_package"
	kindNuspec   = "nuget_nuspec"
	kindMetadata = "nuget_metadata"

	kvCatUpstreamRes = "nuget_upstream_res"
	maxNupkgBytes    = 256 << 20
)

// Plugin реализует NuGet Server API v3 (Service Index, FlatContainer, Registration, Search, Publish + X-NuGet-ApiKey).
type Plugin struct{}

func New() *Plugin { return &Plugin{} }

func (p *Plugin) Name() string { return FormatName }

func (p *Plugin) Info() repository.FormatInfo {
	return repository.FormatInfo{
		Name:          FormatName,
		DisplayName:   "NuGet v3 (.NET / C#)",
		SupportedType: []string{repository.TypeHosted, repository.TypeProxy},
		SupportsGPG:   false,
	}
}

func (p *Plugin) ValidateConfig(_ string, _ *repository.RepositoryConfig) error {
	return nil
}

func (p *Plugin) HandleHTTP(w http.ResponseWriter, r *http.Request, repo *repository.Repository, assetPath string, rt *repository.PluginRuntime) {
	clean := strings.Trim(strings.TrimSpace(assetPath), "/")
	lower := strings.ToLower(clean)

	switch r.Method {
	case http.MethodGet, http.MethodHead:
		switch {
		case lower == "v3/index.json" || lower == "index.json" || lower == "":
			p.handleServiceIndex(w, r, repo, rt)
		case strings.HasPrefix(lower, "v3/flatcontainer/"):
			p.handleFlatContainer(w, r, repo, strings.TrimPrefix(clean, "v3/flatcontainer/"), rt)
		case strings.HasPrefix(lower, "v3/registration/"):
			p.handleRegistration(w, r, repo, strings.TrimPrefix(clean, "v3/registration/"), rt)
		case lower == "v3/search":
			p.handleSearch(w, r, repo, rt)
		default:
			http.NotFound(w, r)
		}

	case http.MethodPut:
		if repo.Type != repository.TypeHosted {
			http.Error(w, "PUT не поддерживается для proxy-репозитория", http.StatusMethodNotAllowed)
			return
		}
		if lower == "api/v2/package" || lower == "" {
			p.handlePublish(w, r, repo, rt)
			return
		}
		http.Error(w, "неподдерживаемый PUT-путь NuGet", http.StatusNotFound)

	case http.MethodDelete:
		if repo.Type != repository.TypeHosted {
			http.Error(w, "DELETE не поддерживается для proxy-репозитория", http.StatusMethodNotAllowed)
			return
		}
		if strings.HasPrefix(lower, "api/v2/package/") {
			p.handleDelete(w, r, repo, strings.TrimPrefix(clean, "api/v2/package/"), rt)
			return
		}
		http.Error(w, "ожидается DELETE /api/v2/package/{id}/{version}", http.StatusBadRequest)

	default:
		w.Header().Set("Allow", "GET, HEAD, PUT, DELETE")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func repoBaseURL(rt *repository.PluginRuntime, repo *repository.Repository) string {
	return fmt.Sprintf("%s/repository/%s", strings.TrimRight(rt.BaseURL, "/"), repo.Name)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (p *Plugin) handleServiceIndex(w http.ResponseWriter, r *http.Request, repo *repository.Repository, rt *repository.PluginRuntime) {
	base := repoBaseURL(rt, repo)
	if repo.Type == repository.TypeProxy {
		// Проксируем upstream v3/index.json для кеширования реальных URL ресурсов
		upURL := normalizeUpstreamServiceIndexURL(repo.Config.Proxy.RemoteURL)
		_, _ = rt.Proxy.Fetch(r.Context(), repo, "v3/index.json", "", repository.ProxyFetchOptions{
			IsMetadata:  true,
			Kind:        kindMetadata,
			OverrideURL: upURL,
			Transform: func(body io.Reader, _ string) (io.Reader, error) {
				raw, err := io.ReadAll(io.LimitReader(body, 4<<20))
				if err != nil {
					return nil, err
				}
				cacheUpstreamResources(r.Context(), rt, repo, raw)
				return bytes.NewReader(raw), nil
			},
		})
	}

	resources := []map[string]any{
		{"@id": base + "/v3/flatcontainer/", "@type": "PackageBaseAddress/3.0.0", "comment": "Base URL of package containers"},
		{"@id": base + "/v3/registration/", "@type": "RegistrationsBaseUrl", "comment": "Base URL of registration metadata"},
		{"@id": base + "/v3/registration/", "@type": "RegistrationsBaseUrl/3.6.0", "comment": "Base URL of registration metadata"},
		{"@id": base + "/v3/search", "@type": "SearchQueryService", "comment": "Query endpoint of NuGet Search service"},
		{"@id": base + "/v3/search", "@type": "SearchQueryService/3.5.0", "comment": "Query endpoint of NuGet Search service"},
	}
	if repo.Type == repository.TypeHosted {
		resources = append(resources, map[string]any{
			"@id":     base + "/api/v2/package",
			"@type":   "PackagePublish/2.0.0",
			"comment": "Push and delete packages",
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"version":   "3.0.0",
		"resources": resources,
	})
}

func (p *Plugin) handleFlatContainer(w http.ResponseWriter, r *http.Request, repo *repository.Repository, tail string, rt *repository.PluginRuntime) {
	tail = strings.Trim(tail, "/")
	parts := strings.Split(strings.ToLower(tail), "/")
	if len(parts) < 2 {
		http.NotFound(w, r)
		return
	}
	pkgID := parts[0]

	if repo.Type == repository.TypeProxy {
		flatBase := getUpstreamResource(r.Context(), rt, repo, "flatcontainer")
		if flatBase == "" {
			// Пробуем автоматически загрузить v3/index.json
			p.refreshProxyServiceIndex(r.Context(), rt, repo)
			flatBase = getUpstreamResource(r.Context(), rt, repo, "flatcontainer")
		}
		if flatBase == "" {
			http.Error(w, "не удалось определить upstream PackageBaseAddress/3.0.0", http.StatusBadGateway)
			return
		}
		overrideURL := strings.TrimRight(flatBase, "/") + "/" + tail
		isMeta := len(parts) == 2 && parts[1] == "index.json"
		kind := kindPackage
		if isMeta {
			kind = kindMetadata
		} else if strings.HasSuffix(tail, ".nuspec") {
			kind = kindNuspec
		}
		ab, err := rt.Proxy.Fetch(r.Context(), repo, "v3/flatcontainer/"+strings.ToLower(tail), r.URL.RawQuery, repository.ProxyFetchOptions{
			IsMetadata:  isMeta,
			Kind:        kind,
			OverrideURL: overrideURL,
		})
		if err != nil {
			repository.WriteDomainHTTPError(w, err)
			return
		}
		repository.ServeAsset(w, r, rt, ab, repository.ServeOptions{ContentDisposition: repository.DispositionInline})
		return
	}

	// Hosted
	if len(parts) == 2 && parts[1] == "index.json" {
		assets, err := rt.Content.ListAssetsByRepo(r.Context(), repo.ID, kindPackage, "packages/"+pkgID+"/")
		if err != nil {
			repository.WriteDomainHTTPError(w, err)
			return
		}
		versions := make([]string, 0, len(assets))
		seen := make(map[string]bool)
		for _, a := range assets {
			segs := strings.Split(strings.TrimPrefix(a.Asset.Path, "packages/"), "/")
			if len(segs) >= 3 && segs[0] == pkgID && !seen[segs[1]] {
				seen[segs[1]] = true
				versions = append(versions, segs[1])
			}
		}
		if len(versions) == 0 {
			http.NotFound(w, r)
			return
		}
		sort.Strings(versions)
		writeJSON(w, http.StatusOK, map[string]any{"versions": versions})
		return
	}

	if len(parts) == 3 {
		ver := parts[1]
		fname := parts[2]
		assetPath := fmt.Sprintf("packages/%s/%s/%s", pkgID, ver, fname)
		ab, err := rt.Content.GetAssetByPath(r.Context(), repo.ID, assetPath)
		if err != nil {
			repository.WriteDomainHTTPError(w, err)
			return
		}
		disp := repository.DispositionAttachment
		if strings.HasSuffix(fname, ".nuspec") {
			disp = repository.DispositionInline
		}
		repository.ServeAsset(w, r, rt, ab, repository.ServeOptions{ContentDisposition: disp})
		return
	}
	http.NotFound(w, r)
}

func (p *Plugin) handleRegistration(w http.ResponseWriter, r *http.Request, repo *repository.Repository, tail string, rt *repository.PluginRuntime) {
	tail = strings.Trim(tail, "/")
	parts := strings.Split(strings.ToLower(tail), "/")
	if len(parts) < 2 {
		http.NotFound(w, r)
		return
	}
	pkgID := parts[0]

	if repo.Type == repository.TypeProxy {
		regBase := getUpstreamResource(r.Context(), rt, repo, "registration")
		if regBase == "" {
			p.refreshProxyServiceIndex(r.Context(), rt, repo)
			regBase = getUpstreamResource(r.Context(), rt, repo, "registration")
		}
		if regBase == "" {
			http.Error(w, "не удалось определить upstream RegistrationsBaseUrl", http.StatusBadGateway)
			return
		}
		base := repoBaseURL(rt, repo)
		overrideURL := strings.TrimRight(regBase, "/") + "/" + tail
		flatUpstream := strings.TrimRight(getUpstreamResource(r.Context(), rt, repo, "flatcontainer"), "/")
		ab, err := rt.Proxy.Fetch(r.Context(), repo, "v3/registration/"+strings.ToLower(tail), r.URL.RawQuery, repository.ProxyFetchOptions{
			IsMetadata:  true,
			Kind:        kindMetadata,
			OverrideURL: overrideURL,
			Transform: func(body io.Reader, _ string) (io.Reader, error) {
				raw, err := io.ReadAll(io.LimitReader(body, 16<<20))
				if err != nil {
					return nil, err
				}
				out := string(raw)
				if flatUpstream != "" {
					out = strings.ReplaceAll(out, flatUpstream, base+"/v3/flatcontainer")
				}
				regTrim := strings.TrimRight(regBase, "/")
				out = strings.ReplaceAll(out, regTrim, base+"/v3/registration")
				return strings.NewReader(out), nil
			},
		})
		if err != nil {
			repository.WriteDomainHTTPError(w, err)
			return
		}
		repository.ServeAsset(w, r, rt, ab, repository.ServeOptions{ContentDisposition: repository.DispositionInline})
		return
	}

	// Hosted registration index
	assets, err := rt.Content.ListAssetsByRepo(r.Context(), repo.ID, kindPackage, "packages/"+pkgID+"/")
	if err != nil {
		repository.WriteDomainHTTPError(w, err)
		return
	}
	if len(assets) == 0 {
		http.NotFound(w, r)
		return
	}
	base := repoBaseURL(rt, repo)
	sort.Slice(assets, func(i, j int) bool {
		return assets[i].Asset.Path < assets[j].Asset.Path
	})
	leafItems := make([]map[string]any, 0, len(assets))
	var lowerVer, upperVer string
	for _, a := range assets {
		meta := metaFromAttrs(a.Asset.Attributes)
		if meta.ID == "" {
			continue
		}
		lID := strings.ToLower(meta.ID)
		lVer := strings.ToLower(meta.Version)
		if lowerVer == "" || lVer < lowerVer {
			lowerVer = lVer
		}
		if upperVer == "" || lVer > upperVer {
			upperVer = lVer
		}
		pkgContent := fmt.Sprintf("%s/v3/flatcontainer/%s/%s/%s.%s.nupkg", base, lID, lVer, lID, lVer)
		catalogEntry := map[string]any{
			"@id":                      fmt.Sprintf("%s/v3/registration/%s/%s.json", base, lID, lVer),
			"id":                       meta.ID,
			"version":                  meta.Version,
			"authors":                  meta.Authors,
			"description":              meta.Description,
			"summary":                  meta.Summary,
			"projectUrl":               meta.ProjectURL,
			"licenseUrl":               meta.LicenseURL,
			"requireLicenseAcceptance": meta.RequireLicenseAcceptance,
			"listed":                   true,
			"packageContent":           pkgContent,
			"tags":                     strings.Fields(meta.Tags),
		}
		if len(meta.DependencyGroups) > 0 {
			var dgs []map[string]any
			for _, g := range meta.DependencyGroups {
				var deps []map[string]any
				for _, d := range g.Dependencies {
					deps = append(deps, map[string]any{"id": d.ID, "range": d.Range})
				}
				dgs = append(dgs, map[string]any{"targetFramework": g.TargetFramework, "dependencies": deps})
			}
			catalogEntry["dependencyGroups"] = dgs
		}
		leafItems = append(leafItems, map[string]any{
			"@id":            fmt.Sprintf("%s/v3/registration/%s/%s.json", base, lID, lVer),
			"catalogEntry":   catalogEntry,
			"packageContent": pkgContent,
		})
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"@id":   fmt.Sprintf("%s/v3/registration/%s/index.json", base, pkgID),
		"count": 1,
		"items": []map[string]any{
			{
				"@id":   fmt.Sprintf("%s/v3/registration/%s/index.json#page/%s/%s", base, pkgID, lowerVer, upperVer),
				"count": len(leafItems),
				"lower": lowerVer,
				"upper": upperVer,
				"items": leafItems,
			},
		},
	})
}

func (p *Plugin) handleSearch(w http.ResponseWriter, r *http.Request, repo *repository.Repository, rt *repository.PluginRuntime) {
	if repo.Type == repository.TypeProxy {
		searchURL := getUpstreamResource(r.Context(), rt, repo, "search")
		if searchURL == "" {
			p.refreshProxyServiceIndex(r.Context(), rt, repo)
			searchURL = getUpstreamResource(r.Context(), rt, repo, "search")
		}
		if searchURL == "" {
			http.Error(w, "не удалось определить upstream SearchQueryService", http.StatusBadGateway)
			return
		}
		u, err := url.Parse(searchURL)
		if err != nil {
			http.Error(w, "некорректный upstream search URL", http.StatusBadGateway)
			return
		}
		u.RawQuery = r.URL.RawQuery
		req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, u.String(), nil)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		resp, err := rt.HTTPClient.Do(req)
		if err != nil {
			repository.WriteDomainHTTPError(w, fmt.Errorf("%w: %v", repository.ErrUpstreamUnavailable, err))
			return
		}
		defer func() { _ = resp.Body.Close() }()
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, io.LimitReader(resp.Body, 8<<20))
		return
	}

	q := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
	skip, _ := strconv.Atoi(r.URL.Query().Get("skip"))
	take, _ := strconv.Atoi(r.URL.Query().Get("take"))
	if take <= 0 || take > 100 {
		take = 20
	}
	prerelease := strings.EqualFold(r.URL.Query().Get("prerelease"), "true")

	assets, err := rt.Content.ListAssetsByRepo(r.Context(), repo.ID, kindPackage, "packages/")
	if err != nil {
		repository.WriteDomainHTTPError(w, err)
		return
	}

	type pkgGroup struct {
		latest   NuspecMeta
		versions []string
	}
	groups := make(map[string]*pkgGroup)
	for _, a := range assets {
		meta := metaFromAttrs(a.Asset.Attributes)
		if meta.ID == "" {
			continue
		}
		isPre := strings.Contains(meta.Version, "-")
		if isPre && !prerelease {
			continue
		}
		if q != "" &&
			!strings.Contains(strings.ToLower(meta.ID), q) &&
			!strings.Contains(strings.ToLower(meta.Description), q) &&
			!strings.Contains(strings.ToLower(meta.Tags), q) {
			continue
		}
		key := strings.ToLower(meta.ID)
		g, ok := groups[key]
		if !ok {
			g = &pkgGroup{latest: meta}
			groups[key] = g
		}
		g.versions = append(g.versions, meta.Version)
		if meta.Version > g.latest.Version {
			g.latest = meta
		}
	}

	keys := make([]string, 0, len(groups))
	for k := range groups {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	total := len(keys)
	if skip > total {
		skip = total
	}
	end := skip + take
	if end > total {
		end = total
	}

	base := repoBaseURL(rt, repo)
	data := make([]map[string]any, 0, end-skip)
	for _, k := range keys[skip:end] {
		g := groups[k]
		sort.Strings(g.versions)
		verList := make([]map[string]any, 0, len(g.versions))
		for _, v := range g.versions {
			verList = append(verList, map[string]any{
				"@id":       fmt.Sprintf("%s/v3/registration/%s/%s.json", base, k, strings.ToLower(v)),
				"version":   v,
				"downloads": 0,
			})
		}
		data = append(data, map[string]any{
			"@id":            fmt.Sprintf("%s/v3/registration/%s/index.json", base, k),
			"registration":   fmt.Sprintf("%s/v3/registration/%s/index.json", base, k),
			"id":             g.latest.ID,
			"version":        g.latest.Version,
			"description":    g.latest.Description,
			"summary":        g.latest.Summary,
			"title":          g.latest.Title,
			"authors":        []string{g.latest.Authors},
			"tags":           strings.Fields(g.latest.Tags),
			"totalDownloads": 0,
			"verified":       false,
			"versions":       verList,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"totalHits": total,
		"data":      data,
	})
}

func (p *Plugin) handlePublish(w http.ResponseWriter, r *http.Request, repo *repository.Repository, rt *repository.PluginRuntime) {
	var bodyReader io.Reader = r.Body
	if strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "multipart/") {
		r.Body = http.MaxBytesReader(w, r.Body, maxNupkgBytes)
		if err := r.ParseMultipartForm(4 << 20); err != nil {
			http.Error(w, "ошибка разбора multipart-формы: "+err.Error(), http.StatusBadRequest)
			return
		}
		defer func() {
			if r.MultipartForm != nil {
				_ = r.MultipartForm.RemoveAll()
			}
		}()
		f, _, err := r.FormFile("package")
		if err != nil {
			// Некоторые клиенты используют имя поля "file"
			f, _, err = r.FormFile("file")
		}
		if err != nil {
			http.Error(w, "отсутствует файл package (.nupkg)", http.StatusBadRequest)
			return
		}
		defer func() { _ = f.Close() }()
		bodyReader = f
	}

	raw, err := io.ReadAll(repository.NewLimitedUploadReader(bodyReader, maxNupkgBytes))
	if err != nil {
		repository.WriteDomainHTTPError(w, err)
		return
	}
	actor := repository.ActorFromContext(r.Context())
	if _, err := p.storeNupkg(r.Context(), repo, raw, actor.Username, actor.ClientIP, rt); err != nil {
		repository.WriteDomainHTTPError(w, err)
		return
	}
	w.WriteHeader(http.StatusCreated)
}

func (p *Plugin) handleDelete(w http.ResponseWriter, r *http.Request, repo *repository.Repository, tail string, rt *repository.PluginRuntime) {
	parts := strings.Split(strings.Trim(strings.ToLower(tail), "/"), "/")
	if len(parts) != 2 {
		http.Error(w, "ожидается DELETE /api/v2/package/{id}/{version}", http.StatusBadRequest)
		return
	}
	pkgID, ver := parts[0], parts[1]
	nupkgPath := fmt.Sprintf("packages/%s/%s/%s.%s.nupkg", pkgID, ver, pkgID, ver)
	nuspecPath := fmt.Sprintf("packages/%s/%s/%s.nuspec", pkgID, ver, pkgID)
	if err := rt.Content.DeleteAsset(r.Context(), repo, nupkgPath); err != nil {
		repository.WriteDomainHTTPError(w, err)
		return
	}
	_ = rt.Content.DeleteAsset(r.Context(), repo, nuspecPath)
	w.WriteHeader(http.StatusOK)
}

func (p *Plugin) HandleUpload(ctx context.Context, repo *repository.Repository, in repository.UploadInput, rt *repository.PluginRuntime) (*repository.Asset, error) {
	if repo.Type != repository.TypeHosted {
		return nil, repository.ErrWriteDenied
	}
	raw, err := io.ReadAll(repository.NewLimitedUploadReader(in.Body, maxNupkgBytes))
	if err != nil {
		return nil, err
	}
	return p.storeNupkg(ctx, repo, raw, in.UploadedBy, in.ClientIP, rt)
}

func (p *Plugin) storeNupkg(ctx context.Context, repo *repository.Repository, raw []byte, user, ip string, rt *repository.PluginRuntime) (*repository.Asset, error) {
	meta, err := ParseNupkg(raw)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", repository.ErrInvalidConfiguration, err)
	}
	lID := strings.ToLower(meta.ID)
	lVer := strings.ToLower(meta.Version)
	nupkgPath := fmt.Sprintf("packages/%s/%s/%s.%s.nupkg", lID, lVer, lID, lVer)
	nuspecPath := fmt.Sprintf("packages/%s/%s/%s.nuspec", lID, lVer, lID)

	attrs := map[string]any{
		"nuget.id":      meta.ID,
		"nuget.version": meta.Version,
		"nuget.authors": meta.Authors,
		"nuget.tags":    meta.Tags,
		"nuget.meta":    meta,
	}
	ab, err := rt.Content.PutAsset(ctx, repo, repository.PutAssetRequest{
		Path:        nupkgPath,
		Kind:        kindPackage,
		ContentType: "application/zip",
		Body:        bytes.NewReader(raw),
		Component: &repository.ComponentCoord{
			Name:              meta.ID,
			Version:           meta.Version,
			NormalizedVersion: lVer,
			BaseVersion:       meta.Version,
			Kind:              kindPackage,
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
	if len(meta.RawXML) > 0 {
		_, _ = rt.Content.PutAsset(ctx, repo, repository.PutAssetRequest{
			Path:             nuspecPath,
			Kind:             kindNuspec,
			ContentType:      "application/xml",
			Body:             bytes.NewReader(meta.RawXML),
			CreatedBy:        user,
			CreatedByIP:      ip,
			InternalMetadata: true,
			SkipMIMECheck:    true,
		})
	}
	return &ab.Asset, nil
}

func (p *Plugin) RebuildIndex(_ context.Context, _ *repository.Repository, _ *repository.PluginRuntime) error {
	return nil
}

func (p *Plugin) OnAssetDeleted(_ context.Context, _ *repository.Repository, _ string, _ *repository.PluginRuntime) {
}

func (p *Plugin) BuildSnippets(baseURL string, repo *repository.Repository, asset *repository.Asset) []repository.Snippet {
	return p.buildSnippets(baseURL, repo, asset, true)
}

func (p *Plugin) BuildSnippetsWithContext(ctx context.Context, baseURL string, repo *repository.Repository, asset *repository.Asset, rt *repository.PluginRuntime) []repository.Snippet {
	return p.buildSnippets(baseURL, repo, asset, repository.CanAnonymousReadRepo(ctx, rt, repo))
}

func (p *Plugin) buildSnippets(baseURL string, repo *repository.Repository, _ *repository.Asset, allowAnon bool) []repository.Snippet {
	indexURL := fmt.Sprintf("%s/repository/%s/v3/index.json", strings.TrimRight(baseURL, "/"), repo.Name)
	addCmd := fmt.Sprintf("dotnet nuget add source %s --name %s", indexURL, repo.Name)
	if !allowAnon {
		addCmd += " --username YOUR_USER --password YOUR_PAT --store-password-in-clear-text"
	}
	out := []repository.Snippet{
		{
			Title:    "Подключение NuGet v3 источника (dotnet CLI)",
			Language: "bash",
			Command:  addCmd,
		},
	}
	if repo.Type == repository.TypeHosted {
		pushURL := fmt.Sprintf("%s/repository/%s/api/v2/package", strings.TrimRight(baseURL, "/"), repo.Name)
		out = append(out, repository.Snippet{
			Title:    "Публикация пакета (X-NuGet-ApiKey = PAT)",
			Language: "bash",
			Command:  fmt.Sprintf("dotnet nuget push MyPackage.1.0.0.nupkg --api-key ar_pat_YOUR_TOKEN --source %s", pushURL),
		})
	}
	return out
}

func normalizeUpstreamServiceIndexURL(remoteURL string) string {
	trimmed := strings.TrimRight(strings.TrimSpace(remoteURL), "/")
	if strings.HasSuffix(strings.ToLower(trimmed), ".json") {
		return trimmed
	}
	return trimmed + "/v3/index.json"
}

type upstreamServiceIndex struct {
	Resources []struct {
		ID   string `json:"@id"`
		Type string `json:"@type"`
	} `json:"resources"`
}

func cacheUpstreamResources(ctx context.Context, rt *repository.PluginRuntime, repo *repository.Repository, raw []byte) {
	if rt == nil || rt.Manager == nil {
		return
	}
	var idx upstreamServiceIndex
	if err := json.Unmarshal(raw, &idx); err != nil {
		return
	}
	for _, res := range idx.Resources {
		switch res.Type {
		case "PackageBaseAddress/3.0.0":
			_ = rt.Manager.SetKV(ctx, repo.ID, kvCatUpstreamRes, "flatcontainer", res.ID)
		case "RegistrationsBaseUrl/3.6.0", "RegistrationsBaseUrl":
			if cur, _, _ := rt.Manager.GetKV(ctx, repo.ID, kvCatUpstreamRes, "registration"); cur == "" || res.Type == "RegistrationsBaseUrl/3.6.0" {
				_ = rt.Manager.SetKV(ctx, repo.ID, kvCatUpstreamRes, "registration", res.ID)
			}
		case "SearchQueryService/3.5.0", "SearchQueryService":
			if cur, _, _ := rt.Manager.GetKV(ctx, repo.ID, kvCatUpstreamRes, "search"); cur == "" || res.Type == "SearchQueryService/3.5.0" {
				_ = rt.Manager.SetKV(ctx, repo.ID, kvCatUpstreamRes, "search", res.ID)
			}
		}
	}
}

func getUpstreamResource(ctx context.Context, rt *repository.PluginRuntime, repo *repository.Repository, key string) string {
	if rt == nil || rt.Manager == nil {
		return ""
	}
	val, _, _ := rt.Manager.GetKV(ctx, repo.ID, kvCatUpstreamRes, key)
	return val
}

func (p *Plugin) refreshProxyServiceIndex(ctx context.Context, rt *repository.PluginRuntime, repo *repository.Repository) {
	upURL := normalizeUpstreamServiceIndexURL(repo.Config.Proxy.RemoteURL)
	_, _ = rt.Proxy.Fetch(ctx, repo, "v3/index.json", "", repository.ProxyFetchOptions{
		IsMetadata:  true,
		Kind:        kindMetadata,
		OverrideURL: upURL,
		Transform: func(body io.Reader, _ string) (io.Reader, error) {
			raw, err := io.ReadAll(io.LimitReader(body, 4<<20))
			if err != nil {
				return nil, err
			}
			cacheUpstreamResources(ctx, rt, repo, raw)
			return bytes.NewReader(raw), nil
		},
	})
}

func metaFromAttrs(attrs map[string]any) NuspecMeta {
	var meta NuspecMeta
	if raw, ok := attrs["nuget.meta"]; ok && raw != nil {
		if b, err := json.Marshal(raw); err == nil {
			_ = json.Unmarshal(b, &meta)
		}
	}
	return meta
}
