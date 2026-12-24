package pypi

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"regexp"
	"sort"
	"strings"

	"artifact-registry/internal/repository"
)

const (
	FormatName         = "pypi"
	kvUpstreamURLCat   = "pypi_upstream_url"
	pep691JSONMime     = "application/vnd.pypi.simple.v1+json"
	pep503HTMLMime     = "text/html; charset=utf-8"
)

var hrefRe = regexp.MustCompile(`(?i)href\s*=\s*"([^"]+)"`)

// Plugin реализует формат PyPI (PEP 503 HTML, PEP 691 JSON, twine upload, proxy с переписыванием ссылок).
type Plugin struct{}

func New() *Plugin { return &Plugin{} }

func (p *Plugin) Name() string { return FormatName }

func (p *Plugin) Info() repository.FormatInfo {
	return repository.FormatInfo{
		Name:          FormatName,
		DisplayName:   "PyPI (pip / twine)",
		SupportedType: []string{repository.TypeHosted, repository.TypeProxy},
		SupportsGPG:   false,
	}
}

func (p *Plugin) ValidateConfig(_ string, _ *repository.RepositoryConfig) error {
	return nil
}

func wantsPEP691JSON(r *http.Request) bool {
	return strings.Contains(strings.ToLower(r.Header.Get("Accept")), "application/vnd.pypi.simple.v1+json")
}

