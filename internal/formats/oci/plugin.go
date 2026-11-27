package oci

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"artifact-registry/internal/repository"
)

const FormatName = "oci"

// Plugin реализует метаданные и валидацию единого формата Docker / OCI (OCI Distribution v1.1 + Docker Registry v2).
type Plugin struct{}

func New() *Plugin { return &Plugin{} }

func (p *Plugin) Name() string { return FormatName }

func (p *Plugin) Info() repository.FormatInfo {
	return repository.FormatInfo{
		Name:          FormatName,
		DisplayName:   "Docker / OCI (образы и Helm OCI)",
		SupportedType: []string{repository.TypeHosted, repository.TypeProxy},
		SupportsGPG:   false,
	}
}

func (p *Plugin) ValidateConfig(_ string, cfg *repository.RepositoryConfig) error {
	if cfg.OCI == nil {
		cfg.OCI = &repository.OCIConfig{}
	}
	if cfg.OCI.HTTPPort < 0 || cfg.OCI.HTTPPort > 65535 {
		return fmt.Errorf("%w: некорректный http_port %d", repository.ErrInvalidConfiguration, cfg.OCI.HTTPPort)
	}
	if cfg.OCI.HTTPSPort < 0 || cfg.OCI.HTTPSPort > 65535 {
		return fmt.Errorf("%w: некорректный https_port %d", repository.ErrInvalidConfiguration, cfg.OCI.HTTPSPort)
	}
	if cfg.OCI.HTTPPort > 0 && cfg.OCI.HTTPPort == cfg.OCI.HTTPSPort {
		return fmt.Errorf("%w: http_port и https_port не могут совпадать", repository.ErrInvalidConfiguration)
	}
	return nil
}

func (p *Plugin) HandleHTTP(w http.ResponseWriter, r *http.Request, repo *repository.Repository, assetPath string, rt *repository.PluginRuntime) {
	// При прямом запросе через /repository/{repo}/... отдаём уже сохранённые ассеты (например, скачивание из Browse UI)
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		if assetPath != "" {
			ab, err := rt.Content.GetAssetByPath(r.Context(), repo.ID, assetPath)
			if err == nil {
				repository.ServeAsset(w, r, rt, ab, repository.ServeOptions{})
				return
			}
		}
	}
	http.Error(w, "используйте Docker / OCI Registry v2 API по адресу /v2/", http.StatusBadRequest)
}

func (p *Plugin) HandleUpload(_ context.Context, _ *repository.Repository, _ repository.UploadInput, _ *repository.PluginRuntime) (*repository.Asset, error) {
	return nil, fmt.Errorf("загрузка OCI-образов выполняется через docker/podman push или helm push oci://")
}

func (p *Plugin) RebuildIndex(_ context.Context, _ *repository.Repository, _ *repository.PluginRuntime) error {
	return nil
}

func (p *Plugin) OnAssetDeleted(_ context.Context, _ *repository.Repository, _ string, _ *repository.PluginRuntime) {
}

func (p *Plugin) BuildSnippets(baseURL string, repo *repository.Repository, asset *repository.Asset) []repository.Snippet {
	host := "localhost:8081"
	if u, err := url.Parse(baseURL); err == nil && u.Host != "" {
		host = u.Host
	}
	hostOnly := host
	if h, _, ok := strings.Cut(host, ":"); ok {
		hostOnly = h
	}

	imageRef := fmt.Sprintf("%s/%s/my-app:1.0.0", host, repo.Name)
	loginHost := host
	if repo.Config.OCI != nil && repo.Config.OCI.HTTPPort > 0 {
		loginHost = fmt.Sprintf("%s:%d", hostOnly, repo.Config.OCI.HTTPPort)
		imageRef = fmt.Sprintf("%s/my-app:1.0.0", loginHost)
	} else if asset != nil {
		if img, _ := asset.Attributes["oci.image"].(string); img != "" {
			tag, _ := asset.Attributes["oci.tag"].(string)
			if tag == "" {
				tag = "latest"
			}
			imageRef = fmt.Sprintf("%s/%s/%s:%s", host, repo.Name, img, tag)
		}
	}

	out := []repository.Snippet{
		{
			Title:    "Вход в Docker / Podman / Helm OCI",
			Language: "bash",
			Command:  fmt.Sprintf("docker login %s -u <user> -p <token>", loginHost),
		},
		{
			Title:    "Скачать образ (docker pull)",
			Language: "bash",
			Command:  fmt.Sprintf("docker pull %s", imageRef),
		},
	}
	if repo.Type == repository.TypeHosted {
		out = append(out,
			repository.Snippet{
				Title:    "Отправить образ (docker tag & push)",
				Language: "bash",
				Command:  fmt.Sprintf("docker tag my-app:1.0.0 %s\ndocker push %s", imageRef, imageRef),
			},
			repository.Snippet{
				Title:    "Отправить Helm OCI чарт",
				Language: "bash",
				Command:  fmt.Sprintf("helm registry login %s -u <user> -p <token>\nhelm push mychart-1.0.0.tgz oci://%s/%s/charts", loginHost, host, repo.Name),
			},
		)
	}
	return out
}
