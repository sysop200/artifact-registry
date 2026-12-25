package raw

import (
	"context"
	"fmt"
	"net/http"
	"path"
	"strings"

	"artifact-registry/internal/repository"
)

const FormatName = "raw"

// Plugin реализует формат Raw (произвольная иерархия файлов, hosted и proxy).
type Plugin struct{}

func New() *Plugin { return &Plugin{} }

func (p *Plugin) Name() string { return FormatName }

func (p *Plugin) Info() repository.FormatInfo {
	return repository.FormatInfo{
		Name:          FormatName,
		DisplayName:   "Raw (Произвольные файлы)",
		SupportedType: []string{repository.TypeHosted, repository.TypeProxy},
		SupportsGPG:   false,
	}
}

func (p *Plugin) ValidateConfig(_ string, cfg *repository.RepositoryConfig) error {
	if cfg.Raw == nil {
		cfg.Raw = &repository.RawConfig{
			ContentDisposition: repository.DispositionInline,
			RedirectIndex:      false,
		}
	}
	switch strings.ToUpper(strings.TrimSpace(cfg.Raw.ContentDisposition)) {
	case "", repository.DispositionInline:
		cfg.Raw.ContentDisposition = repository.DispositionInline
	case repository.DispositionAttachment:
		cfg.Raw.ContentDisposition = repository.DispositionAttachment
	default:
		return fmt.Errorf("%w: content_disposition должен быть INLINE или ATTACHMENT", repository.ErrInvalidConfiguration)
	}
	return nil
}

