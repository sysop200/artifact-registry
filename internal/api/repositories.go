package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"artifact-registry/internal/formats/oci"
	"artifact-registry/internal/mirror"
	"artifact-registry/internal/repository"
	"artifact-registry/internal/search"
	"artifact-registry/internal/security"

	"github.com/danielgtaylor/huma/v2"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

type repoDetailResponse struct {
	Repository *repository.Repository `json:"repository"`
	Snippets   []repository.Snippet   `json:"snippets"`
}

type assetDetailResponse struct {
	Asset    repository.Asset     `json:"asset"`
	Snippets []repository.Snippet `json:"snippets"`
}

type componentDetailResponse struct {
	Component *repository.Component `json:"component"`
	Snippets  []repository.Snippet  `json:"snippets"`
}

func (s *Server) registerRepositoryRoutes(api huma.API, r chi.Router) {
	if s.repoRT == nil {
		return
	}

	// Протокольный HTTP Bridge: /repository/{repoName} и /repository/{repoName}/{path...}
	var routingChecker repository.RoutingChecker
	if s.ops != nil && s.ops.Routing != nil {
		routingChecker = s.ops.Routing
	}
	bridge := repository.NewHTTPBridge(s.repoRT, s.db, func(req *http.Request) *security.Principal {
		return PrincipalFromContext(req.Context())
	}, routingChecker)
	r.Handle("/repository/{repoName}", bridge)
	r.Handle("/repository/{repoName}/*", bridge)

	// Единый Docker / OCI Registry v2 (Path-routing на основном порту + /v2/token)
	ociHandler := oci.NewHandler(s.repoRT, s.db, "")
	r.Handle("/v2", ociHandler)
	r.Handle("/v2/*", ociHandler)

	// Публичный экспорт GPG-ключа репозитория (plain text ASCII-armored)
	r.Get("/api/v1/repositories/{name}/gpg-key", s.handleGetGPGKey)

	// Загрузка артефактов через multipart/form-data (Web UI / REST API)
	r.Post("/api/v1/components", s.handleComponentUpload)

	// Редирект на скачивание найденного ассета
	r.Get("/api/v1/search/assets/download", s.handleSearchAssetsDownload)

	// Список поддерживаемых форматов
	huma.Register(api, huma.Operation{
		OperationID: "formats-list",
		Method:      http.MethodGet,
		Path:        "/api/v1/formats",
		Summary:     "Список доступных плагинов форматов пакетов",
		Tags:        []string{"Repositories"},
	}, func(ctx context.Context, _ *struct{}) (*struct{ Body []repository.FormatInfo }, error) {
		if PrincipalFromContext(ctx) == nil {
			return nil, huma.Error401Unauthorized("требуется аутентификация")
		}
		return &struct{ Body []repository.FormatInfo }{Body: s.repoRT.Manager.Registry().List()}, nil
	})

	// Список репозиториев (с фильтрацией по RBAC)
	huma.Register(api, huma.Operation{
		OperationID: "repositories-list",
		Method:      http.MethodGet,
		Path:        "/api/v1/repositories",
		Summary:     "Список репозиториев (hosted / proxy), доступных текущему пользователю",
		Tags:        []string{"Repositories"},
	}, func(ctx context.Context, _ *struct{}) (*struct{ Body []repository.Repository }, error) {
		p := PrincipalFromContext(ctx)
		if p == nil {
			return nil, huma.Error401Unauthorized("требуется аутентификация")
		}
		all := s.repoRT.Manager.List()
		visible := make([]repository.Repository, 0, len(all))
		for i := range all {
			repo := all[i]
			isAdmin := p.HasPermission(fmt.Sprintf("ar:repository-admin:%s:%s:read", repo.Format, repo.Name))
			if isAdmin ||
				p.HasPermission(fmt.Sprintf("ar:repository-view:%s:%s:browse", repo.Format, repo.Name)) ||
				p.HasPermission(fmt.Sprintf("ar:repository-view:%s:%s:read", repo.Format, repo.Name)) {
				visible = append(visible, sanitizeRepository(&repo, isAdmin))
			}
		}
		return &struct{ Body []repository.Repository }{Body: visible}, nil
	})

	// Детали одного репозитория + сниппеты подключения
	huma.Register(api, huma.Operation{
		OperationID: "repositories-get",
		Method:      http.MethodGet,
		Path:        "/api/v1/repositories/{name}",
		Summary:     "Получить конфигурацию репозитория и сниппеты подключения",
		Tags:        []string{"Repositories"},
	}, func(ctx context.Context, in *struct {
		Name string `path:"name"`
	}) (*struct{ Body repoDetailResponse }, error) {
		repo, err := s.repoRT.Manager.Get(in.Name)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		p := PrincipalFromContext(ctx)
		if p == nil {
			return nil, huma.Error401Unauthorized("требуется аутентификация")
		}
		isAdmin := p.HasPermission(fmt.Sprintf("ar:repository-admin:%s:%s:read", repo.Format, repo.Name))
		canView := isAdmin ||
			p.HasPermission(fmt.Sprintf("ar:repository-view:%s:%s:read", repo.Format, repo.Name)) ||
			p.HasPermission(fmt.Sprintf("ar:repository-view:%s:%s:browse", repo.Format, repo.Name))
		if !canView {
			if p.Anonymous {
				return nil, huma.Error401Unauthorized("требуется аутентификация")
			}
			return nil, huma.Error403Forbidden("недостаточно прав для просмотра репозитория")
		}
		var snippets []repository.Snippet
		if plug, ok := s.repoRT.Manager.Registry().Get(repo.Format); ok {
			snippets = repository.BuildSnippetsForRepo(ctx, plug, s.cfg.Server.BaseURL, repo, nil, s.repoRT)
		}
		repoCopy := sanitizeRepository(repo, isAdmin)
		return &struct{ Body repoDetailResponse }{
			Body: repoDetailResponse{Repository: &repoCopy, Snippets: snippets},
		}, nil
	})

	// Создание репозитория (hosted / proxy)
	huma.Register(api, huma.Operation{
		OperationID: "repositories-create",
		Method:      http.MethodPost,
		Path:        "/api/v1/repositories",
		Summary:     "Создать репозиторий (hosted или proxy)",
		Tags:        []string{"Repositories"},
	}, func(ctx context.Context, in *struct {
		Body repository.CreateRepositoryRequest
	}) (*struct{ Body *repository.Repository }, error) {
		format := strings.ToLower(strings.TrimSpace(in.Body.Format))
		if format == "" {
			format = "*"
		}
		p, err := requirePerm(ctx, fmt.Sprintf("ar:repository-admin:%s:*:add", format))
		if err != nil {
			return nil, err
		}
		created, err := s.repoRT.Manager.Create(ctx, in.Body)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		// Для hosted APT/RPM сразу генерируем первичные метаданные/подписи
		if created.Type == repository.TypeHosted {
			if plug, ok := s.repoRT.Manager.Registry().Get(created.Format); ok {
				if rbErr := plug.RebuildIndex(ctx, created, s.repoRT); rbErr != nil {
					s.logger.Warn("initial metadata generation failed", "repo", created.Name, "error", rbErr)
				}
			}
		}
		s.sec.RecordAudit(ctx, p.Username, "", "repository", "create", created.Name, "success", map[string]any{
			"format": created.Format, "type": created.Type,
		})
		return &struct{ Body *repository.Repository }{Body: created}, nil
	})

	// Обновление репозитория
	huma.Register(api, huma.Operation{
		OperationID: "repositories-update",
		Method:      http.MethodPut,
		Path:        "/api/v1/repositories/{name}",
		Summary:     "Обновить настройки репозитория",
		Tags:        []string{"Repositories"},
	}, func(ctx context.Context, in *struct {
		Name string `path:"name"`
		Body repository.UpdateRepositoryRequest
	}) (*struct{ Body *repository.Repository }, error) {
		existing, err := s.repoRT.Manager.Get(in.Name)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		p, err := requirePerm(ctx, fmt.Sprintf("ar:repository-admin:%s:%s:edit", existing.Format, existing.Name))
		if err != nil {
			return nil, err
		}
		updated, err := s.repoRT.Manager.Update(ctx, in.Name, in.Body)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		s.sec.RecordAudit(ctx, p.Username, "", "repository", "update", updated.Name, "success", nil)
		return &struct{ Body *repository.Repository }{Body: updated}, nil
	})

	// Удаление репозитория
	huma.Register(api, huma.Operation{
		OperationID: "repositories-delete",
		Method:      http.MethodDelete,
		Path:        "/api/v1/repositories/{name}",
		Summary:     "Удалить репозиторий",
		Tags:        []string{"Repositories"},
	}, func(ctx context.Context, in *struct {
		Name string `path:"name"`
	}) (*struct{}, error) {
		existing, err := s.repoRT.Manager.Get(in.Name)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		p, err := requirePerm(ctx, fmt.Sprintf("ar:repository-admin:%s:%s:delete", existing.Format, existing.Name))
		if err != nil {
			return nil, err
		}
		if err := s.repoRT.Manager.Delete(ctx, in.Name); err != nil {
			return nil, mapDomainErr(err)
		}
		s.sec.RecordAudit(ctx, p.Username, "", "repository", "delete", in.Name, "success", nil)
		return &struct{}{}, nil
	})

	// Инвалидация кэша proxy-репозитория
	huma.Register(api, huma.Operation{
		OperationID: "repositories-invalidate-cache",
		Method:      http.MethodPost,
		Path:        "/api/v1/repositories/{name}/invalidate-cache",
		Summary:     "Сбросить кэш proxy-репозитория (cache_token, Negative Cache, Auto-Block)",
		Tags:        []string{"Repositories"},
	}, func(ctx context.Context, in *struct {
		Name string `path:"name"`
	}) (*struct{ Body *repository.Repository }, error) {
		existing, err := s.repoRT.Manager.Get(in.Name)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		p, err := requirePerm(ctx, fmt.Sprintf("ar:repository-admin:%s:%s:edit", existing.Format, existing.Name))
		if err != nil {
			return nil, err
		}
		updated, err := s.repoRT.Manager.InvalidateCache(ctx, in.Name)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		s.sec.RecordAudit(ctx, p.Username, "", "repository", "invalidate-cache", in.Name, "success", nil)
		return &struct{ Body *repository.Repository }{Body: updated}, nil
	})

	// Реальная проверка доступности контента upstream (proxy / mirroring)
	huma.Register(api, huma.Operation{
		OperationID: "repositories-check-upstream",
		Method:      http.MethodPost,
		Path:        "/api/v1/repositories/{name}/check-upstream",
		Summary:     "Проверить доступность upstream-репозитория реальным получением контента (proxy / mirroring)",
		Tags:        []string{"Repositories"},
	}, func(ctx context.Context, in *struct {
		Name string `path:"name"`
	}) (*struct{ Body *repository.UpstreamCheckResult }, error) {
		repo, err := s.repoRT.Manager.Get(in.Name)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		p, err := requirePerm(ctx, fmt.Sprintf("ar:repository-admin:%s:%s:read", repo.Format, repo.Name))
		if err != nil {
			return nil, err
		}
		res, err := repository.CheckUpstream(ctx, s.repoRT, repo)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		status := "success"
		if !res.OK {
			status = "failure"
		}
		s.sec.RecordAudit(ctx, p.Username, "", "repository", "check-upstream", repo.Name, status, map[string]any{
			"ok": res.OK, "steps": len(res.Steps), "duration_ms": res.DurationMs,
		})
		return &struct{ Body *repository.UpstreamCheckResult }{Body: res}, nil
	})

	// Пересборка индексов (метаданные формата + BrowseNode + SearchIndex)
	huma.Register(api, huma.Operation{
		OperationID: "repositories-rebuild-index",
		Method:      http.MethodPost,
		Path:        "/api/v1/repositories/{name}/rebuild-index",
		Summary:     "Пересобрать индексы формата (APT/RPM), дерево BrowseNode и Search Index",
		Tags:        []string{"Repositories"},
	}, func(ctx context.Context, in *struct {
		Name string `path:"name"`
	}) (*struct {
		Body struct {
			OK bool `json:"ok"`
		}
	}, error) {
		repo, err := s.repoRT.Manager.Get(in.Name)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		p, err := requirePerm(ctx, fmt.Sprintf("ar:repository-admin:%s:%s:edit", repo.Format, repo.Name))
		if err != nil {
			return nil, err
		}
		if plug, ok := s.repoRT.Manager.Registry().Get(repo.Format); ok {
			if err := plug.RebuildIndex(ctx, repo, s.repoRT); err != nil {
				return nil, mapDomainErr(err)
			}
		}
		if err := s.repoRT.Browse.RebuildRepository(ctx, repo.ID); err != nil {
			return nil, mapDomainErr(err)
		}
		if s.searchSvc != nil {
			if err := s.searchSvc.RebuildRepository(ctx, repo.ID); err != nil {
				return nil, mapDomainErr(err)
			}
		}
		s.sec.RecordAudit(ctx, p.Username, "", "repository", "rebuild-index", repo.Name, "success", nil)
		out := &struct {
			Body struct {
				OK bool `json:"ok"`
			}
		}{}
		out.Body.OK = true
		return out, nil
	})

	// Mirroring API: Dry-Run оценка объёма, запуск синхронизации, остановка и история запусков
	if s.ops != nil && s.ops.Mirror != nil {
		huma.Register(api, huma.Operation{
			OperationID: "repositories-mirror-dry-run",
			Method:      http.MethodPost,
			Path:        "/api/v1/repositories/{name}/mirror/dry-run",
			Summary:     "Оценить объём синхронизации mirroring-репозитория (Dry-Run без скачивания пакетов)",
			Tags:        []string{"Repositories"},
		}, func(ctx context.Context, in *struct {
			Name string `path:"name"`
		}) (*struct{ Body *mirror.DryRunResult }, error) {
			repo, err := s.repoRT.Manager.Get(in.Name)
			if err != nil {
				return nil, mapDomainErr(err)
			}
			p, err := requirePerm(ctx, fmt.Sprintf("ar:repository-admin:%s:%s:edit", repo.Format, repo.Name))
			if err != nil {
				return nil, err
			}
			res, err := s.ops.Mirror.DryRun(ctx, repo.Name, p.Username)
			if err != nil {
				return nil, mapOpsErr(err)
			}
			s.sec.RecordAudit(ctx, p.Username, "", "repository", "mirror-dry-run", repo.Name, "success", map[string]any{
				"to_download": res.ToDownloadCount, "bytes": res.ToDownloadBytes, "enough_space": res.EnoughSpace,
			})
			return &struct{ Body *mirror.DryRunResult }{Body: res}, nil
		})

		huma.Register(api, huma.Operation{
			OperationID:   "repositories-mirror-sync",
			Method:        http.MethodPost,
			Path:          "/api/v1/repositories/{name}/mirror/sync",
			Summary:       "Запустить полную/инкрементальную синхронизацию mirroring-репозитория",
			DefaultStatus: http.StatusAccepted,
			Tags:          []string{"Repositories"},
		}, func(ctx context.Context, in *struct {
			Name string `path:"name"`
		}) (*struct{ Body *mirror.SyncRun }, error) {
			repo, err := s.repoRT.Manager.Get(in.Name)
			if err != nil {
				return nil, mapDomainErr(err)
			}
			p, err := requirePerm(ctx, fmt.Sprintf("ar:repository-admin:%s:%s:edit", repo.Format, repo.Name))
			if err != nil {
				return nil, err
			}
			if err := s.sec.CheckActionRateLimit("mirror-sync", p.Username+"|"+security.ClientIPFromContext(ctx), 6, time.Minute); err != nil {
				return nil, huma.Error429TooManyRequests(err.Error())
			}
			run, err := s.ops.Mirror.StartSync(ctx, repo.Name, "manual", p.Username)
			if err != nil {
				return nil, mapOpsErr(err)
			}
			s.sec.RecordAudit(ctx, p.Username, "", "repository", "mirror-sync", repo.Name, "success", map[string]any{
				"run_id": run.ID.String(),
			})
			return &struct{ Body *mirror.SyncRun }{Body: run}, nil
		})

		huma.Register(api, huma.Operation{
			OperationID: "repositories-mirror-stop",
			Method:      http.MethodPost,
			Path:        "/api/v1/repositories/{name}/mirror/stop",
			Summary:     "Остановить выполняющуюся синхронизацию mirroring-репозитория",
			Tags:        []string{"Repositories"},
		}, func(ctx context.Context, in *struct {
			Name string `path:"name"`
		}) (*struct {
			Body struct {
				Stopped bool `json:"stopped"`
			}
		}, error) {
			repo, err := s.repoRT.Manager.Get(in.Name)
			if err != nil {
				return nil, mapDomainErr(err)
			}
			p, err := requirePerm(ctx, fmt.Sprintf("ar:repository-admin:%s:%s:edit", repo.Format, repo.Name))
			if err != nil {
				return nil, err
			}
			if err := s.ops.Mirror.StopSync(repo.Name); err != nil {
				return nil, mapOpsErr(err)
			}
			s.sec.RecordAudit(ctx, p.Username, "", "repository", "mirror-stop", repo.Name, "success", nil)
			out := &struct {
				Body struct {
					Stopped bool `json:"stopped"`
				}
			}{}
			out.Body.Stopped = true
			return out, nil
		})

		huma.Register(api, huma.Operation{
			OperationID: "repositories-mirror-runs",
			Method:      http.MethodGet,
			Path:        "/api/v1/repositories/{name}/mirror/runs",
			Summary:     "История и текущий прогресс синхронизаций mirroring-репозитория",
			Tags:        []string{"Repositories"},
		}, func(ctx context.Context, in *struct {
			Name  string `path:"name"`
			Limit int    `query:"limit"`
		}) (*struct{ Body []mirror.SyncRun }, error) {
			repo, err := s.repoRT.Manager.Get(in.Name)
			if err != nil {
				return nil, mapDomainErr(err)
			}
			if _, err := requirePerm(ctx, fmt.Sprintf("ar:repository-admin:%s:%s:read", repo.Format, repo.Name)); err != nil {
				return nil, err
			}
			runs, err := s.ops.Mirror.ListRuns(ctx, repo.Name, in.Limit)
			if err != nil {
				return nil, huma.Error500InternalServerError(err.Error())
			}
			return &struct{ Body []mirror.SyncRun }{Body: runs}, nil
		})
	}

	// Дерево обзора BrowseNode
	huma.Register(api, huma.Operation{
		OperationID: "repositories-browse",
		Method:      http.MethodGet,
		Path:        "/api/v1/repositories/{name}/browse",
		Summary:     "Получить узлы дерева BrowseNode для репозитория",
		Tags:        []string{"Repositories"},
	}, func(ctx context.Context, in *struct {
		Name string `path:"name"`
		Path string `query:"path"`
	}) (*struct{ Body []repository.BrowseNode }, error) {
		repo, err := s.repoRT.Manager.Get(in.Name)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		if _, err := requirePerm(ctx, fmt.Sprintf("ar:repository-view:%s:%s:browse", repo.Format, repo.Name)); err != nil {
			return nil, err
		}
		nodes, err := s.repoRT.Browse.ListNodes(ctx, repo.ID, in.Path)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		return &struct{ Body []repository.BrowseNode }{Body: nodes}, nil
	})

	// Components CRUD (GET list, GET detail, DELETE)
	huma.Register(api, huma.Operation{
		OperationID: "components-list",
		Method:      http.MethodGet,
		Path:        "/api/v1/components",
		Summary:     "Список компонентов в репозитории",
		Tags:        []string{"Components"},
	}, func(ctx context.Context, in *struct {
		Repository string `query:"repository" required:"true"`
		Limit      int    `query:"limit"`
		Offset     int    `query:"offset"`
	}) (*struct{ Body []repository.Component }, error) {
		repo, err := s.repoRT.Manager.Get(in.Repository)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		if _, err := requirePerm(ctx, fmt.Sprintf("ar:repository-view:%s:%s:browse", repo.Format, repo.Name)); err != nil {
			return nil, err
		}
		list, err := s.repoRT.Content.ListComponents(ctx, repo.ID, in.Limit, in.Offset)
		if err != nil {
			return nil, huma.Error500InternalServerError(err.Error())
		}
		return &struct{ Body []repository.Component }{Body: list}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "components-get",
		Method:      http.MethodGet,
		Path:        "/api/v1/components/{id}",
		Summary:     "Детали компонента и его ассетов",
		Tags:        []string{"Components"},
	}, func(ctx context.Context, in *struct {
		ID string `path:"id"`
	}) (*struct{ Body componentDetailResponse }, error) {
		cid, err := uuid.Parse(in.ID)
		if err != nil {
			return nil, huma.Error400BadRequest("некорректный UUID компонента")
		}
		comp, err := s.repoRT.Content.GetComponent(ctx, cid)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		if _, err := requirePerm(ctx, fmt.Sprintf("ar:repository-view:%s:%s:read", comp.Format, comp.RepositoryName)); err != nil {
			return nil, err
		}
		var snippets []repository.Snippet
		if repo, err := s.repoRT.Manager.GetByID(comp.RepositoryID); err == nil {
			if plug, ok := s.repoRT.Manager.Registry().Get(repo.Format); ok {
				var firstAsset *repository.Asset
				if len(comp.Assets) > 0 {
					firstAsset = &comp.Assets[0]
				}
				snippets = repository.BuildSnippetsForRepo(ctx, plug, s.cfg.Server.BaseURL, repo, firstAsset, s.repoRT)
			}
		}
		return &struct{ Body componentDetailResponse }{
			Body: componentDetailResponse{Component: comp, Snippets: snippets},
		}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "components-delete",
		Method:      http.MethodDelete,
		Path:        "/api/v1/components/{id}",
		Summary:     "Удалить компонент и все его ассеты",
		Tags:        []string{"Components"},
	}, func(ctx context.Context, in *struct {
		ID string `path:"id"`
	}) (*struct{}, error) {
		cid, err := uuid.Parse(in.ID)
		if err != nil {
			return nil, huma.Error400BadRequest("некорректный UUID компонента")
		}
		comp, err := s.repoRT.Content.GetComponent(ctx, cid)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		p, err := requirePerm(ctx, fmt.Sprintf("ar:repository-view:%s:%s:delete", comp.Format, comp.RepositoryName))
		if err != nil {
			return nil, err
		}
		deleted, err := s.repoRT.Content.DeleteComponent(ctx, cid)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		if repo, err := s.repoRT.Manager.GetByID(deleted.RepositoryID); err == nil {
			if plug, ok := s.repoRT.Manager.Registry().Get(repo.Format); ok {
				for _, a := range deleted.Assets {
					plug.OnAssetDeleted(ctx, repo, a.Path, s.repoRT)
				}
			}
		}
		s.sec.RecordAudit(ctx, p.Username, "", "component", "delete", deleted.Name+"@"+deleted.Version, "success", map[string]any{"repository": deleted.RepositoryName})
		return &struct{}{}, nil
	})

	// Assets GET / DELETE
	huma.Register(api, huma.Operation{
		OperationID: "assets-get",
		Method:      http.MethodGet,
		Path:        "/api/v1/assets/{id}",
		Summary:     "Детали ассета, контрольные суммы и сниппеты",
		Tags:        []string{"Assets"},
	}, func(ctx context.Context, in *struct {
		ID string `path:"id"`
	}) (*struct{ Body assetDetailResponse }, error) {
		aid, err := uuid.Parse(in.ID)
		if err != nil {
			return nil, huma.Error400BadRequest("некорректный UUID ассета")
		}
		ab, err := s.repoRT.Content.GetAssetByID(ctx, aid)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		if _, err := requirePerm(ctx, fmt.Sprintf("ar:repository-view:%s:%s:read", ab.Asset.Format, ab.Asset.RepositoryName)); err != nil {
			return nil, err
		}
		var snippets []repository.Snippet
		if repo, err := s.repoRT.Manager.GetByID(ab.Asset.RepositoryID); err == nil {
			if plug, ok := s.repoRT.Manager.Registry().Get(repo.Format); ok {
				snippets = repository.BuildSnippetsForRepo(ctx, plug, s.cfg.Server.BaseURL, repo, &ab.Asset, s.repoRT)
			}
		}
		return &struct{ Body assetDetailResponse }{
			Body: assetDetailResponse{Asset: ab.Asset, Snippets: snippets},
		}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "assets-delete",
		Method:      http.MethodDelete,
		Path:        "/api/v1/assets/{id}",
		Summary:     "Удалить ассет и пересобрать метаданные репозитория",
		Tags:        []string{"Assets"},
	}, func(ctx context.Context, in *struct {
		ID string `path:"id"`
	}) (*struct{}, error) {
		aid, err := uuid.Parse(in.ID)
		if err != nil {
			return nil, huma.Error400BadRequest("некорректный UUID ассета")
		}
		existing, err := s.repoRT.Content.GetAssetByID(ctx, aid)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		p, err := requirePerm(ctx, fmt.Sprintf("ar:repository-view:%s:%s:delete", existing.Asset.Format, existing.Asset.RepositoryName))
		if err != nil {
			return nil, err
		}
		deleted, err := s.repoRT.Content.DeleteAssetByID(ctx, aid)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		if repo, err := s.repoRT.Manager.GetByID(deleted.Asset.RepositoryID); err == nil {
			if plug, ok := s.repoRT.Manager.Registry().Get(repo.Format); ok {
				plug.OnAssetDeleted(ctx, repo, deleted.Asset.Path, s.repoRT)
			}
		}
		s.sec.RecordAudit(ctx, p.Username, "", "asset", "delete", deleted.Asset.Path, "success", map[string]any{"repository": deleted.Asset.RepositoryName})
		return &struct{}{}, nil
	})

	// Search API
	if s.searchSvc != nil {
		huma.Register(api, huma.Operation{
			OperationID: "search-components",
			Method:      http.MethodGet,
			Path:        "/api/v1/search",
			Summary:     "Полнотекстовый поиск компонентов (PostgreSQL TSVECTOR + pg_trgm)",
			Tags:        []string{"Search"},
		}, func(ctx context.Context, in *struct {
			Q                 string `query:"q"`
			Repository        string `query:"repository"`
			Format            string `query:"format"`
			Namespace         string `query:"namespace"`
			Name              string `query:"name"`
			Version           string `query:"version"`
			MD5               string `query:"md5"`
			SHA1              string `query:"sha1"`
			SHA256            string `query:"sha256"`
			SHA512            string `query:"sha512"`
			Limit             int    `query:"limit"`
			ContinuationToken string `query:"continuationToken"`
		}) (*struct{ Body *search.ComponentSearchResult }, error) {
			p, err := requirePerm(ctx, "ar:search:read")
			if err != nil {
				return nil, err
			}
			if err := s.sec.CheckActionRateLimit("search", p.Username+"|"+security.ClientIPFromContext(ctx), 60, time.Minute); err != nil {
				return nil, huma.Error429TooManyRequests(err.Error())
			}
			res, err := s.searchSvc.SearchComponents(ctx, p, search.Query{
				Q:                 in.Q,
				Repository:        in.Repository,
				Format:            in.Format,
				Namespace:         in.Namespace,
				Name:              in.Name,
				Version:           in.Version,
				MD5:               in.MD5,
				SHA1:              in.SHA1,
				SHA256:            in.SHA256,
				SHA512:            in.SHA512,
				Limit:             in.Limit,
				ContinuationToken: in.ContinuationToken,
			})
			if err != nil {
				return nil, huma.Error500InternalServerError(err.Error())
			}
			return &struct{ Body *search.ComponentSearchResult }{Body: res}, nil
		})

		huma.Register(api, huma.Operation{
			OperationID: "search-assets",
			Method:      http.MethodGet,
			Path:        "/api/v1/search/assets",
			Summary:     "Поиск ассетов по координатам, пути и контрольным суммам",
			Tags:        []string{"Search"},
		}, func(ctx context.Context, in *struct {
			Q                 string `query:"q"`
			Repository        string `query:"repository"`
			Format            string `query:"format"`
			Namespace         string `query:"namespace"`
			Name              string `query:"name"`
			Version           string `query:"version"`
			MD5               string `query:"md5"`
			SHA1              string `query:"sha1"`
			SHA256            string `query:"sha256"`
			SHA512            string `query:"sha512"`
			Limit             int    `query:"limit"`
			ContinuationToken string `query:"continuationToken"`
		}) (*struct{ Body *search.AssetSearchResult }, error) {
			p, err := requirePerm(ctx, "ar:search:read")
			if err != nil {
				return nil, err
			}
			if err := s.sec.CheckActionRateLimit("search", p.Username+"|"+security.ClientIPFromContext(ctx), 60, time.Minute); err != nil {
				return nil, huma.Error429TooManyRequests(err.Error())
			}
			res, err := s.searchSvc.SearchAssets(ctx, p, search.Query{
				Q:                 in.Q,
				Repository:        in.Repository,
				Format:            in.Format,
				Namespace:         in.Namespace,
				Name:              in.Name,
				Version:           in.Version,
				MD5:               in.MD5,
				SHA1:              in.SHA1,
				SHA256:            in.SHA256,
				SHA512:            in.SHA512,
				Limit:             in.Limit,
				ContinuationToken: in.ContinuationToken,
			})
			if err != nil {
				return nil, huma.Error500InternalServerError(err.Error())
			}
			return &struct{ Body *search.AssetSearchResult }{Body: res}, nil
		})
	}
}