func (p *Plugin) HandleHTTP(w http.ResponseWriter, r *http.Request, repo *repository.Repository, assetPath string, rt *repository.PluginRuntime) {
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		if assetPath == "simple" || assetPath == "" {
			if repo.Type == repository.TypeProxy {
				p.handleProxySimpleRoot(w, r, repo, rt)
				return
			}
			p.handleHostedSimpleRoot(w, r, repo, rt)
			return
		}
		if strings.HasPrefix(assetPath, "simple/") {
			pkgSeg := strings.Trim(strings.TrimPrefix(assetPath, "simple/"), "/")
			if pkgSeg == "" {
				if repo.Type == repository.TypeProxy {
					p.handleProxySimpleRoot(w, r, repo, rt)
					return
				}
				p.handleHostedSimpleRoot(w, r, repo, rt)
				return
			}
			// PEP 503 требует trailing slash на /simple/<pkg>/
			if !strings.HasSuffix(r.URL.Path, "/") {
				target := path.Clean("/"+strings.TrimLeft(r.URL.Path, "/")) + "/"
				if !strings.HasPrefix(target, "//") {
					http.Redirect(w, r, target, http.StatusMovedPermanently)
					return
				}
			}
			if repo.Type == repository.TypeProxy {
				p.handleProxySimplePkg(w, r, repo, NormalizeName(pkgSeg), rt)
				return
			}
			p.handleHostedSimplePkg(w, r, repo, NormalizeName(pkgSeg), rt)
			return
		}
		if strings.HasPrefix(assetPath, "packages/") {
			if repo.Type == repository.TypeProxy {
				p.handleProxyPackage(w, r, repo, assetPath, rt)
				return
			}
			ab, err := rt.Content.GetAssetByPath(r.Context(), repo.ID, assetPath)
			if err != nil {
				repository.WriteDomainHTTPError(w, err)
				return
			}
			repository.ServeAsset(w, r, rt, ab, repository.ServeOptions{})
			return
		}
		http.NotFound(w, r)

	case http.MethodPost:
		// Стандартная загрузка twine upload (POST /repository/{repo}/ или /legacy/)
		if repo.Type != repository.TypeHosted {
			http.Error(w, "POST не поддерживается для proxy-репозитория", http.StatusMethodNotAllowed)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 2<<30)
		if err := r.ParseMultipartForm(4 << 20); err != nil {
			http.Error(w, "invalid multipart form: "+err.Error(), http.StatusBadRequest)
			return
		}
		defer func() {
			if r.MultipartForm != nil {
				_ = r.MultipartForm.RemoveAll()
			}
		}()
		f, fh, err := r.FormFile("content")
		if err != nil {
			f, fh, err = r.FormFile("file")
		}
		if err != nil {
			http.Error(w, "multipart field 'content' is required", http.StatusBadRequest)
			return
		}
		defer func() { _ = f.Close() }()

		actor := repository.ActorFromContext(r.Context())
		asset, err := p.storePackage(r.Context(), repo, fh.Filename, f, map[string]string{
			"name":            r.FormValue("name"),
			"version":         r.FormValue("version"),
			"requires_python": r.FormValue("requires_python"),
			"summary":         r.FormValue("summary"),
			"sha256_digest":   r.FormValue("sha256_digest"),
			"md5_digest":      r.FormValue("md5_digest"),
		}, actor.Username, actor.ClientIP, rt)
		if err != nil {
			repository.WriteDomainHTTPError(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(asset)

	case http.MethodDelete:
		if repo.Type != repository.TypeHosted {
			http.Error(w, "DELETE не поддерживается для proxy-репозитория", http.StatusMethodNotAllowed)
			return
		}
		if err := rt.Content.DeleteAsset(r.Context(), repo, assetPath); err != nil {
			repository.WriteDomainHTTPError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)

	default:
		w.Header().Set("Allow", "GET, HEAD, POST, DELETE")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (p *Plugin) HandleUpload(ctx context.Context, repo *repository.Repository, in repository.UploadInput, rt *repository.PluginRuntime) (*repository.Asset, error) {
	if repo.Type != repository.TypeHosted {
		return nil, repository.ErrWriteDenied
	}
	return p.storePackage(ctx, repo, in.Filename, in.Body, in.Fields, in.UploadedBy, in.ClientIP, rt)
}

func (p *Plugin) storePackage(
	ctx context.Context,
	repo *repository.Repository,
	filename string,
	body io.Reader,
	fields map[string]string,
	actor, clientIP string,
	rt *repository.PluginRuntime,
) (*repository.Asset, error) {
	baseName := path.Base(strings.TrimSpace(filename))
	if baseName == "" || baseName == "." || baseName == "/" {
		return nil, fmt.Errorf("%w: имя файла пакета обязательно", repository.ErrInvalidPath)
	}

	tmp, err := os.CreateTemp("", "ar-pypi-*"+path.Ext(baseName))
	if err != nil {
		return nil, fmt.Errorf("create temp pypi file: %w", err)
	}
	tmpPath := tmp.Name()
	defer func() {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
	}()

	h256 := sha256.New()
	hMD5 := md5.New()
	if _, err := io.Copy(io.MultiWriter(tmp, h256, hMD5), body); err != nil {
		return nil, fmt.Errorf("buffer pypi file: %w", err)
	}
	actualSHA256 := hex.EncodeToString(h256.Sum(nil))
	actualMD5 := hex.EncodeToString(hMD5.Sum(nil))

	if want := strings.TrimSpace(fields["sha256_digest"]); want != "" && !strings.EqualFold(want, actualSHA256) {
		return nil, fmt.Errorf("sha256_digest mismatch: expected %s, got %s", want, actualSHA256)
	}
	if want := strings.TrimSpace(fields["md5_digest"]); want != "" && !strings.EqualFold(want, actualMD5) {
		return nil, fmt.Errorf("md5_digest mismatch: expected %s, got %s", want, actualMD5)
	}

	meta, err := ParseDistributionFile(tmpPath, baseName)
	if err != nil {
		if fields["name"] != "" && fields["version"] != "" {
			meta = &PackageMetadata{
				Name:           fields["name"],
				NormalizedName: NormalizeName(fields["name"]),
				Version:        fields["version"],
			}
		} else {
			return nil, fmt.Errorf("некорректный PyPI-пакет: %w", err)
		}
	}
	if meta.RequiresPython == "" && fields["requires_python"] != "" {
		meta.RequiresPython = fields["requires_python"]
	}
	if meta.Summary == "" && fields["summary"] != "" {
		meta.Summary = fields["summary"]
	}

	assetPath := fmt.Sprintf("packages/%s/%s/%s", meta.NormalizedName, meta.Version, baseName)
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}

	ab, err := rt.Content.PutAsset(ctx, repo, repository.PutAssetRequest{
		Path: assetPath,
		Kind: "pypi_package",
		Body: tmp,
		Component: &repository.ComponentCoord{
			Namespace: "pypi",
			Name:      meta.NormalizedName,
			Version:   meta.Version,
			Kind:      "pypi",
			Attributes: map[string]any{
				"display_name":    meta.Name,
				"summary":         meta.Summary,
				"requires_python": meta.RequiresPython,
				"author":          meta.Author,
				"license":         meta.License,
				"classifiers":     meta.Classifiers,
			},
		},
		Attributes: map[string]any{
			"pypi.name":            meta.NormalizedName,
			"pypi.display_name":    meta.Name,
			"pypi.version":         meta.Version,
			"pypi.filename":        baseName,
			"pypi.requires_python": meta.RequiresPython,
		},
		CreatedBy:   actor,
		CreatedByIP: clientIP,
	})
	if err != nil {
		return nil, err
	}
	return &ab.Asset, nil
}

func (p *Plugin) handleHostedSimpleRoot(w http.ResponseWriter, r *http.Request, repo *repository.Repository, rt *repository.PluginRuntime) {
	assets, err := rt.Content.ListAssetsByRepo(r.Context(), repo.ID, "pypi_package", "packages/")
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	nameSet := make(map[string]struct{})
	for _, a := range assets {
		if n, _ := a.Asset.Attributes["pypi.name"].(string); n != "" {
			nameSet[n] = struct{}{}
		}
	}
	names := make([]string, 0, len(nameSet))
	for n := range nameSet {
		names = append(names, n)
	}
	sort.Strings(names)

	if wantsPEP691JSON(r) {
		type proj struct {
			Name string `json:"name"`
		}
		projects := make([]proj, 0, len(names))
		for _, n := range names {
			projects = append(projects, proj{Name: n})
		}
		w.Header().Set("Content-Type", pep691JSONMime)
		w.WriteHeader(http.StatusOK)
		if r.Method != http.MethodHead {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"meta":     map[string]string{"api-version": "1.1"},
				"projects": projects,
			})
		}
		return
	}

	var b strings.Builder
	b.WriteString("<!DOCTYPE html>\n<html><head><meta name=\"pypi:repository-version\" content=\"1.1\"><title>Simple Index</title></head><body>\n")
	for _, n := range names {
		fmt.Fprintf(&b, "<a href=\"%s/\">%s</a><br/>\n", html.EscapeString(n), html.EscapeString(n))
	}
	b.WriteString("</body></html>\n")
	w.Header().Set("Content-Type", pep503HTMLMime)
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = io.WriteString(w, b.String())
	}
}

