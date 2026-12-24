package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"artifact-registry/internal/cleanup"
	"artifact-registry/internal/email"
	"artifact-registry/internal/httpclient"
	"artifact-registry/internal/mirror"
	"artifact-registry/internal/repository/routing"
	"artifact-registry/internal/scheduler"
	"artifact-registry/internal/security"
	"artifact-registry/internal/selector"
	"artifact-registry/internal/ssl"
	"artifact-registry/internal/support"
	"artifact-registry/internal/webhook"

	"github.com/danielgtaylor/huma/v2"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

// OperationsServices объединяет операционные и политические сервисы Фазы 4 и 4.5 (v1.1).
type OperationsServices struct {
	Selector  *selector.Service
	Routing   *routing.Service
	Cleanup   *cleanup.Service
	Scheduler *scheduler.Scheduler
	Mirror    *mirror.Service
	SSL       *ssl.Service
	Email     *email.Service
	Webhook   *webhook.Service
	LogHub    *support.LogHub
}

func mapOpsErr(err error) error {
	switch {
	case errors.Is(err, selector.ErrSelectorNotFound),
		errors.Is(err, routing.ErrRuleNotFound),
		errors.Is(err, cleanup.ErrPolicyNotFound),
		errors.Is(err, scheduler.ErrTaskNotFound),
		errors.Is(err, mirror.ErrNotRunning),
		errors.Is(err, ssl.ErrCertNotFound),
		errors.Is(err, webhook.ErrWebhookNotFound):
		return huma.Error404NotFound(err.Error())
	case errors.Is(err, selector.ErrSelectorExists),
		errors.Is(err, routing.ErrRuleExists),
		errors.Is(err, cleanup.ErrPolicyExists),
		errors.Is(err, ssl.ErrCertExists),
		errors.Is(err, webhook.ErrWebhookExists),
		errors.Is(err, scheduler.ErrTaskAlreadyRuns),
		errors.Is(err, mirror.ErrAlreadyRunning):
		return huma.Error409Conflict(err.Error())
	case errors.Is(err, mirror.ErrTooManyConcurrentSyncs):
		return huma.NewError(http.StatusTooManyRequests, err.Error())
	case errors.Is(err, scheduler.ErrAdvisoryLockBusy):
		return huma.Error503ServiceUnavailable(err.Error())
	case errors.Is(err, mirror.ErrDiskQuotaExceeded):
		return huma.NewError(http.StatusInsufficientStorage, err.Error())
	case errors.Is(err, selector.ErrSyntax),
		errors.Is(err, selector.ErrUnknownField),
		errors.Is(err, routing.ErrInvalidRule),
		errors.Is(err, cleanup.ErrInvalidPolicy),
		errors.Is(err, scheduler.ErrUnknownTaskType),
		errors.Is(err, scheduler.ErrInvalidSchedule),
		errors.Is(err, scheduler.ErrTaskDisabled),
		errors.Is(err, ssl.ErrInvalidPEM),
		errors.Is(err, webhook.ErrInvalidWebhook),
		errors.Is(err, mirror.ErrNotMirroringRepo),
		errors.Is(err, mirror.ErrUnsupportedMirrorFormat),
		errors.Is(err, mirror.ErrChecksumMismatch),
		errors.Is(err, mirror.ErrUpstreamGPGVerifyFailed):
		return huma.Error400BadRequest(err.Error())
	default:
		return mapDomainErr(err)
	}
}