func (s *Server) handleGetGPGKey(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "name")
	repo, err := s.repoRT.Manager.Get(name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	p := PrincipalFromContext(r.Context())
	if p == nil || (!p.HasPermission(fmt.Sprintf("ar:repository-view:%s:%s:read", repo.Format, repo.Name)) &&
		!p.HasPermission(fmt.Sprintf("ar:repository-view:%s:%s:browse", repo.Format, repo.Name)) &&
		!p.HasPermission(fmt.Sprintf("ar:repository-admin:%s:%s:read", repo.Format, repo.Name))) {
		if p == nil || p.Anonymous {
			http.Error(w, "требуется аутентификация", http.StatusUnauthorized)
			return
		}
		http.Error(w, "недостаточно прав для просмотра репозитория", http.StatusForbidden)
		return
	}
	pub, err := s.repoRT.Manager.GetGPGPublicKey(repo)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "application/pgp-keys; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`inline; filename="%s-public.asc"`, repo.Name))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(pub))
}

func (s *Server) handleComponentUpload(w http.ResponseWriter, r *http.Request) {
	p := PrincipalFromContext(r.Context())
	if p == nil || p.Anonymous {
		http.Error(w, "требуется аутентификация", http.StatusUnauthorized)
		return
	}
	if s.db.Freeze.IsFrozen() {
		http.Error(w, "система находится в режиме обслуживания (запись временно заблокирована)", http.StatusServiceUnavailable)
		return
	}
	// Ограничиваем число одновременных загрузок через Web UI / REST API, чтобы не исчерпать RAM и диск.
	select {
	case s.uploadSem <- struct{}{}:
		defer func() { <-s.uploadSem }()
	default:
		w.Header().Set("Retry-After", "5")
		http.Error(w, "слишком много одновременных загрузок, повторите позже", http.StatusTooManyRequests)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 2<<30)
	if err := r.ParseMultipartForm(4 << 20); err != nil {
		http.Error(w, "некорректная multipart-форма: "+err.Error(), http.StatusBadRequest)
		return
	}
	defer func() {
		if r.MultipartForm != nil {
			_ = r.MultipartForm.RemoveAll()
		}
	}()
	repoName := strings.TrimSpace(r.URL.Query().Get("repository"))
	if repoName == "" {
		repoName = strings.TrimSpace(r.FormValue("repository"))
	}
	if repoName == "" {
		http.Error(w, "обязательный параметр repository не указан", http.StatusBadRequest)
		return
	}
	repo, err := s.repoRT.Manager.Get(repoName)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	reqPerm := fmt.Sprintf("ar:repository-view:%s:%s:add", repo.Format, repo.Name)
	if !p.HasPermission(reqPerm) {
		http.Error(w, "недостаточно прав: требуется "+reqPerm, http.StatusForbidden)
		return
	}
	if !repo.Online {
		http.Error(w, "репозиторий отключён (offline)", http.StatusServiceUnavailable)
		return
	}
	f, fh, err := r.FormFile("file")
	if err != nil {
		http.Error(w, "поле file обязательно", http.StatusBadRequest)
		return
	}
	defer func() { _ = f.Close() }()

	plug, ok := s.repoRT.Manager.Registry().Get(repo.Format)
	if !ok {
		http.Error(w, "неподдерживаемый формат", http.StatusBadRequest)
		return
	}

	fields := make(map[string]string)
	if r.MultipartForm != nil {
		for k, vals := range r.MultipartForm.Value {
			if len(vals) > 0 {
				fields[k] = vals[0]
			}
		}
	}

	asset, err := plug.HandleUpload(r.Context(), repo, repository.UploadInput{
		Filename:   fh.Filename,
		Directory:  r.FormValue("directory"),
		Path:       r.FormValue("path"),
		Fields:     fields,
		Body:       f,
		UploadedBy: p.Username,
		ClientIP:   clientIP(r),
	}, s.repoRT)
	if err != nil {
		repository.WriteDomainHTTPError(w, err)
		return
	}
	s.sec.RecordAudit(r.Context(), p.Username, clientIP(r), "component", "upload", repo.Name+"/"+asset.Path, "success", nil)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(asset)
}