func (p *Plugin) handleHostedSimplePkg(w http.ResponseWriter, r *http.Request, repo *repository.Repository, normName string, rt *repository.PluginRuntime) {
	prefix := fmt.Sprintf("packages/%s/", normName)
	assets, err := rt.Content.ListAssetsByRepo(r.Context(), repo.ID, "pypi_package", prefix)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if len(assets) == 0 {
		http.NotFound(w, r)
		return
	}

	if wantsPEP691JSON(r) {
		type fileEntry struct {
			Filename       string            `json:"filename"`
			URL            string            `json:"url"`
			Hashes         map[string]string `json:"hashes"`
			RequiresPython string            `json:"requires-python,omitempty"`
		}
		files := make([]fileEntry, 0, len(assets))
		for _, a := range assets {
			fname := path.Base(a.Asset.Path)
			reqPy, _ := a.Asset.Attributes["pypi.requires_python"].(string)
			files = append(files, fileEntry{
				Filename:       fname,
				URL:            "../../" + a.Asset.Path,
				Hashes:         map[string]string{"sha256": a.Blob.Checksums.SHA256},
				RequiresPython: reqPy,
			})
		}
		w.Header().Set("Content-Type", pep691JSONMime)
		w.WriteHeader(http.StatusOK)
		if r.Method != http.MethodHead {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"meta":  map[string]string{"api-version": "1.1"},
				"name":  normName,
				"files": files,
			})
		}
		return
	}

	var b strings.Builder
	fmt.Fprintf(&b, "<!DOCTYPE html>\n<html><head><meta name=\"pypi:repository-version\" content=\"1.1\"><title>Links for %s</title></head><body>\n<h1>Links for %s</h1>\n",
		html.EscapeString(normName), html.EscapeString(normName))
	for _, a := range assets {
		fname := path.Base(a.Asset.Path)
		reqPy, _ := a.Asset.Attributes["pypi.requires_python"].(string)
		href := fmt.Sprintf("../../%s#sha256=%s", a.Asset.Path, a.Blob.Checksums.SHA256)
		if reqPy != "" {
			fmt.Fprintf(&b, "<a href=\"%s\" data-requires-python=\"%s\">%s</a><br/>\n",
				html.EscapeString(href), html.EscapeString(reqPy), html.EscapeString(fname))
		} else {
			fmt.Fprintf(&b, "<a href=\"%s\">%s</a><br/>\n",
				html.EscapeString(href), html.EscapeString(fname))
		}
	}
	b.WriteString("</body></html>\n")
	w.Header().Set("Content-Type", pep503HTMLMime)
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = io.WriteString(w, b.String())
	}
}