func (s *Server) registerOperationsRoutes(api huma.API, r chi.Router) {
	if s.ops == nil {
		return
	}

	// Потоковые эндпоинты (CSV Dry-Run и Support ZIP)
	if s.ops.Cleanup != nil {
		r.Post("/api/v1/cleanup-policies/dry-run", s.handleCleanupDryRunCSV)
	}
	r.Get("/api/v1/system/support-zip", s.handleSupportZIP)

	// --- Content Selectors (CSEL -> PG SQL) ---
	if s.ops.Selector != nil {
		huma.Register(api, huma.Operation{
			OperationID: "selectors-list",
			Method:      http.MethodGet,
			Path:        "/api/v1/content-selectors",
			Summary:     "Список Content Selectors (CSEL)",
			Tags:        []string{"Policies"},
		}, func(ctx context.Context, _ *struct{}) (*struct{ Body []selector.ContentSelector }, error) {
			if _, err := requirePerm(ctx, "ar:settings:read"); err != nil {
				return nil, err
			}
			list, err := s.ops.Selector.List(ctx)
			if err != nil {
				return nil, huma.Error500InternalServerError(err.Error())
			}
			return &struct{ Body []selector.ContentSelector }{Body: list}, nil
		})

		huma.Register(api, huma.Operation{
			OperationID: "selectors-create",
			Method:      http.MethodPost,
			Path:        "/api/v1/content-selectors",
			Summary:     "Создать Content Selector (CSEL)",
			Tags:        []string{"Policies"},
		}, func(ctx context.Context, in *struct {
			Body struct {
				Name        string `json:"name" required:"true"`
				Description string `json:"description,omitempty"`
				Expression  string `json:"expression" required:"true"`
			}
		}) (*struct{ Body *selector.ContentSelector }, error) {
			p, err := requirePerm(ctx, "ar:settings:update")
			if err != nil {
				return nil, err
			}
			cs, err := s.ops.Selector.Create(ctx, in.Body.Name, in.Body.Description, in.Body.Expression)
			if err != nil {
				return nil, mapOpsErr(err)
			}
			s.sec.RecordAudit(ctx, p.Username, "", "policy", "selector-create", cs.Name, "success", nil)
			return &struct{ Body *selector.ContentSelector }{Body: cs}, nil
		})

		huma.Register(api, huma.Operation{
			OperationID: "selectors-update",
			Method:      http.MethodPut,
			Path:        "/api/v1/content-selectors/{name}",
			Summary:     "Обновить Content Selector",
			Tags:        []string{"Policies"},
		}, func(ctx context.Context, in *struct {
			Name string `path:"name"`
			Body struct {
				Description string `json:"description,omitempty"`
				Expression  string `json:"expression" required:"true"`
			}
		}) (*struct{ Body *selector.ContentSelector }, error) {
			p, err := requirePerm(ctx, "ar:settings:update")
			if err != nil {
				return nil, err
			}
			cs, err := s.ops.Selector.Update(ctx, in.Name, in.Body.Description, in.Body.Expression)
			if err != nil {
				return nil, mapOpsErr(err)
			}
			s.sec.RecordAudit(ctx, p.Username, "", "policy", "selector-update", cs.Name, "success", nil)
			return &struct{ Body *selector.ContentSelector }{Body: cs}, nil
		})

		huma.Register(api, huma.Operation{
			OperationID: "selectors-delete",
			Method:      http.MethodDelete,
			Path:        "/api/v1/content-selectors/{name}",
			Summary:     "Удалить Content Selector",
			Tags:        []string{"Policies"},
		}, func(ctx context.Context, in *struct {
			Name string `path:"name"`
		}) (*struct{}, error) {
			p, err := requirePerm(ctx, "ar:settings:update")
			if err != nil {
				return nil, err
			}
			if err := s.ops.Selector.Delete(ctx, in.Name); err != nil {
				return nil, mapOpsErr(err)
			}
			s.sec.RecordAudit(ctx, p.Username, "", "policy", "selector-delete", in.Name, "success", nil)
			return &struct{}{}, nil
		})

		huma.Register(api, huma.Operation{
			OperationID: "selectors-preview",
			Method:      http.MethodPost,
			Path:        "/api/v1/content-selectors/preview",
			Summary:     "Предпросмотр CSEL-выражения по PostgreSQL",
			Tags:        []string{"Policies"},
		}, func(ctx context.Context, in *struct {
			Body struct {
				Expression string `json:"expression" required:"true"`
				Repository string `json:"repository,omitempty"`
				Limit      int    `json:"limit,omitempty"`
			}
		}) (*struct{ Body *selector.SelectorPreviewResult }, error) {
			if _, err := requirePerm(ctx, "ar:settings:read"); err != nil {
				return nil, err
			}
			res, err := s.ops.Selector.Preview(ctx, in.Body.Expression, in.Body.Repository, in.Body.Limit)
			if err != nil {
				return nil, mapOpsErr(err)
			}
			return &struct{ Body *selector.SelectorPreviewResult }{Body: res}, nil
		})
	}

	// --- Routing Rules ---
	if s.ops.Routing != nil {
		huma.Register(api, huma.Operation{
			OperationID: "routing-rules-list",
			Method:      http.MethodGet,
			Path:        "/api/v1/routing-rules",
			Summary:     "Список правил маршрутизации (ALLOW / BLOCK)",
			Tags:        []string{"Policies"},
		}, func(ctx context.Context, _ *struct{}) (*struct{ Body []routing.Rule }, error) {
			if _, err := requirePerm(ctx, "ar:settings:read"); err != nil {
				return nil, err
			}
			list, err := s.ops.Routing.List(ctx)
			if err != nil {
				return nil, huma.Error500InternalServerError(err.Error())
			}
			return &struct{ Body []routing.Rule }{Body: list}, nil
		})

		huma.Register(api, huma.Operation{
			OperationID: "routing-rules-create",
			Method:      http.MethodPost,
			Path:        "/api/v1/routing-rules",
			Summary:     "Создать правило маршрутизации",
			Tags:        []string{"Policies"},
		}, func(ctx context.Context, in *struct {
			Body struct {
				Name        string   `json:"name" required:"true"`
				Description string   `json:"description,omitempty"`
				Mode        string   `json:"mode" required:"true"`
				Matchers    []string `json:"matchers"`
			}
		}) (*struct{ Body *routing.Rule }, error) {
			p, err := requirePerm(ctx, "ar:settings:update")
			if err != nil {
				return nil, err
			}
			rule, err := s.ops.Routing.Create(ctx, in.Body.Name, in.Body.Description, in.Body.Mode, in.Body.Matchers)
			if err != nil {
				return nil, mapOpsErr(err)
			}
			s.sec.RecordAudit(ctx, p.Username, "", "policy", "routing-rule-create", rule.Name, "success", nil)
			return &struct{ Body *routing.Rule }{Body: rule}, nil
		})

		huma.Register(api, huma.Operation{
			OperationID: "routing-rules-update",
			Method:      http.MethodPut,
			Path:        "/api/v1/routing-rules/{name}",
			Summary:     "Обновить правило маршрутизации",
			Tags:        []string{"Policies"},
		}, func(ctx context.Context, in *struct {
			Name string `path:"name"`
			Body struct {
				Description string   `json:"description,omitempty"`
				Mode        string   `json:"mode" required:"true"`
				Matchers    []string `json:"matchers"`
			}
		}) (*struct{ Body *routing.Rule }, error) {
			p, err := requirePerm(ctx, "ar:settings:update")
			if err != nil {
				return nil, err
			}
			rule, err := s.ops.Routing.Update(ctx, in.Name, in.Body.Description, in.Body.Mode, in.Body.Matchers)
			if err != nil {
				return nil, mapOpsErr(err)
			}
			s.sec.RecordAudit(ctx, p.Username, "", "policy", "routing-rule-update", rule.Name, "success", nil)
			return &struct{ Body *routing.Rule }{Body: rule}, nil
		})

		huma.Register(api, huma.Operation{
			OperationID: "routing-rules-delete",
			Method:      http.MethodDelete,
			Path:        "/api/v1/routing-rules/{name}",
			Summary:     "Удалить правило маршрутизации",
			Tags:        []string{"Policies"},
		}, func(ctx context.Context, in *struct {
			Name string `path:"name"`
		}) (*struct{}, error) {
			p, err := requirePerm(ctx, "ar:settings:update")
			if err != nil {
				return nil, err
			}
			if err := s.ops.Routing.Delete(ctx, in.Name); err != nil {
				return nil, mapOpsErr(err)
			}
			s.sec.RecordAudit(ctx, p.Username, "", "policy", "routing-rule-delete", in.Name, "success", nil)
			return &struct{}{}, nil
		})

		huma.Register(api, huma.Operation{
			OperationID: "routing-rules-preview",
			Method:      http.MethodPost,
			Path:        "/api/v1/routing-rules/preview",
			Summary:     "Протестировать путь против правила маршрутизации",
			Tags:        []string{"Policies"},
		}, func(ctx context.Context, in *struct {
			Body struct {
				Mode     string   `json:"mode" required:"true"`
				Matchers []string `json:"matchers"`
				Path     string   `json:"path" required:"true"`
			}
		}) (*struct {
			Body struct {
				Allowed        bool   `json:"allowed"`
				MatchedPattern string `json:"matched_pattern,omitempty"`
			}
		}, error) {
			if _, err := requirePerm(ctx, "ar:settings:read"); err != nil {
				return nil, err
			}
			allowed, pat, err := s.ops.Routing.Preview(in.Body.Mode, in.Body.Matchers, in.Body.Path)
			if err != nil {
				return nil, mapOpsErr(err)
			}
			out := &struct {
				Body struct {
					Allowed        bool   `json:"allowed"`
					MatchedPattern string `json:"matched_pattern,omitempty"`
				}
			}{}
			out.Body.Allowed = allowed
			out.Body.MatchedPattern = pat
			return out, nil
		})
	}

	// --- Cleanup Policies ---
	if s.ops.Cleanup != nil {
		huma.Register(api, huma.Operation{
			OperationID: "cleanup-policies-list",
			Method:      http.MethodGet,
			Path:        "/api/v1/cleanup-policies",
			Summary:     "Список политик очистки (Cleanup Policies)",
			Tags:        []string{"Policies"},
		}, func(ctx context.Context, _ *struct{}) (*struct{ Body []cleanup.Policy }, error) {
			if _, err := requirePerm(ctx, "ar:settings:read"); err != nil {
				return nil, err
			}
			list, err := s.ops.Cleanup.List(ctx)
			if err != nil {
				return nil, huma.Error500InternalServerError(err.Error())
			}
			return &struct{ Body []cleanup.Policy }{Body: list}, nil
		})

		huma.Register(api, huma.Operation{
			OperationID: "cleanup-policies-create",
			Method:      http.MethodPost,
			Path:        "/api/v1/cleanup-policies",
			Summary:     "Создать политику очистки",
			Tags:        []string{"Policies"},
		}, func(ctx context.Context, in *struct {
			Body struct {
				Name         string           `json:"name" required:"true"`
				Notes        string           `json:"notes,omitempty"`
				Format       string           `json:"format,omitempty"`
				Criteria     cleanup.Criteria `json:"criteria"`
				Repositories []string         `json:"repositories,omitempty"`
			}
		}) (*struct{ Body *cleanup.Policy }, error) {
			p, err := requirePerm(ctx, "ar:settings:update")
			if err != nil {
				return nil, err
			}
			pol, err := s.ops.Cleanup.Create(ctx, in.Body.Name, in.Body.Notes, in.Body.Format, in.Body.Criteria, in.Body.Repositories)
			if err != nil {
				return nil, mapOpsErr(err)
			}
			s.sec.RecordAudit(ctx, p.Username, "", "policy", "cleanup-create", pol.Name, "success", nil)
			return &struct{ Body *cleanup.Policy }{Body: pol}, nil
		})

		huma.Register(api, huma.Operation{
			OperationID: "cleanup-policies-update",
			Method:      http.MethodPut,
			Path:        "/api/v1/cleanup-policies/{name}",
			Summary:     "Обновить политику очистки",
			Tags:        []string{"Policies"},
		}, func(ctx context.Context, in *struct {
			Name string `path:"name"`
			Body struct {
				Notes        string           `json:"notes,omitempty"`
				Format       string           `json:"format,omitempty"`
				Criteria     cleanup.Criteria `json:"criteria"`
				Repositories []string         `json:"repositories,omitempty"`
			}
		}) (*struct{ Body *cleanup.Policy }, error) {
			p, err := requirePerm(ctx, "ar:settings:update")
			if err != nil {
				return nil, err
			}
			pol, err := s.ops.Cleanup.Update(ctx, in.Name, in.Body.Notes, in.Body.Format, in.Body.Criteria, in.Body.Repositories)
			if err != nil {
				return nil, mapOpsErr(err)
			}
			s.sec.RecordAudit(ctx, p.Username, "", "policy", "cleanup-update", pol.Name, "success", nil)
			return &struct{ Body *cleanup.Policy }{Body: pol}, nil
		})

		huma.Register(api, huma.Operation{
			OperationID: "cleanup-policies-delete",
			Method:      http.MethodDelete,
			Path:        "/api/v1/cleanup-policies/{name}",
			Summary:     "Удалить политику очистки",
			Tags:        []string{"Policies"},
		}, func(ctx context.Context, in *struct {
			Name string `path:"name"`
		}) (*struct{}, error) {
			p, err := requirePerm(ctx, "ar:settings:update")
			if err != nil {
				return nil, err
			}
			if err := s.ops.Cleanup.Delete(ctx, in.Name); err != nil {
				return nil, mapOpsErr(err)
			}
			s.sec.RecordAudit(ctx, p.Username, "", "policy", "cleanup-delete", in.Name, "success", nil)
			return &struct{}{}, nil
		})

		huma.Register(api, huma.Operation{
			OperationID: "cleanup-policies-preview",
			Method:      http.MethodPost,
			Path:        "/api/v1/cleanup-policies/preview",
			Summary:     "Предпросмотр кандидатов на удаление (без удаления)",
			Tags:        []string{"Policies"},
		}, func(ctx context.Context, in *struct {
			Body struct {
				Repository string           `json:"repository" required:"true"`
				Criteria   cleanup.Criteria `json:"criteria"`
				Limit      int              `json:"limit,omitempty"`
			}
		}) (*struct{ Body *cleanup.CleanupPreviewResult }, error) {
			if _, err := requirePerm(ctx, "ar:settings:read"); err != nil {
				return nil, err
			}
			res, err := s.ops.Cleanup.Preview(ctx, in.Body.Repository, in.Body.Criteria, in.Body.Limit)
			if err != nil {
				return nil, mapOpsErr(err)
			}
			return &struct{ Body *cleanup.CleanupPreviewResult }{Body: res}, nil
		})
	}

	// --- Scheduler Tasks ---
	if s.ops.Scheduler != nil {
		huma.Register(api, huma.Operation{
			OperationID: "tasks-types",
			Method:      http.MethodGet,
			Path:        "/api/v1/tasks/types",
			Summary:     "Список доступных типов фоновых задач v1",
			Tags:        []string{"Tasks"},
		}, func(ctx context.Context, _ *struct{}) (*struct{ Body []scheduler.TaskTypeInfo }, error) {
			if _, err := requirePerm(ctx, "ar:settings:read"); err != nil {
				return nil, err
			}
			return &struct{ Body []scheduler.TaskTypeInfo }{Body: s.ops.Scheduler.ListTaskTypes()}, nil
		})

		huma.Register(api, huma.Operation{
			OperationID: "tasks-list",
			Method:      http.MethodGet,
			Path:        "/api/v1/tasks",
			Summary:     "Список запланированных задач",
			Tags:        []string{"Tasks"},
		}, func(ctx context.Context, _ *struct{}) (*struct{ Body []scheduler.Task }, error) {
			if _, err := requirePerm(ctx, "ar:settings:read"); err != nil {
				return nil, err
			}
			list, err := s.ops.Scheduler.List(ctx)
			if err != nil {
				return nil, huma.Error500InternalServerError(err.Error())
			}
			return &struct{ Body []scheduler.Task }{Body: list}, nil
		})

		huma.Register(api, huma.Operation{
			OperationID: "tasks-create",
			Method:      http.MethodPost,
			Path:        "/api/v1/tasks",
			Summary:     "Создать фоновую задачу",
			Tags:        []string{"Tasks"},
		}, func(ctx context.Context, in *struct {
			Body struct {
				Name         string         `json:"name" required:"true"`
				Type         string         `json:"type" required:"true"`
				Enabled      bool           `json:"enabled"`
				ScheduleType string         `json:"schedule_type" required:"true"`
				ScheduleExpr string         `json:"schedule_expr,omitempty"`
				Properties   map[string]any `json:"properties,omitempty"`
			}
		}) (*struct{ Body *scheduler.Task }, error) {
			p, err := requirePerm(ctx, "ar:settings:update")
			if err != nil {
				return nil, err
			}
			t, err := s.ops.Scheduler.Create(ctx, in.Body.Name, in.Body.Type, in.Body.Enabled, in.Body.ScheduleType, in.Body.ScheduleExpr, in.Body.Properties)
			if err != nil {
				return nil, mapOpsErr(err)
			}
			s.sec.RecordAudit(ctx, p.Username, "", "task", "create", t.Name, "success", map[string]any{"type": t.Type})
			return &struct{ Body *scheduler.Task }{Body: t}, nil
		})

		huma.Register(api, huma.Operation{
			OperationID: "tasks-update",
			Method:      http.MethodPut,
			Path:        "/api/v1/tasks/{id}",
			Summary:     "Обновить фоновую задачу",
			Tags:        []string{"Tasks"},
		}, func(ctx context.Context, in *struct {
			ID   string `path:"id"`
			Body struct {
				Name         string         `json:"name" required:"true"`
				Type         string         `json:"type,omitempty"`
				Enabled      bool           `json:"enabled"`
				ScheduleType string         `json:"schedule_type" required:"true"`
				ScheduleExpr string         `json:"schedule_expr,omitempty"`
				Properties   map[string]any `json:"properties,omitempty"`
			}
		}) (*struct{ Body *scheduler.Task }, error) {
			p, err := requirePerm(ctx, "ar:settings:update")
			if err != nil {
				return nil, err
			}
			tid, err := uuid.Parse(in.ID)
			if err != nil {
				return nil, huma.Error400BadRequest("некорректный UUID задачи")
			}
			t, err := s.ops.Scheduler.Update(ctx, tid, in.Body.Name, in.Body.Type, in.Body.Enabled, in.Body.ScheduleType, in.Body.ScheduleExpr, in.Body.Properties)
			if err != nil {
				return nil, mapOpsErr(err)
			}
			s.sec.RecordAudit(ctx, p.Username, "", "task", "update", t.Name, "success", map[string]any{"type": t.Type, "enabled": t.Enabled})
			return &struct{ Body *scheduler.Task }{Body: t}, nil
		})

		huma.Register(api, huma.Operation{
			OperationID: "tasks-delete",
			Method:      http.MethodDelete,
			Path:        "/api/v1/tasks/{id}",
			Summary:     "Удалить фоновую задачу",
			Tags:        []string{"Tasks"},
		}, func(ctx context.Context, in *struct {
			ID string `path:"id"`
		}) (*struct{}, error) {
			p, err := requirePerm(ctx, "ar:settings:update")
			if err != nil {
				return nil, err
			}
			tid, err := uuid.Parse(in.ID)
			if err != nil {
				return nil, huma.Error400BadRequest("некорректный UUID задачи")
			}
			if err := s.ops.Scheduler.Delete(ctx, tid); err != nil {
				return nil, mapOpsErr(err)
			}
			s.sec.RecordAudit(ctx, p.Username, "", "task", "delete", in.ID, "success", nil)
			return &struct{}{}, nil
		})

		huma.Register(api, huma.Operation{
			OperationID: "tasks-run",
			Method:      http.MethodPost,
			Path:        "/api/v1/tasks/{id}/run",
			Summary:     "Запустить задачу вручную",
			Tags:        []string{"Tasks"},
		}, func(ctx context.Context, in *struct {
			ID string `path:"id"`
		}) (*struct{ Body *scheduler.Execution }, error) {
			p, err := requirePerm(ctx, "ar:settings:update")
			if err != nil {
				return nil, err
			}
			tid, err := uuid.Parse(in.ID)
			if err != nil {
				return nil, huma.Error400BadRequest("некорректный UUID задачи")
			}
			if err := s.sec.CheckActionRateLimit("tasks-run", p.Username+"|"+security.ClientIPFromContext(ctx), 6, time.Minute); err != nil {
				return nil, huma.Error429TooManyRequests(err.Error())
			}
			exec, err := s.ops.Scheduler.RunNow(ctx, tid)
			if err != nil {
				return nil, mapOpsErr(err)
			}
			s.sec.RecordAudit(ctx, p.Username, "", "task", "run", in.ID, "success", nil)
			return &struct{ Body *scheduler.Execution }{Body: exec}, nil
		})

		huma.Register(api, huma.Operation{
			OperationID: "tasks-stop",
			Method:      http.MethodPost,
			Path:        "/api/v1/tasks/{id}/stop",
			Summary:     "Остановить выполняющуюся задачу",
			Tags:        []string{"Tasks"},
		}, func(ctx context.Context, in *struct {
			ID string `path:"id"`
		}) (*struct {
			Body struct {
				Stopped bool `json:"stopped"`
			}
		}, error) {
			if _, err := requirePerm(ctx, "ar:settings:update"); err != nil {
				return nil, err
			}
			tid, err := uuid.Parse(in.ID)
			if err != nil {
				return nil, huma.Error400BadRequest("некорректный UUID задачи")
			}
			out := &struct {
				Body struct {
					Stopped bool `json:"stopped"`
				}
			}{}
			out.Body.Stopped = s.ops.Scheduler.StopTask(tid)
			return out, nil
		})

		huma.Register(api, huma.Operation{
			OperationID: "tasks-executions",
			Method:      http.MethodGet,
			Path:        "/api/v1/tasks/{id}/executions",
			Summary:     "История запусков задачи",
			Tags:        []string{"Tasks"},
		}, func(ctx context.Context, in *struct {
			ID string `path:"id"`
		}) (*struct{ Body []scheduler.Execution }, error) {
			if _, err := requirePerm(ctx, "ar:settings:read"); err != nil {
				return nil, err
			}
			tid, err := uuid.Parse(in.ID)
			if err != nil {
				return nil, huma.Error400BadRequest("некорректный UUID задачи")
			}
			list, err := s.ops.Scheduler.ListExecutions(ctx, tid, 25)
			if err != nil {
				return nil, huma.Error500InternalServerError(err.Error())
			}
			return &struct{ Body []scheduler.Execution }{Body: list}, nil
		})

		huma.Register(api, huma.Operation{
			OperationID: "tasks-logs",
			Method:      http.MethodGet,
			Path:        "/api/v1/tasks/{id}/logs",
			Summary:     "Лог последнего запуска задачи",
			Tags:        []string{"Tasks"},
		}, func(ctx context.Context, in *struct {
			ID string `path:"id"`
		}) (*struct {
			Body struct {
				Log string `json:"log"`
			}
		}, error) {
			if _, err := requirePerm(ctx, "ar:settings:read"); err != nil {
				return nil, err
			}
			tid, err := uuid.Parse(in.ID)
			if err != nil {
				return nil, huma.Error400BadRequest("некорректный UUID задачи")
			}
			logText, err := s.ops.Scheduler.ReadLatestLog(ctx, tid)
			if err != nil {
				return nil, huma.Error500InternalServerError(err.Error())
			}
			out := &struct {
				Body struct {
					Log string `json:"log"`
				}
			}{}
			out.Body.Log = logText
			return out, nil
		})
	}

	// --- SSL TrustStore ---
	if s.ops.SSL != nil {
		huma.Register(api, huma.Operation{
			OperationID: "ssl-certs-list",
			Method:      http.MethodGet,
			Path:        "/api/v1/security/ssl-certificates",
			Summary:     "Список сертификатов пользовательского SSL TrustStore",
			Tags:        []string{"Security"},
		}, func(ctx context.Context, _ *struct{}) (*struct{ Body []ssl.Certificate }, error) {
			if _, err := requirePerm(ctx, "ar:settings:read"); err != nil {
				return nil, err
			}
			list, err := s.ops.SSL.List(ctx)
			if err != nil {
				return nil, huma.Error500InternalServerError(err.Error())
			}
			return &struct{ Body []ssl.Certificate }{Body: list}, nil
		})

		huma.Register(api, huma.Operation{
			OperationID: "ssl-certs-add",
			Method:      http.MethodPost,
			Path:        "/api/v1/security/ssl-certificates",
			Summary:     "Добавить PEM-сертификат или импортировать с host:port",
			Tags:        []string{"Security"},
		}, func(ctx context.Context, in *struct {
			Body struct {
				PEM          string `json:"pem,omitempty"`
				HostPort     string `json:"host_port,omitempty"`
				SourceType   string `json:"source_type,omitempty"`
				SourceTarget string `json:"source_target,omitempty"`
				Note         string `json:"note,omitempty"`
			}
		}) (*struct{ Body *ssl.Certificate }, error) {
			p, err := requirePerm(ctx, "ar:settings:update")
			if err != nil {
				return nil, err
			}
			meta := ssl.ImportMeta{
				SourceType:   in.Body.SourceType,
				SourceTarget: in.Body.SourceTarget,
				Note:         in.Body.Note,
				CreatedBy:    p.Username,
			}
			var cert *ssl.Certificate
			if strings.TrimSpace(in.Body.HostPort) != "" {
				cert, err = s.ops.SSL.ImportFromHost(ctx, in.Body.HostPort, meta)
			} else {
				cert, err = s.ops.SSL.AddPEM(ctx, in.Body.PEM, meta)
			}
			if err != nil {
				return nil, mapOpsErr(err)
			}
			s.sec.RecordAudit(ctx, p.Username, "", "security", "ssl-cert-add", cert.Subject, "success", map[string]any{
				"source_type":   cert.SourceType,
				"source_target": cert.SourceTarget,
			})
			return &struct{ Body *ssl.Certificate }{Body: cert}, nil
		})

		huma.Register(api, huma.Operation{
			OperationID: "ssl-certs-update",
			Method:      http.MethodPut,
			Path:        "/api/v1/security/ssl-certificates/{id}",
			Summary:     "Обновить примечание к сертификату в SSL TrustStore",
			Tags:        []string{"Security"},
		}, func(ctx context.Context, in *struct {
			ID   string `path:"id"`
			Body struct {
				Note string `json:"note"`
			}
		}) (*struct{ Body *ssl.Certificate }, error) {
			p, err := requirePerm(ctx, "ar:settings:update")
			if err != nil {
				return nil, err
			}
			cid, err := uuid.Parse(in.ID)
			if err != nil {
				return nil, huma.Error400BadRequest("некорректный UUID сертификата")
			}
			cert, err := s.ops.SSL.UpdateNote(ctx, cid, in.Body.Note)
			if err != nil {
				return nil, mapOpsErr(err)
			}
			s.sec.RecordAudit(ctx, p.Username, "", "security", "ssl-cert-update", cert.Subject, "success", nil)
			return &struct{ Body *ssl.Certificate }{Body: cert}, nil
		})

		huma.Register(api, huma.Operation{
			OperationID: "ssl-certs-check",
			Method:      http.MethodPost,
			Path:        "/api/v1/security/ssl-certificates/check",
			Summary:     "Проверить доверие к TLS-цепочке upstream URL по текущему TrustStore",
			Tags:        []string{"Security"},
		}, func(ctx context.Context, in *struct {
			Body struct {
				URL string `json:"url" required:"true" minLength:"1"`
			}
		}) (*struct{ Body *ssl.TLSCheckResult }, error) {
			p := PrincipalFromContext(ctx)
			if p == nil || p.Anonymous {
				return nil, huma.Error401Unauthorized("требуется аутентификация")
			}
			canCheck := p.HasPermission("ar:settings:read") ||
				p.HasPermission("ar:repositories:create") ||
				p.HasPermission("ar:repositories:update")
			if !canCheck {
				for _, perm := range p.Permissions {
					if strings.HasPrefix(perm, "ar:repository-admin:") {
						canCheck = true
						break
					}
				}
			}
			if !canCheck {
				return nil, huma.Error403Forbidden("недостаточно прав для проверки TLS upstream")
			}
			res, err := s.ops.SSL.CheckURL(ctx, in.Body.URL)
			if err != nil {
				return nil, huma.Error400BadRequest(err.Error())
			}
			return &struct{ Body *ssl.TLSCheckResult }{Body: res}, nil
		})

		huma.Register(api, huma.Operation{
			OperationID: "ssl-certs-delete",
			Method:      http.MethodDelete,
			Path:        "/api/v1/security/ssl-certificates/{id}",
			Summary:     "Удалить сертификат из SSL TrustStore",
			Tags:        []string{"Security"},
		}, func(ctx context.Context, in *struct {
			ID string `path:"id"`
		}) (*struct{}, error) {
			p, err := requirePerm(ctx, "ar:settings:update")
			if err != nil {
				return nil, err
			}
			cid, err := uuid.Parse(in.ID)
			if err != nil {
				return nil, huma.Error400BadRequest("некорректный UUID сертификата")
			}
			if err := s.ops.SSL.Delete(ctx, cid); err != nil {
				return nil, mapOpsErr(err)
			}
			s.sec.RecordAudit(ctx, p.Username, "", "security", "ssl-cert-delete", in.ID, "success", nil)
			return &struct{}{}, nil
		})
	}

	// --- Audit Log ---
	huma.Register(api, huma.Operation{
		OperationID: "security-audit-list",
		Method:      http.MethodGet,
		Path:        "/api/v1/security/audit",
		Summary:     "Журнал аудита безопасности и административных действий",
		Tags:        []string{"Security"},
	}, func(ctx context.Context, in *struct {
		Domain string `query:"domain"`
		Actor  string `query:"actor"`
		Limit  int    `query:"limit"`
	}) (*struct{ Body []security.AuditRecord }, error) {
		if _, err := requirePerm(ctx, "ar:settings:read"); err != nil {
			return nil, err
		}
		list, err := s.sec.ListAuditLogs(ctx, in.Domain, in.Actor, in.Limit)
		if err != nil {
			return nil, huma.Error500InternalServerError(err.Error())
		}
		return &struct{ Body []security.AuditRecord }{Body: list}, nil
	})

	// --- Outbound HTTP Proxy Settings ---
	huma.Register(api, huma.Operation{
		OperationID: "system-http-get",
		Method:      http.MethodGet,
		Path:        "/api/v1/system/http",
		Summary:     "Настройки исходящего HTTP/HTTPS прокси",
		Tags:        []string{"System"},
	}, func(ctx context.Context, _ *struct{}) (*struct{ Body httpclient.ProxySettings }, error) {
		if _, err := requirePerm(ctx, "ar:settings:read"); err != nil {
			return nil, err
		}
		st := s.loadOutboundProxySettings(ctx)
		return &struct{ Body httpclient.ProxySettings }{Body: st}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "system-http-put",
		Method:      http.MethodPut,
		Path:        "/api/v1/system/http",
		Summary:     "Сохранить настройки исходящего HTTP/HTTPS прокси и Anti-SSRF whitelist",
		Tags:        []string{"System"},
	}, func(ctx context.Context, in *struct {
		Body httpclient.ProxySettings
	}) (*struct{ Body httpclient.ProxySettings }, error) {
		p, err := requirePerm(ctx, "ar:settings:update")
		if err != nil {
			return nil, err
		}
		if err := s.db.Freeze.CheckWritable(); err != nil {
			return nil, mapDomainErr(err)
		}
		if _, err := httpclient.ParseCIDRs(in.Body.AllowPrivateCIDRs); err != nil {
			return nil, huma.Error400BadRequest(err.Error())
		}
		toSave := in.Body
		toSave.ConfigAllowPrivateCIDRs = nil
		toSave.EnvHTTPProxy = ""
		toSave.EnvHTTPSProxy = ""
		toSave.EnvNoProxy = ""
		raw, _ := json.Marshal(toSave)
		if _, err := s.db.Pool.Exec(ctx, `
			INSERT INTO system_settings (key, value, updated_at) VALUES ('http_proxy', $1, NOW())
			ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = NOW()
		`, raw); err != nil {
			return nil, huma.Error500InternalServerError(err.Error())
		}
		if s.repoRT != nil && s.repoRT.HTTPClient != nil {
			if err := s.repoRT.HTTPClient.SetProxyConfig(toSave); err != nil {
				return nil, huma.Error400BadRequest(err.Error())
			}
		}
		s.logger.Info("outbound http settings updated",
			"by", p.Username,
			"proxy_enabled", toSave.Enabled,
			"allow_private_cidrs", toSave.AllowPrivateCIDRs,
		)
		s.sec.RecordAudit(ctx, p.Username, "", "system", "http-proxy-update", "http_proxy", "success", map[string]any{
			"allow_private_cidrs": toSave.AllowPrivateCIDRs,
		})
		resp := toSave
		if s.cfg != nil && len(s.cfg.Outbound.AllowPrivateCIDRs) > 0 {
			resp.ConfigAllowPrivateCIDRs = append([]string(nil), s.cfg.Outbound.AllowPrivateCIDRs...)
		}
		resp.EnvHTTPProxy, resp.EnvHTTPSProxy, resp.EnvNoProxy = httpclient.ReadEnvProxy()
		return &struct{ Body httpclient.ProxySettings }{Body: resp}, nil
	})

	// --- Email (SMTP) ---
	if s.ops.Email != nil {
		huma.Register(api, huma.Operation{
			OperationID: "system-email-get",
			Method:      http.MethodGet,
			Path:        "/api/v1/system/email",
			Summary:     "Получить настройки SMTP",
			Tags:        []string{"System"},
		}, func(ctx context.Context, _ *struct{}) (*struct{ Body *email.Settings }, error) {
			if _, err := requirePerm(ctx, "ar:settings:read"); err != nil {
				return nil, err
			}
			st, err := s.ops.Email.GetSettings(ctx)
			if err != nil {
				return nil, huma.Error500InternalServerError(err.Error())
			}
			return &struct{ Body *email.Settings }{Body: st}, nil
		})

		huma.Register(api, huma.Operation{
			OperationID: "system-email-put",
			Method:      http.MethodPut,
			Path:        "/api/v1/system/email",
			Summary:     "Сохранить настройки SMTP",
			Tags:        []string{"System"},
		}, func(ctx context.Context, in *struct {
			Body struct {
				email.Settings
				Password string `json:"password,omitempty"`
			}
		}) (*struct{ Body *email.Settings }, error) {
			p, err := requirePerm(ctx, "ar:settings:update")
			if err != nil {
				return nil, err
			}
			saved, err := s.ops.Email.SaveSettings(ctx, in.Body.Settings, in.Body.Password)
			if err != nil {
				return nil, mapOpsErr(err)
			}
			s.sec.RecordAudit(ctx, p.Username, "", "system", "smtp-update", saved.Host, "success", nil)
			return &struct{ Body *email.Settings }{Body: saved}, nil
		})

		huma.Register(api, huma.Operation{
			OperationID: "system-email-test",
			Method:      http.MethodPost,
			Path:        "/api/v1/system/email/test",
			Summary:     "Отправить тестовое письмо через SMTP",
			Tags:        []string{"System"},
		}, func(ctx context.Context, in *struct {
			Body struct {
				To string `json:"to" required:"true"`
			}
		}) (*struct {
			Body struct {
				OK bool `json:"ok"`
			}
		}, error) {
			if _, err := requirePerm(ctx, "ar:settings:update"); err != nil {
				return nil, err
			}
			if err := s.ops.Email.Send(ctx, in.Body.To, "Тестовое уведомление Artifact Registry", "SMTP настроен корректно."); err != nil {
				return nil, huma.Error400BadRequest(err.Error())
			}
			out := &struct {
				Body struct {
					OK bool `json:"ok"`
				}
			}{}
			out.Body.OK = true
			return out, nil
		})
	}

	// --- Webhooks ---
	if s.ops.Webhook != nil {
		huma.Register(api, huma.Operation{
			OperationID: "system-webhooks-list",
			Method:      http.MethodGet,
			Path:        "/api/v1/system/webhooks",
			Summary:     "Список вебхуков (HMAC-SHA256)",
			Tags:        []string{"System"},
		}, func(ctx context.Context, _ *struct{}) (*struct{ Body []webhook.Webhook }, error) {
			if _, err := requirePerm(ctx, "ar:settings:read"); err != nil {
				return nil, err
			}
			list, err := s.ops.Webhook.List(ctx)
			if err != nil {
				return nil, huma.Error500InternalServerError(err.Error())
			}
			return &struct{ Body []webhook.Webhook }{Body: list}, nil
		})

		huma.Register(api, huma.Operation{
			OperationID: "system-webhooks-create",
			Method:      http.MethodPost,
			Path:        "/api/v1/system/webhooks",
			Summary:     "Создать вебхук",
			Tags:        []string{"System"},
		}, func(ctx context.Context, in *struct {
			Body struct {
				Name    string   `json:"name" required:"true"`
				URL     string   `json:"url" required:"true"`
				Secret  string   `json:"secret,omitempty"`
				Events  []string `json:"events,omitempty"`
				Enabled bool     `json:"enabled"`
			}
		}) (*struct{ Body *webhook.Webhook }, error) {
			p, err := requirePerm(ctx, "ar:settings:update")
			if err != nil {
				return nil, err
			}
			wh, err := s.ops.Webhook.Create(ctx, in.Body.Name, in.Body.URL, in.Body.Secret, in.Body.Events, in.Body.Enabled)
			if err != nil {
				return nil, mapOpsErr(err)
			}
			s.sec.RecordAudit(ctx, p.Username, "", "system", "webhook-create", wh.Name, "success", nil)
			return &struct{ Body *webhook.Webhook }{Body: wh}, nil
		})

		huma.Register(api, huma.Operation{
			OperationID: "system-webhooks-delete",
			Method:      http.MethodDelete,
			Path:        "/api/v1/system/webhooks/{id}",
			Summary:     "Удалить вебхук",
			Tags:        []string{"System"},
		}, func(ctx context.Context, in *struct {
			ID string `path:"id"`
		}) (*struct{}, error) {
			p, err := requirePerm(ctx, "ar:settings:update")
			if err != nil {
				return nil, err
			}
			wid, err := uuid.Parse(in.ID)
			if err != nil {
				return nil, huma.Error400BadRequest("некорректный UUID вебхука")
			}
			if err := s.ops.Webhook.Delete(ctx, wid); err != nil {
				return nil, mapOpsErr(err)
			}
			s.sec.RecordAudit(ctx, p.Username, "", "system", "webhook-delete", in.ID, "success", nil)
			return &struct{}{}, nil
		})
	}

	// --- Logging & Live Logs ---
	if s.ops.LogHub != nil {
		huma.Register(api, huma.Operation{
			OperationID: "system-logging-get",
			Method:      http.MethodGet,
			Path:        "/api/v1/system/logging",
			Summary:     "Текущий уровень логирования slog",
			Tags:        []string{"System"},
		}, func(ctx context.Context, _ *struct{}) (*struct {
			Body struct {
				Level string `json:"level"`
			}
		}, error) {
			if _, err := requirePerm(ctx, "ar:settings:read"); err != nil {
				return nil, err
			}
			out := &struct {
				Body struct {
					Level string `json:"level"`
				}
			}{}
			out.Body.Level = s.ops.LogHub.LevelString()
			return out, nil
		})

		huma.Register(api, huma.Operation{
			OperationID: "system-logging-put",
			Method:      http.MethodPut,
			Path:        "/api/v1/system/logging",
			Summary:     "Изменить уровень логирования slog на лету",
			Tags:        []string{"System"},
		}, func(ctx context.Context, in *struct {
			Body struct {
				Level string `json:"level" required:"true"`
			}
		}) (*struct {
			Body struct {
				Level string `json:"level"`
			}
		}, error) {
			p, err := requirePerm(ctx, "ar:settings:update")
			if err != nil {
				return nil, err
			}
			if err := s.ops.LogHub.SetLevel(in.Body.Level); err != nil {
				return nil, huma.Error400BadRequest(err.Error())
			}
			s.logger.Info("log level changed dynamically", "level", s.ops.LogHub.LevelString(), "by", p.Username)
			out := &struct {
				Body struct {
					Level string `json:"level"`
				}
			}{}
			out.Body.Level = s.ops.LogHub.LevelString()
			return out, nil
		})

		huma.Register(api, huma.Operation{
			OperationID: "system-logs-get",
			Method:      http.MethodGet,
			Path:        "/api/v1/system/logs",
			Summary:     "Получить последние записи системного лога",
			Tags:        []string{"System"},
		}, func(ctx context.Context, in *struct {
			Limit int `query:"limit"`
		}) (*struct{ Body []support.LogEntry }, error) {
			if _, err := requirePerm(ctx, "ar:settings:read"); err != nil {
				return nil, err
			}
			limit := in.Limit
			if limit <= 0 {
				limit = 200
			}
			return &struct{ Body []support.LogEntry }{Body: s.ops.LogHub.Recent(limit)}, nil
		})
	}
}