func (p *Plugin) HandleHTTP(w http.ResponseWriter, r *http.Request, repo *repository.Repository, assetPath string, rt *repository.PluginRuntime) {
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		if assetPath == "" {
			if repo.Config.Raw != nil && repo.Config.Raw.RedirectIndex {
				http.Redirect(w, r, fmt.Sprintf("/repository/%s/index.html", repo.Name), http.StatusFound)
				return
			}
			http.NotFound(w, r)
			return
		}
		if repo.Type == repository.TypeProxy && strings.HasSuffix(r.URL.Path, "/") {
			http.NotFound(w, r)
			return
		}
		var (
			ab  *repository.AssetWithBlob
			err error
		)
		if repo.Type == repository.TypeProxy {
			dir, file := splitRawCoords(assetPath)
			ab, err = rt.Proxy.Fetch(r.Context(), repo, assetPath, r.URL.RawQuery, repository.ProxyFetchOptions{
				IsMetadata:        false,
				Kind:              "raw",
				RejectDirRedirect: true,
				Component: &repository.ComponentCoord{
					Namespace: dir,
					Name:      file,
					Kind:      "raw",
				},
			})
		} else {
			ab, err = rt.Content.GetAssetByPath(r.Context(), repo.ID, assetPath)
		}
		if err != nil {
			repository.WriteDomainHTTPError(w, err)
			return
		}
		disp := repository.DispositionInline
		if repo.Config.Raw != nil && repo.Config.Raw.ContentDisposition != "" {
			disp = repo.Config.Raw.ContentDisposition
		}
		repository.ServeAsset(w, r, rt, ab, repository.ServeOptions{ContentDisposition: disp})

	case http.MethodPut:
		if repo.Type != repository.TypeHosted {
			http.Error(w, "PUT не поддерживается для proxy-репозитория", http.StatusMethodNotAllowed)
			return
		}
		if assetPath == "" {
			http.Error(w, "не указан путь файла", http.StatusBadRequest)
			return
		}
		actor := repository.ActorFromContext(r.Context())
		dir, file := splitRawCoords(assetPath)
		ab, err := rt.Content.PutAsset(r.Context(), repo, repository.PutAssetRequest{
			Path:        assetPath,
			Kind:        "raw",
			ContentType: r.Header.Get("Content-Type"),
			Body:        repository.NewLimitedUploadReader(r.Body, repository.DefaultMaxArtifactBytes),
			Component: &repository.ComponentCoord{
				Namespace: dir,
				Name:      file,
				Kind:      "raw",
			},
			CreatedBy:   actor.Username,
			CreatedByIP: actor.ClientIP,
		})
		if err != nil {
			repository.WriteDomainHTTPError(w, err)
			return
		}
		w.Header().Set("ETag", fmt.Sprintf(`"%s"`, ab.Blob.Checksums.SHA256))
		w.WriteHeader(http.StatusCreated)

	case http.MethodDelete:
		if repo.Type != repository.TypeHosted {
			http.Error(w, "DELETE не поддерживается для proxy-репозитория", http.StatusMethodNotAllowed)
			return
		}
		if assetPath == "" {
			http.Error(w, "не указан путь файла", http.StatusBadRequest)
			return
		}
		if err := rt.Content.DeleteAsset(r.Context(), repo, assetPath); err != nil {
			repository.WriteDomainHTTPError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)

	default:
		w.Header().Set("Allow", "GET, HEAD, PUT, DELETE")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (p *Plugin) HandleUpload(ctx context.Context, repo *repository.Repository, in repository.UploadInput, rt *repository.PluginRuntime) (*repository.Asset, error) {
	if repo.Type != repository.TypeHosted {
		return nil, repository.ErrWriteDenied
	}
	target := strings.TrimSpace(in.Path)
	if target == "" {
		dir := strings.Trim(strings.TrimSpace(in.Directory), "/")
		fname := strings.TrimSpace(in.Filename)
		if fname == "" {
			return nil, fmt.Errorf("%w: имя файла обязательно", repository.ErrInvalidPath)
		}
		if dir != "" {
			target = dir + "/" + fname
		} else {
			target = fname
		}
	}
	clean, err := repository.NormalizeAssetPath(target)
	if err != nil || clean == "" {
		return nil, repository.ErrInvalidPath
	}
	dir, file := splitRawCoords(clean)
	ab, err := rt.Content.PutAsset(ctx, repo, repository.PutAssetRequest{
		Path: clean,
		Kind: "raw",
		Body: repository.NewLimitedUploadReader(in.Body, repository.DefaultMaxArtifactBytes),
		Component: &repository.ComponentCoord{
			Namespace: dir,
			Name:      file,
			Kind:      "raw",
		},
		CreatedBy:   in.UploadedBy,
		CreatedByIP: in.ClientIP,
	})
	if err != nil {
		return nil, err
	}
	return &ab.Asset, nil
}

func (p *Plugin) RebuildIndex(_ context.Context, _ *repository.Repository, _ *repository.PluginRuntime) error {
	return nil
}

func (p *Plugin) OnAssetDeleted(_ context.Context, _ *repository.Repository, _ string, _ *repository.PluginRuntime) {
}

func (p *Plugin) BuildSnippets(baseURL string, repo *repository.Repository, asset *repository.Asset) []repository.Snippet {
	base := strings.TrimRight(baseURL, "/")
	repoURL := fmt.Sprintf("%s/repository/%s", base, repo.Name)
	var out []repository.Snippet
	if asset != nil {
		out = append(out, repository.Snippet{
			Title:    "Скачать файл (curl)",
			Language: "bash",
			Command:  fmt.Sprintf("curl -fLO %s/%s", repoURL, asset.Path),
		})
	} else {
		out = append(out, repository.Snippet{
			Title:    "Скачать артефакт из Raw-репозитория (curl)",
			Language: "bash",
			Command:  fmt.Sprintf("curl -fLO %s/<path/to/file>", repoURL),
		})
	}
	if repo.Type == repository.TypeHosted {
		examplePath := "releases/app-1.0.0.tar.gz"
		if asset != nil {
			examplePath = asset.Path
		}
		out = append(out, repository.Snippet{
			Title:    "Загрузить файл (curl PUT)",
			Language: "bash",
			Command:  fmt.Sprintf("curl -u <user>:<token> --upload-file ./file.bin %s/%s", repoURL, examplePath),
		})
	}
	return out
}

func splitRawCoords(cleanPath string) (dir, file string) {
	d := path.Dir(cleanPath)
	if d == "." || d == "/" {
		d = "/"
	} else {
		d = "/" + strings.TrimPrefix(d, "/")
	}
	return d, path.Base(cleanPath)
}