func (p *Plugin) handleProxySimpleRoot(w http.ResponseWriter, r *http.Request, repo *repository.Repository, rt *repository.PluginRuntime) {
	ab, err := rt.Proxy.Fetch(r.Context(), repo, "simple/index.html", "", repository.ProxyFetchOptions{
		IsMetadata:  true,
		Kind:        "pypi_metadata",
		OverrideURL: strings.TrimRight(repo.Config.Proxy.RemoteURL, "/") + "/simple/",
	})
	if err != nil {
		repository.WriteDomainHTTPError(w, err)
		return
	}
	repository.ServeAsset(w, r, rt, ab, repository.ServeOptions{})
}

func (p *Plugin) handleProxySimplePkg(w http.ResponseWriter, r *http.Request, repo *repository.Repository, normName string, rt *repository.PluginRuntime) {
	upstreamBase := strings.TrimRight(repo.Config.Proxy.RemoteURL, "/")
	upstreamIndexURL := upstreamBase + "/simple/" + normName + "/"
	cachePath := fmt.Sprintf("simple/%s/index.html", normName)

	ab, err := rt.Proxy.Fetch(r.Context(), repo, cachePath, "", repository.ProxyFetchOptions{
		IsMetadata:  true,
		Kind:        "pypi_metadata",
		OverrideURL: upstreamIndexURL,
		Headers:     map[string]string{"Accept": "text/html"},
		Transform: func(body io.Reader, _ string) (io.Reader, error) {
			raw, err := io.ReadAll(io.LimitReader(body, 16*1024*1024))
			if err != nil {
				return nil, err
			}
			baseParsed, _ := url.Parse(upstreamIndexURL)
			rewritten := hrefRe.ReplaceAllStringFunc(string(raw), func(match string) string {
				sub := hrefRe.FindStringSubmatch(match)
				if len(sub) < 2 {
					return match
				}
				origHref := html.UnescapeString(sub[1])
				parsed, err := url.Parse(origHref)
				if err != nil {
					return match
				}
				resolved := origHref
				if baseParsed != nil {
					resolved = baseParsed.ResolveReference(parsed).String()
				}
				// Разделяем fragment (#sha256=...) и чистый URL файла
				cleanURL, frag, _ := strings.Cut(resolved, "#")
				fname := path.Base(parsed.Path)
				if fname == "" || fname == "." || fname == "/" {
					return match
				}
				localRel := fmt.Sprintf("packages/%s/%s", normName, fname)
				_ = rt.Manager.SetKV(r.Context(), repo.ID, kvUpstreamURLCat, localRel, cleanURL)
				newHref := "../../" + localRel
				if frag != "" {
					newHref += "#" + frag
				}
				return fmt.Sprintf(`href="%s"`, html.EscapeString(newHref))
			})
			return bytes.NewReader([]byte(rewritten)), nil
		},
	})
	if err != nil {
		repository.WriteDomainHTTPError(w, err)
		return
	}
	repository.ServeAsset(w, r, rt, ab, repository.ServeOptions{})
}