func (s *Server) loadOutboundProxySettings(ctx context.Context) httpclient.ProxySettings {
	st := httpclient.ProxySettings{TimeoutSec: 60}
	var raw []byte
	if err := s.db.Pool.QueryRow(ctx, `SELECT value FROM system_settings WHERE key = 'http_proxy'`).Scan(&raw); err == nil {
		_ = json.Unmarshal(raw, &st)
		if st.TimeoutSec == 0 {
			st.TimeoutSec = 60
		}
	}
	if s.cfg != nil && len(s.cfg.Outbound.AllowPrivateCIDRs) > 0 {
		st.ConfigAllowPrivateCIDRs = append([]string(nil), s.cfg.Outbound.AllowPrivateCIDRs...)
	}
	st.EnvHTTPProxy, st.EnvHTTPSProxy, st.EnvNoProxy = httpclient.ReadEnvProxy()
	return st
}

func (s *Server) handleCleanupDryRunCSV(w http.ResponseWriter, r *http.Request) {
	if s.ops == nil || s.ops.Cleanup == nil {
		http.Error(w, "cleanup service is unavailable", http.StatusServiceUnavailable)
		return
	}
	p := PrincipalFromContext(r.Context())
	if p == nil || !p.HasPermission("ar:settings:read") {
		http.Error(w, "недостаточно прав", http.StatusForbidden)
		return
	}
	var req struct {
		Repository string           `json:"repository"`
		Criteria   cleanup.Criteria `json:"criteria"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid json: "+err.Error(), http.StatusBadRequest)
		return
	}
	csvBytes, err := s.ops.Cleanup.DryRunCSV(r.Context(), req.Repository, req.Criteria)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	safeRepo := strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' {
			return r
		}
		return '_'
	}, req.Repository)
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename=%q`, "cleanup-dry-run-"+safeRepo+".csv"))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(csvBytes)
}