func (s *Server) handleSearchAssetsDownload(w http.ResponseWriter, r *http.Request) {
	p := PrincipalFromContext(r.Context())
	if p == nil || !p.HasPermission("ar:search:read") {
		http.Error(w, "требуется аутентификация", http.StatusUnauthorized)
		return
	}
	q := r.URL.Query()
	res, err := s.searchSvc.SearchAssets(r.Context(), p, search.Query{
		Q:          q.Get("q"),
		Repository: q.Get("repository"),
		Format:     q.Get("format"),
		Namespace:  q.Get("namespace"),
		Name:       q.Get("name"),
		Version:    q.Get("version"),
		MD5:        q.Get("md5"),
		SHA1:       q.Get("sha1"),
		SHA256:     q.Get("sha256"),
		SHA512:     q.Get("sha512"),
		Limit:      2,
	})
	if err != nil {
		s.logger.Error("search assets download failed", "err", err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}
	if len(res.Items) == 0 {
		http.NotFound(w, r)
		return
	}
	target := repository.BuildDownloadURL("", res.Items[0].RepositoryName, res.Items[0].Path)
	http.Redirect(w, r, target, http.StatusFound)
}

func sanitizeRepository(repo *repository.Repository, isAdmin bool) repository.Repository {
	out := *repo
	if out.Config.Proxy != nil {
		proxyCopy := *out.Config.Proxy
		proxyCopy.RemoteURL = stripURLUserinfo(proxyCopy.RemoteURL)
		if !isAdmin {
			proxyCopy.AuthType = ""
			proxyCopy.Username = ""
			proxyCopy.PasswordSecretID = ""
			proxyCopy.HasPassword = false
		}
		out.Config.Proxy = &proxyCopy
	}
	if out.Config.Mirroring != nil {
		mirrorCopy := *out.Config.Mirroring
		mirrorCopy.RemoteURL = stripURLUserinfo(mirrorCopy.RemoteURL)
		if !isAdmin {
			mirrorCopy.AuthType = ""
			mirrorCopy.Username = ""
			mirrorCopy.PasswordSecretID = ""
			mirrorCopy.HasPassword = false
		}
		out.Config.Mirroring = &mirrorCopy
	}
	if !isAdmin && out.Config.APT != nil {
		aptCopy := *out.Config.APT
		aptCopy.GPGKeySecretID = ""
		out.Config.APT = &aptCopy
	}
	if !isAdmin && out.Config.RPM != nil {
		rpmCopy := *out.Config.RPM
		rpmCopy.GPGKeySecretID = ""
		out.Config.RPM = &rpmCopy
	}
	return out
}

func stripURLUserinfo(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.User == nil {
		return raw
	}
	u.User = nil
	return u.String()
}