func resolveProxyPackageTarget(assetPath string, lookupKV func(key string) (string, bool), remoteURL string) (overrideURL string, isPEP658Meta bool) {
	isPEP658Meta = strings.HasSuffix(assetPath, ".metadata")
	if u, ok := lookupKV(assetPath); ok && u != "" {
		return u, isPEP658Meta
	}
	if isPEP658Meta {
		basePath := strings.TrimSuffix(assetPath, ".metadata")
		if baseURL, ok := lookupKV(basePath); ok && baseURL != "" {
			return baseURL + ".metadata", true
		}
	}
	return strings.TrimRight(remoteURL, "/") + "/" + assetPath, isPEP658Meta
}

func (p *Plugin) handleProxyPackage(w http.ResponseWriter, r *http.Request, repo *repository.Repository, assetPath string, rt *repository.PluginRuntime) {
	overrideURL, isPEP658Meta := resolveProxyPackageTarget(assetPath, func(key string) (string, bool) {
		v, ok, _ := rt.Manager.GetKV(r.Context(), repo.ID, kvUpstreamURLCat, key)
		return v, ok
	}, repo.Config.Proxy.RemoteURL)

	kind := "pypi_package"
	var comp *repository.ComponentCoord
	if isPEP658Meta {
		kind = "pypi_metadata"
	} else if meta, _ := parseFromFilename(path.Base(assetPath)); meta != nil {
		comp = &repository.ComponentCoord{
			Namespace: "pypi",
			Name:      meta.NormalizedName,
			Version:   meta.Version,
			Kind:      "pypi",
		}
	}
	ab, err := rt.Proxy.Fetch(r.Context(), repo, assetPath, "", repository.ProxyFetchOptions{
		IsMetadata:  isPEP658Meta,
		Kind:        kind,
		Component:   comp,
		OverrideURL: overrideURL,
	})
	if err != nil {
		repository.WriteDomainHTTPError(w, err)
		return
	}
	repository.ServeAsset(w, r, rt, ab, repository.ServeOptions{})
}

func (p *Plugin) RebuildIndex(_ context.Context, _ *repository.Repository, _ *repository.PluginRuntime) error {
	return nil
}

func (p *Plugin) OnAssetDeleted(_ context.Context, _ *repository.Repository, _ string, _ *repository.PluginRuntime) {
}

func (p *Plugin) BuildSnippets(baseURL string, repo *repository.Repository, asset *repository.Asset) []repository.Snippet {
	base := strings.TrimRight(baseURL, "/")
	repoURL := fmt.Sprintf("%s/repository/%s", base, repo.Name)
	pkgName := "<package>"
	if asset != nil {
		if n, _ := asset.Attributes["pypi.name"].(string); n != "" {
			pkgName = n
		}
	}
	out := []repository.Snippet{
		{
			Title:    "Настройка pip в ОС (~/.config/pip/pip.conf)",
			Language: "ini",
			Command:  fmt.Sprintf("[global]\nindex-url = %s/simple/", repoURL),
		},
		{
			Title:    "Установить пакет через pip",
			Language: "bash",
			Command:  fmt.Sprintf("pip install --index-url %s/simple/ %s", repoURL, pkgName),
		},
	}
	if repo.Type == repository.TypeHosted {
		out = append(out, repository.Snippet{
			Title:    "Загрузить пакет через twine",
			Language: "bash",
			Command:  fmt.Sprintf("twine upload --repository-url %s/ -u <user> -p <token> dist/*", repoURL),
		})
	}
	return out
}