func (s *Server) handleSupportZIP(w http.ResponseWriter, r *http.Request) {
	p := PrincipalFromContext(r.Context())
	if p == nil || !p.HasPermission("ar:*") {
		http.Error(w, "требуются права администратора", http.StatusForbidden)
		return
	}
	if s.ops == nil || s.repoRT == nil {
		http.Error(w, "support service is unavailable", http.StatusServiceUnavailable)
		return
	}
	var repoMgr = s.repoRT.Manager
	auditLogs, err := s.sec.ListAuditLogs(r.Context(), "", "", 2000)
	if err != nil {
		s.logger.Warn("support-zip: failed to load audit logs", "err", err)
	}
	var buf bytes.Buffer
	if err := support.GenerateSupportZIP(r.Context(), &buf, AppVersion, s.startedAt, s.cfg, s.blobMgr, repoMgr, s.ops.LogHub, auditLogs); err != nil {
		s.logger.Error("support-zip generation failed", "err", err)
		http.Error(w, "failed to generate support archive", http.StatusInternalServerError)
		return
	}
	filename := fmt.Sprintf("artifact-registry-support-%s.zip", time.Now().UTC().Format("20060102-150405"))
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename=%q`, filename))
	w.Header().Set("Content-Length", fmt.Sprintf("%d", buf.Len()))
	w.WriteHeader(http.StatusOK)
	_, _ = buf.WriteTo(w)
}
