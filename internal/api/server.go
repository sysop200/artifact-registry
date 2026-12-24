package api

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"path"
	"runtime"
	"strings"
	"time"

	"artifact-registry/internal/blobstore"
	"artifact-registry/internal/config"
	"artifact-registry/internal/database"
	"artifact-registry/internal/events"
	"artifact-registry/internal/httpclient"
	"artifact-registry/internal/repository"
	"artifact-registry/internal/search"
	"artifact-registry/internal/security"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// AppVersion задаёт версию приложения (может переопределяться при релизной сборке через -ldflags -X).
var AppVersion = "1.1.10-6"

// ReadinessChecker проверяет готовность жизненного цикла.
type ReadinessChecker interface {
	IsReady() bool
}

// Server объединяет HTTP-маршрутизатор chi, OpenAPI 3.1 (huma/v2), SSE и встроенный SPA.
type Server struct {
	cfg        *config.Config
	db         *database.DB
	blobMgr    *blobstore.Manager
	sec        *security.Service
	bus        *events.Bus
	repoRT     *repository.PluginRuntime
	searchSvc  *search.Service
	ops        *OperationsServices
	readiness  ReadinessChecker
	spaFS      fs.FS
	logger     *slog.Logger
	startedAt  time.Time
	uploadSem  chan struct{}
	indexHTML  []byte
	indexETag  string
	router     chi.Router
	httpServer *http.Server
}

func NewServer(
	cfg *config.Config,
	db *database.DB,
	blobMgr *blobstore.Manager,
	sec *security.Service,
	bus *events.Bus,
	repoRT *repository.PluginRuntime,
	searchSvc *search.Service,
	ops *OperationsServices,
	readiness ReadinessChecker,
	spaFS fs.FS,
	logger *slog.Logger,
) *Server {
	s := &Server{
		cfg:       cfg,
		db:        db,
		blobMgr:   blobMgr,
		sec:       sec,
		bus:       bus,
		repoRT:    repoRT,
		searchSvc: searchSvc,
		ops:       ops,
		readiness: readiness,
		spaFS:     spaFS,
		logger:    logger,
		startedAt: time.Now().UTC(),
		uploadSem: make(chan struct{}, 8),
	}
	s.buildRouter()
	if s.spaFS != nil {
		if raw, err := fs.ReadFile(s.spaFS, "index.html"); err == nil {
			sum := sha256.Sum256(raw)
			s.indexHTML = raw
			s.indexETag = fmt.Sprintf(`"%s-%x"`, AppVersion, sum[:8])
		}
	}
	registerDBPoolMetrics(db)
	// Глобальные http.Server.ReadTimeout/WriteTimeout намеренно не заданы, чтобы не обрывать потоковое
	// скачивание многогигабайтных артефактов и длительные SSE-подключения (/api/v1/events/stream).
	// Защита от slowloris обеспечивается ReadHeaderTimeout, IdleTimeout, MaxHeaderBytes и bodyReadTimeoutMiddleware.
	s.httpServer = &http.Server{
		Addr:              cfg.Addr(),
		Handler:           s.router,
		ReadHeaderTimeout: cfg.Server.ReadHeaderTimeout,
		IdleTimeout:       cfg.Server.IdleTimeout,
		MaxHeaderBytes:    32 << 10,
	}
	return s
}

func (s *Server) Handler() http.Handler { return s.router }

func (s *Server) Start() error {
	s.logger.Info("starting HTTP server", "addr", s.cfg.Addr(), "tls", s.cfg.Server.TLS.Enabled)
	if s.cfg.Server.TLS.Enabled {
		if _, err := tls.LoadX509KeyPair(s.cfg.Server.TLS.CertFile, s.cfg.Server.TLS.KeyFile); err != nil {
			return fmt.Errorf("load TLS keypair: %w", err)
		}
	}
	ln, err := net.Listen("tcp", s.cfg.Addr())
	if err != nil {
		return fmt.Errorf("listen %s: %w", s.cfg.Addr(), err)
	}
	go func() {
		var serveErr error
		if s.cfg.Server.TLS.Enabled {
			serveErr = s.httpServer.ServeTLS(ln, s.cfg.Server.TLS.CertFile, s.cfg.Server.TLS.KeyFile)
		} else {
			serveErr = s.httpServer.Serve(ln)
		}
		if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			s.logger.Error("HTTP server crashed", "error", serveErr)
		}
	}()
	return nil
}

func (s *Server) Shutdown(ctx context.Context) error {
	return s.httpServer.Shutdown(ctx)
}

func (s *Server) buildRouter() {
	r := chi.NewRouter()
	r.Use(middleware.RequestID)
	r.Use(bodyReadTimeoutMiddleware(30*time.Second, 15*time.Minute))
	r.Use(trustedRealIPMiddleware(parseTrustedProxies(s.cfg.Server.TrustedProxies)))
	r.Use(slogRecovererMiddleware(s.logger))
	r.Use(securityHeadersMiddleware)
	r.Use(corsMiddleware(s.cfg.Server.CORS))
	r.Use(metricsMiddleware)
	r.Use(authMiddleware(s.sec, s.cfg.Security))
	r.Use(requestLoggingMiddleware(s.logger))
	r.Use(csrfMiddleware(s.cfg.Security))

	// Системные пробы и Prometheus
	r.Get("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})
	r.Get("/readyz", func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if (s.readiness != nil && !s.readiness.IsReady()) || s.db.Ping(req.Context()) != nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"status":"not_ready"}`))
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ready"}`))
	})
	r.Handle("/metrics", s.metricsAccessMiddleware(promhttp.Handler()))

	// SSE поток реального времени
	r.Get("/api/v1/events/stream", s.handleSSE)

	// OpenAPI 3.1 (Huma v2 поверх chi) — DocsPath отключаем, отдаём автономный /api/docs без внешних CDN
	humaCfg := huma.DefaultConfig("Artifact Registry API", AppVersion)
	humaCfg.Info.Description = "Единый REST API менеджера артефактов Artifact Registry (OpenAPI 3.1, RFC 7807)"
	humaCfg.OpenAPIPath = "/api/openapi"
	humaCfg.DocsPath = ""
	humaCfg.SchemasPath = "/api/schemas"
	api := humachi.New(r, humaCfg)
	r.Get("/api/docs", s.handleAutonomousAPIDocs)
	r.Get("/api/docs.js", s.handleAutonomousAPIDocsJS)

	s.registerAuthRoutes(api)
	s.registerBlobStoreRoutes(api)
	s.registerRepositoryRoutes(api, r)
	s.registerOperationsRoutes(api, r)
	s.registerSecurityRoutes(api)
	s.registerSystemRoutes(api)

	// Встроенный SPA (React 19 + History API fallback)
	if s.spaFS != nil {
		r.NotFound(s.handleSPA)
	}
	s.router = r
}

func (s *Server) handleSSE(w http.ResponseWriter, r *http.Request) {
	p := PrincipalFromContext(r.Context())
	if p == nil || p.Anonymous {
		http.Error(w, "требуется аутентификация", http.StatusUnauthorized)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	ch := s.bus.SubscribeSSE()
	if ch == nil {
		http.Error(w, "превышен лимит одновременных SSE-подключений", http.StatusServiceUnavailable)
		return
	}
	defer s.bus.UnsubscribeSSE(ch)

	// Стартовое событие состояния системы
	_, _ = fmt.Fprintf(w, "event: connected\ndata: {\"frozen\":%v,\"version\":%q}\n\n", s.db.Freeze.IsFrozen(), AppVersion)
	flusher.Flush()

	heartbeat := time.NewTicker(25 * time.Second)
	defer heartbeat.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-heartbeat.C:
			_, _ = fmt.Fprint(w, ": heartbeat\n\n")
			flusher.Flush()
		case msg, open := <-ch:
			if !open {
				return
			}
			_, _ = fmt.Fprintf(w, "event: system\ndata: %s\n\n", msg)
			flusher.Flush()
		}
	}
}

func (s *Server) handleSPA(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/") || strings.HasPrefix(r.URL.Path, "/repository/") || strings.HasPrefix(r.URL.Path, "/v2") {
		http.NotFound(w, r)
		return
	}
	clean := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
	if clean == "" || clean == "." {
		clean = "index.html"
	}
	if clean != "index.html" {
		if f, err := s.spaFS.Open(clean); err == nil {
			_ = f.Close()
			http.FileServerFS(s.spaFS).ServeHTTP(w, r)
			return
		}
	}
	// History API fallback и корневой index.html (кэшируем в памяти при старте, отдаём с ETag + no-cache).
	raw := s.indexHTML
	if raw == nil {
		var err error
		raw, err = fs.ReadFile(s.spaFS, "index.html")
		if err != nil {
			http.NotFound(w, r)
			return
		}
	}
	w.Header().Set("Cache-Control", "no-cache")
	if s.indexETag != "" {
		w.Header().Set("ETag", s.indexETag)
		if r.Header.Get("If-None-Match") == s.indexETag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(raw)
}

// --- Хелперы авторизации и маппинга ошибок (RFC 7807) ---

func requireAuth(ctx context.Context) (*security.Principal, error) {
	p := PrincipalFromContext(ctx)
	if p == nil || p.Anonymous {
		return nil, huma.Error401Unauthorized("требуется аутентификация")
	}
	return p, nil
}

func requirePerm(ctx context.Context, perm string) (*security.Principal, error) {
	p := PrincipalFromContext(ctx)
	if p == nil {
		return nil, huma.Error401Unauthorized("требуется аутентификация")
	}
	if !p.HasPermission(perm) {
		if p.Anonymous {
			return nil, huma.Error401Unauthorized("требуется аутентификация")
		}
		return nil, huma.Error403Forbidden("недостаточно прав: требуется " + perm)
	}
	return p, nil
}

func mapDomainErr(err error) error {
	switch {
	case errors.Is(err, database.ErrReadOnlyFrozen):
		return huma.Error503ServiceUnavailable("система находится в режиме обслуживания (запись временно заблокирована)")
	case errors.Is(err, security.ErrRateLimited),
		errors.Is(err, security.ErrArgonBusy):
		return huma.NewError(http.StatusTooManyRequests, err.Error())
	case errors.Is(err, security.ErrInvalidCredentials),
		errors.Is(err, security.ErrTokenRevoked):
		return huma.Error401Unauthorized(err.Error())
	case errors.Is(err, security.ErrUserNotFound),
		errors.Is(err, security.ErrRoleNotFound),
		errors.Is(err, security.ErrPrivilegeNotFound),
		errors.Is(err, security.ErrTokenNotFound),
		errors.Is(err, security.ErrSecretNotFound),
		errors.Is(err, blobstore.ErrStoreNotFound),
		errors.Is(err, blobstore.ErrNotFound),
		errors.Is(err, repository.ErrRepositoryNotFound),
		errors.Is(err, repository.ErrAssetNotFound),
		errors.Is(err, repository.ErrComponentNotFound),
		errors.Is(err, repository.ErrGPGKeyNotConfigured):
		return huma.Error404NotFound(err.Error())
	case errors.Is(err, security.ErrUserExists),
		errors.Is(err, security.ErrRoleExists),
		errors.Is(err, security.ErrPrivilegeExists),
		errors.Is(err, security.ErrTokenExists),
		errors.Is(err, blobstore.ErrStoreExists),
		errors.Is(err, blobstore.ErrStoreInUse),
		errors.Is(err, repository.ErrRepositoryExists),
		errors.Is(err, repository.ErrAssetAlreadyExists):
		return huma.Error409Conflict(err.Error())
	case errors.Is(err, security.ErrReadOnlyEntity),
		errors.Is(err, repository.ErrWriteDenied),
		errors.Is(err, httpclient.ErrSSRFBlocked),
		errors.Is(err, httpclient.ErrMetadataAccess):
		return huma.Error403Forbidden(err.Error())
	case errors.Is(err, repository.ErrPayloadTooLarge):
		return huma.NewError(http.StatusRequestEntityTooLarge, err.Error())
	case errors.Is(err, repository.ErrQuotaExceeded),
		errors.Is(err, blobstore.ErrQuotaExceeded):
		return huma.NewError(http.StatusInsufficientStorage, err.Error())
	case errors.Is(err, repository.ErrRepositoryOffline):
		return huma.Error503ServiceUnavailable(err.Error())
	case errors.Is(err, repository.ErrUpstreamUnavailable):
		return huma.Error502BadGateway(err.Error())
	case errors.Is(err, security.ErrWeakPassword),
		errors.Is(err, repository.ErrInvalidConfiguration),
		errors.Is(err, repository.ErrInvalidPath),
		errors.Is(err, repository.ErrInvalidRepoName),
		errors.Is(err, repository.ErrUnsupportedFormat),
		errors.Is(err, repository.ErrUnsupportedRepoType),
		errors.Is(err, blobstore.ErrInvalidStoreType),
		errors.Is(err, blobstore.ErrInvalidOffset),
		errors.Is(err, blobstore.ErrDigestMismatch):
		return huma.Error400BadRequest(err.Error())
	default:
		slog.Error("unhandled API error", "error", err)
		return huma.Error500InternalServerError("внутренняя ошибка сервера")
	}
}

// --- Auth & Onboarding Routes ---

type loginInput struct {
	Body struct {
		Username string `json:"username" required:"true"`
		Password string `json:"password" required:"true"`
	}
}

type loginOutput struct {
	SetCookie []http.Cookie `header:"Set-Cookie"`
	Body      struct {
		User       *security.Principal `json:"user"`
		CSRFToken  string              `json:"csrf_token"`
		Onboarding bool                `json:"onboarding_required"`
	}
}

type meOutput struct {
	Body struct {
		Authenticated bool                     `json:"authenticated"`
		User          *security.Principal      `json:"user,omitempty"`
		Anonymous     *security.AnonymousSettings `json:"anonymous"`
		Onboarding    *security.OnboardingStatus  `json:"onboarding"`
		Frozen        bool                     `json:"frozen"`
		Version       string                   `json:"version"`
	}
}

func (s *Server) registerAuthRoutes(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "auth-login",
		Method:      http.MethodPost,
		Path:        "/api/v1/auth/login",
		Summary:     "Вход в систему (JWT Cookie + CSRF)",
		Tags:        []string{"Auth"},
	}, func(ctx context.Context, in *loginInput) (*loginOutput, error) {
		username := strings.TrimSpace(in.Body.Username)
		ip := security.ClientIPFromContext(ctx)
		if err := s.sec.CheckLoginRateLimit(ip, username); err != nil {
			s.sec.RecordAudit(ctx, username, ip, "security", "login", username, "rate_limited", nil)
			return nil, mapDomainErr(err)
		}
		p, err := s.sec.Authenticate(ctx, username, in.Body.Password)
		if err != nil {
			if !errors.Is(err, security.ErrArgonBusy) {
				s.sec.RecordAuthResult(ip, username, false)
			}
			s.sec.RecordAudit(ctx, username, ip, "security", "login", username, "failure", nil)
			return nil, mapDomainErr(err)
		}
		s.sec.RecordAuthResult(ip, username, true)
		jwtStr, _, exp, err := s.sec.IssueSessionJWT(p)
		if err != nil {
			return nil, huma.Error500InternalServerError("failed to issue session")
		}
		csrf := generateCSRFToken()
		s.sec.RecordAudit(ctx, p.Username, ip, "security", "login", p.Username, "success", nil)

		out := &loginOutput{
			SetCookie: []http.Cookie{
				{
					Name:     s.cfg.Security.CookieName,
					Value:    jwtStr,
					Path:     "/",
					Expires:  exp,
					HttpOnly: true,
					Secure:   s.cfg.Security.CookieSecure,
					SameSite: http.SameSiteLaxMode,
				},
				{
					Name:     csrfCookieName,
					Value:    csrf,
					Path:     "/",
					Expires:  exp,
					HttpOnly: false,
					Secure:   s.cfg.Security.CookieSecure,
					SameSite: http.SameSiteLaxMode,
				},
			},
		}
		out.Body.User = p
		out.Body.CSRFToken = csrf
		out.Body.Onboarding = p.MustChangePassword
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "auth-logout",
		Method:      http.MethodPost,
		Path:        "/api/v1/auth/logout",
		Summary:     "Выход из системы и отзыв JWT",
		Tags:        []string{"Auth"},
	}, func(ctx context.Context, _ *struct{}) (*struct {
		SetCookie []http.Cookie `header:"Set-Cookie"`
		Body      struct {
			OK bool `json:"ok"`
		}
	}, error) {
		if err := s.sec.CheckActionRateLimit("auth-logout", security.ClientIPFromContext(ctx), 30, time.Minute); err != nil {
			return nil, huma.Error429TooManyRequests(err.Error())
		}
		if p := PrincipalFromContext(ctx); p != nil && p.SessionJTI != "" {
			_ = s.sec.RevokeSessionJWT(ctx, p.SessionJTI)
			s.sec.RecordAudit(ctx, p.Username, "", "security", "logout", p.Username, "success", nil)
		}
		out := &struct {
			SetCookie []http.Cookie `header:"Set-Cookie"`
			Body      struct {
				OK bool `json:"ok"`
			}
		}{
			SetCookie: []http.Cookie{
				{Name: s.cfg.Security.CookieName, Value: "", Path: "/", MaxAge: -1, HttpOnly: true, Secure: s.cfg.Security.CookieSecure, SameSite: http.SameSiteLaxMode},
				{Name: csrfCookieName, Value: "", Path: "/", MaxAge: -1, Secure: s.cfg.Security.CookieSecure, SameSite: http.SameSiteLaxMode},
			},
		}
		out.Body.OK = true
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "auth-me",
		Method:      http.MethodGet,
		Path:        "/api/v1/auth/me",
		Summary:     "Текущий пользователь, права RBAC и статус системы",
		Tags:        []string{"Auth"},
	}, func(ctx context.Context, _ *struct{}) (*meOutput, error) {
		p := PrincipalFromContext(ctx)
		anon, _ := s.sec.GetAnonymousSettings(ctx)
		onb, _ := s.sec.GetOnboardingStatus(ctx)

		out := &meOutput{}
		out.Body.Authenticated = p != nil && !p.Anonymous
		out.Body.User = p
		out.Body.Anonymous = anon
		out.Body.Onboarding = onb
		out.Body.Frozen = s.db.Freeze.IsFrozen()
		out.Body.Version = AppVersion
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "auth-change-password",
		Method:      http.MethodPost,
		Path:        "/api/v1/auth/change-password",
		Summary:     "Смена пароля текущего пользователя",
		Tags:        []string{"Auth"},
	}, func(ctx context.Context, in *struct {
		Body struct {
			CurrentPassword string `json:"current_password" required:"true"`
			NewPassword     string `json:"new_password" required:"true"`
		}
	}) (*struct {
		Body struct {
			OK bool `json:"ok"`
		}
	}, error) {
		p, err := requireAuth(ctx)
		if err != nil {
			return nil, err
		}
		if _, err := s.sec.Authenticate(ctx, p.Username, in.Body.CurrentPassword); err != nil {
			return nil, huma.Error400BadRequest("текущий пароль указан неверно")
		}
		if err := s.sec.ChangePassword(ctx, p.UserID, in.Body.NewPassword); err != nil {
			return nil, mapDomainErr(err)
		}
		s.sec.RecordAudit(ctx, p.Username, "", "security", "change-password", p.Username, "success", nil)
		out := &struct {
			Body struct {
				OK bool `json:"ok"`
			}
		}{}
		out.Body.OK = true
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "auth-onboarding-complete",
		Method:      http.MethodPost,
		Path:        "/api/v1/auth/onboarding/complete",
		Summary:     "Завершение мастера первичной настройки (смена пароля admin + anonymous)",
		Tags:        []string{"Auth"},
	}, func(ctx context.Context, in *struct {
		Body struct {
			NewPassword    string `json:"new_password" required:"true"`
			AllowAnonymous bool   `json:"allow_anonymous"`
		}
	}) (*struct {
		Body struct {
			OK bool `json:"ok"`
		}
	}, error) {
		p, err := requirePerm(ctx, "ar:*")
		if err != nil {
			return nil, err
		}
		if err := s.sec.ChangePassword(ctx, p.UserID, in.Body.NewPassword); err != nil {
			return nil, mapDomainErr(err)
		}
		if _, err := s.sec.SetAnonymousSettings(ctx, security.AnonymousSettings{
			Enabled:  in.Body.AllowAnonymous,
			Username: "anonymous",
			Realm:    "local",
		}); err != nil {
			return nil, mapDomainErr(err)
		}
		s.sec.RecordAudit(ctx, p.Username, "", "security", "onboarding-complete", "admin", "success", map[string]any{
			"allow_anonymous": in.Body.AllowAnonymous,
		})
		s.bus.Publish("onboarding.completed", map[string]any{"allow_anonymous": in.Body.AllowAnonymous})
		out := &struct {
			Body struct {
				OK bool `json:"ok"`
			}
		}{}
		out.Body.OK = true
		return out, nil
	})
}

// --- BlobStore Routes ---

func (s *Server) registerBlobStoreRoutes(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "blobstores-list",
		Method:      http.MethodGet,
		Path:        "/api/v1/blobstores",
		Summary:     "Список файловых хранилищ BlobStore с метриками и квотами",
		Tags:        []string{"BlobStores"},
	}, func(ctx context.Context, _ *struct{}) (*struct {
		Body []blobstore.StoreConfigRecord
	}, error) {
		if _, err := requirePerm(ctx, "ar:blobstores:read"); err != nil {
			return nil, err
		}
		list, err := s.blobMgr.List(ctx)
		if err != nil {
			return nil, huma.Error500InternalServerError(err.Error())
		}
		return &struct{ Body []blobstore.StoreConfigRecord }{Body: list}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "blobstores-create",
		Method:      http.MethodPost,
		Path:        "/api/v1/blobstores",
		Summary:     "Создать файловое хранилище BlobStore",
		Tags:        []string{"BlobStores"},
	}, func(ctx context.Context, in *struct {
		Body struct {
			Name      string                    `json:"name" required:"true" minLength:"1" maxLength:"200"`
			Type      string                    `json:"type" default:"file"`
			Path      string                    `json:"path,omitempty"`
			SoftQuota blobstore.SoftQuotaConfig `json:"soft_quota,omitempty"`
		}
	}) (*struct {
		Body *blobstore.StoreConfigRecord
	}, error) {
		p, err := requirePerm(ctx, "ar:blobstores:create")
		if err != nil {
			return nil, err
		}
		if in.Body.Type != "" && in.Body.Type != blobstore.TypeFile {
			return nil, huma.Error400BadRequest("в v1 поддерживается только файловый тип хранилища (file); S3 запланирован на v2")
		}
		if err := normalizeAndValidateSoftQuota(&in.Body.SoftQuota); err != nil {
			return nil, huma.Error400BadRequest(err.Error())
		}
		rec, err := s.blobMgr.CreateFile(ctx, strings.TrimSpace(in.Body.Name), strings.TrimSpace(in.Body.Path), in.Body.SoftQuota)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		s.sec.RecordAudit(ctx, p.Username, "", "blobstore", "create", rec.Name, "success", map[string]any{"path": rec.Path})
		s.bus.Publish("blobstore.changed", map[string]any{"name": rec.Name, "action": "created"})
		return &struct{ Body *blobstore.StoreConfigRecord }{Body: rec}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "blobstores-update",
		Method:      http.MethodPut,
		Path:        "/api/v1/blobstores/{name}",
		Summary:     "Обновить мягкую квоту BlobStore",
		Tags:        []string{"BlobStores"},
	}, func(ctx context.Context, in *struct {
		Name string `path:"name"`
		Body struct {
			SoftQuota blobstore.SoftQuotaConfig `json:"soft_quota"`
		}
	}) (*struct {
		Body *blobstore.StoreConfigRecord
	}, error) {
		p, err := requirePerm(ctx, "ar:blobstores:update")
		if err != nil {
			return nil, err
		}
		if err := normalizeAndValidateSoftQuota(&in.Body.SoftQuota); err != nil {
			return nil, huma.Error400BadRequest(err.Error())
		}
		rec, err := s.blobMgr.UpdateQuota(ctx, in.Name, in.Body.SoftQuota)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		s.sec.RecordAudit(ctx, p.Username, "", "blobstore", "update", rec.Name, "success", map[string]any{"soft_quota": rec.SoftQuota})
		s.bus.Publish("blobstore.changed", map[string]any{"name": rec.Name, "action": "updated"})
		return &struct{ Body *blobstore.StoreConfigRecord }{Body: rec}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "blobstores-delete",
		Method:      http.MethodDelete,
		Path:        "/api/v1/blobstores/{name}",
		Summary:     "Удалить BlobStore",
		Tags:        []string{"BlobStores"},
	}, func(ctx context.Context, in *struct {
		Name string `path:"name"`
	}) (*struct{}, error) {
		p, err := requirePerm(ctx, "ar:blobstores:delete")
		if err != nil {
			return nil, err
		}
		if err := s.blobMgr.Delete(ctx, in.Name); err != nil {
			return nil, mapDomainErr(err)
		}
		s.sec.RecordAudit(ctx, p.Username, "", "blobstore", "delete", in.Name, "success", nil)
		s.bus.Publish("blobstore.changed", map[string]any{"name": in.Name, "action": "deleted"})
		return &struct{}{}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "blobstores-quota-status",
		Method:      http.MethodGet,
		Path:        "/api/v1/blobstores/{name}/quota-status",
		Summary:     "Статус мягкой квоты BlobStore",
		Tags:        []string{"BlobStores"},
	}, func(ctx context.Context, in *struct {
		Name string `path:"name"`
	}) (*struct {
		Body *blobstore.QuotaStatus
	}, error) {
		if _, err := requirePerm(ctx, "ar:blobstores:read"); err != nil {
			return nil, err
		}
		st, err := s.blobMgr.Get(in.Name)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		qs, err := st.QuotaStatus(ctx)
		if err != nil {
			return nil, huma.Error500InternalServerError(err.Error())
		}
		return &struct{ Body *blobstore.QuotaStatus }{Body: qs}, nil
	})
}

// --- Security Routes (Users, Roles, Privileges, Tokens, Anonymous) ---

func (s *Server) registerSecurityRoutes(api huma.API) {
	// Users
	huma.Register(api, huma.Operation{
		OperationID: "users-list",
		Method:      http.MethodGet,
		Path:        "/api/v1/security/users",
		Summary:     "Список локальных пользователей",
		Tags:        []string{"Security"},
	}, func(ctx context.Context, _ *struct{}) (*struct{ Body []security.User }, error) {
		if _, err := requirePerm(ctx, "ar:users:read"); err != nil {
			return nil, err
		}
		list, err := s.sec.ListUsers(ctx)
		if err != nil {
			return nil, huma.Error500InternalServerError(err.Error())
		}
		return &struct{ Body []security.User }{Body: list}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "users-create",
		Method:      http.MethodPost,
		Path:        "/api/v1/security/users",
		Summary:     "Создать локального пользователя",
		Tags:        []string{"Security"},
	}, func(ctx context.Context, in *struct {
		Body struct {
			Username  string   `json:"username" required:"true" minLength:"2"`
			FirstName string   `json:"first_name,omitempty"`
			LastName  string   `json:"last_name,omitempty"`
			Email     string   `json:"email,omitempty"`
			Password  string   `json:"password" required:"true"`
			Status    string   `json:"status,omitempty"`
			Roles     []string `json:"roles,omitempty"`
		}
	}) (*struct{ Body *security.User }, error) {
		p, err := requirePerm(ctx, "ar:users:create")
		if err != nil {
			return nil, err
		}
		created, err := s.sec.CreateUser(ctx, security.User{
			Username:  strings.TrimSpace(in.Body.Username),
			FirstName: in.Body.FirstName,
			LastName:  in.Body.LastName,
			Email:     in.Body.Email,
			Status:    in.Body.Status,
			Roles:     in.Body.Roles,
		}, in.Body.Password)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		s.sec.RecordAudit(ctx, p.Username, "", "security", "user-create", created.Username, "success", nil)
		return &struct{ Body *security.User }{Body: created}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "users-update",
		Method:      http.MethodPut,
		Path:        "/api/v1/security/users/{username}",
		Summary:     "Обновить данные и роли пользователя",
		Tags:        []string{"Security"},
	}, func(ctx context.Context, in *struct {
		Username string `path:"username"`
		Body     struct {
			FirstName string   `json:"first_name,omitempty"`
			LastName  string   `json:"last_name,omitempty"`
			Email     string   `json:"email,omitempty"`
			Status    string   `json:"status,omitempty"`
			Roles     []string `json:"roles,omitempty"`
		}
	}) (*struct{ Body *security.User }, error) {
		p, err := requirePerm(ctx, "ar:users:update")
		if err != nil {
			return nil, err
		}
		updated, err := s.sec.UpdateUser(ctx, in.Username, security.User{
			FirstName: in.Body.FirstName,
			LastName:  in.Body.LastName,
			Email:     in.Body.Email,
			Status:    in.Body.Status,
			Roles:     in.Body.Roles,
		})
		if err != nil {
			return nil, mapDomainErr(err)
		}
		s.sec.RecordAudit(ctx, p.Username, "", "security", "user-update", in.Username, "success", nil)
		return &struct{ Body *security.User }{Body: updated}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "users-delete",
		Method:      http.MethodDelete,
		Path:        "/api/v1/security/users/{username}",
		Summary:     "Удалить пользователя",
		Tags:        []string{"Security"},
	}, func(ctx context.Context, in *struct {
		Username string `path:"username"`
	}) (*struct{}, error) {
		p, err := requirePerm(ctx, "ar:users:delete")
		if err != nil {
			return nil, err
		}
		if err := s.sec.DeleteUser(ctx, in.Username); err != nil {
			return nil, mapDomainErr(err)
		}
		s.sec.RecordAudit(ctx, p.Username, "", "security", "user-delete", in.Username, "success", nil)
		return &struct{}{}, nil
	})

	// Roles
	huma.Register(api, huma.Operation{
		OperationID: "roles-list",
		Method:      http.MethodGet,
		Path:        "/api/v1/security/roles",
		Summary:     "Список ролей RBAC",
		Tags:        []string{"Security"},
	}, func(ctx context.Context, _ *struct{}) (*struct{ Body []security.Role }, error) {
		if _, err := requirePerm(ctx, "ar:roles:read"); err != nil {
			return nil, err
		}
		list, err := s.sec.ListRoles(ctx)
		if err != nil {
			return nil, huma.Error500InternalServerError(err.Error())
		}
		return &struct{ Body []security.Role }{Body: list}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "roles-create",
		Method:      http.MethodPost,
		Path:        "/api/v1/security/roles",
		Summary:     "Создать роль RBAC",
		Tags:        []string{"Security"},
	}, func(ctx context.Context, in *struct {
		Body struct {
			Name        string   `json:"name" required:"true"`
			Description string   `json:"description,omitempty"`
			Privileges  []string `json:"privileges,omitempty"`
			Roles       []string `json:"roles,omitempty"`
		}
	}) (*struct{ Body *security.Role }, error) {
		p, err := requirePerm(ctx, "ar:roles:create")
		if err != nil {
			return nil, err
		}
		out, err := s.sec.CreateOrUpdateRole(ctx, security.Role{
			Name:        strings.TrimSpace(in.Body.Name),
			Description: in.Body.Description,
			Privileges:  in.Body.Privileges,
			Roles:       in.Body.Roles,
		}, false)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		s.sec.RecordAudit(ctx, p.Username, "", "security", "role-create", out.Name, "success", nil)
		return &struct{ Body *security.Role }{Body: out}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "roles-update",
		Method:      http.MethodPut,
		Path:        "/api/v1/security/roles/{name}",
		Summary:     "Обновить роль RBAC",
		Tags:        []string{"Security"},
	}, func(ctx context.Context, in *struct {
		Name string `path:"name"`
		Body struct {
			Description string   `json:"description,omitempty"`
			Privileges  []string `json:"privileges,omitempty"`
			Roles       []string `json:"roles,omitempty"`
		}
	}) (*struct{ Body *security.Role }, error) {
		p, err := requirePerm(ctx, "ar:roles:update")
		if err != nil {
			return nil, err
		}
		out, err := s.sec.CreateOrUpdateRole(ctx, security.Role{
			Name:        in.Name,
			Description: in.Body.Description,
			Privileges:  in.Body.Privileges,
			Roles:       in.Body.Roles,
		}, true)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		s.sec.RecordAudit(ctx, p.Username, "", "security", "role-update", in.Name, "success", nil)
		s.bus.Publish("security.role_updated", map[string]any{"name": in.Name})
		return &struct{ Body *security.Role }{Body: out}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "roles-delete",
		Method:      http.MethodDelete,
		Path:        "/api/v1/security/roles/{name}",
		Summary:     "Удалить роль RBAC",
		Tags:        []string{"Security"},
	}, func(ctx context.Context, in *struct {
		Name string `path:"name"`
	}) (*struct{}, error) {
		p, err := requirePerm(ctx, "ar:roles:delete")
		if err != nil {
			return nil, err
		}
		if err := s.sec.DeleteRole(ctx, in.Name); err != nil {
			return nil, mapDomainErr(err)
		}
		s.sec.RecordAudit(ctx, p.Username, "", "security", "role-delete", in.Name, "success", nil)
		return &struct{}{}, nil
	})

	// Privileges
	huma.Register(api, huma.Operation{
		OperationID: "privileges-list",
		Method:      http.MethodGet,
		Path:        "/api/v1/security/privileges",
		Summary:     "Список привилегий RBAC",
		Tags:        []string{"Security"},
	}, func(ctx context.Context, _ *struct{}) (*struct{ Body []security.Privilege }, error) {
		if _, err := requirePerm(ctx, "ar:privileges:read"); err != nil {
			return nil, err
		}
		list, err := s.sec.ListPrivileges(ctx)
		if err != nil {
			return nil, huma.Error500InternalServerError(err.Error())
		}
		return &struct{ Body []security.Privilege }{Body: list}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "privileges-create",
		Method:      http.MethodPost,
		Path:        "/api/v1/security/privileges",
		Summary:     "Создать привилегию RBAC",
		Tags:        []string{"Security"},
	}, func(ctx context.Context, in *struct {
		Body struct {
			Name        string            `json:"name" required:"true"`
			Description string            `json:"description,omitempty"`
			Type        string            `json:"type" required:"true"`
			Properties  map[string]string `json:"properties,omitempty"`
		}
	}) (*struct{ Body *security.Privilege }, error) {
		p, err := requirePerm(ctx, "ar:privileges:create")
		if err != nil {
			return nil, err
		}
		out, err := s.sec.CreatePrivilege(ctx, security.Privilege{
			Name:        strings.TrimSpace(in.Body.Name),
			Description: in.Body.Description,
			Type:        in.Body.Type,
			Properties:  in.Body.Properties,
		})
		if err != nil {
			return nil, mapDomainErr(err)
		}
		s.sec.RecordAudit(ctx, p.Username, "", "security", "privilege-create", out.Name, "success", nil)
		return &struct{ Body *security.Privilege }{Body: out}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "privileges-delete",
		Method:      http.MethodDelete,
		Path:        "/api/v1/security/privileges/{name}",
		Summary:     "Удалить привилегию RBAC",
		Tags:        []string{"Security"},
	}, func(ctx context.Context, in *struct {
		Name string `path:"name"`
	}) (*struct{}, error) {
		p, err := requirePerm(ctx, "ar:privileges:delete")
		if err != nil {
			return nil, err
		}
		if err := s.sec.DeletePrivilege(ctx, in.Name); err != nil {
			return nil, mapDomainErr(err)
		}
		s.sec.RecordAudit(ctx, p.Username, "", "security", "privilege-delete", in.Name, "success", nil)
		return &struct{}{}, nil
	})

	// Personal Access Tokens
	huma.Register(api, huma.Operation{
		OperationID: "tokens-list",
		Method:      http.MethodGet,
		Path:        "/api/v1/security/tokens",
		Summary:     "Список Personal Access Tokens текущего пользователя",
		Tags:        []string{"Security"},
	}, func(ctx context.Context, _ *struct{}) (*struct{ Body []security.APIToken }, error) {
		p, err := requireAuth(ctx)
		if err != nil {
			return nil, err
		}
		list, err := s.sec.ListTokens(ctx, p.UserID)
		if err != nil {
			return nil, huma.Error500InternalServerError(err.Error())
		}
		return &struct{ Body []security.APIToken }{Body: list}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "tokens-create",
		Method:      http.MethodPost,
		Path:        "/api/v1/security/tokens",
		Summary:     "Выпустить новый Personal Access Token (секрет возвращается однократно)",
		Tags:        []string{"Security"},
	}, func(ctx context.Context, in *struct {
		Body struct {
			Name          string   `json:"name" required:"true"`
			Scopes        []string `json:"scopes,omitempty"`
			ExpiresInDays int      `json:"expires_in_days,omitempty"`
		}
	}) (*struct {
		Body struct {
			Token *security.APIToken `json:"token"`
			Plain string             `json:"plain_token"`
		}
	}, error) {
		p, err := requireAuth(ctx)
		if err != nil {
			return nil, err
		}
		var exp *time.Time
		if in.Body.ExpiresInDays > 0 {
			t := time.Now().UTC().Add(time.Duration(in.Body.ExpiresInDays) * 24 * time.Hour)
			exp = &t
		}
		tok, plain, err := s.sec.CreateToken(ctx, p.UserID, strings.TrimSpace(in.Body.Name), in.Body.Scopes, exp)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		s.sec.RecordAudit(ctx, p.Username, "", "security", "pat-create", tok.Name, "success", nil)
		out := &struct {
			Body struct {
				Token *security.APIToken `json:"token"`
				Plain string             `json:"plain_token"`
			}
		}{}
		out.Body.Token = tok
		out.Body.Plain = plain
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "tokens-delete",
		Method:      http.MethodDelete,
		Path:        "/api/v1/security/tokens/{id}",
		Summary:     "Отозвать Personal Access Token",
		Tags:        []string{"Security"},
	}, func(ctx context.Context, in *struct {
		ID string `path:"id"`
	}) (*struct{}, error) {
		p, err := requireAuth(ctx)
		if err != nil {
			return nil, err
		}
		if err := s.sec.DeleteToken(ctx, p.UserID, in.ID); err != nil {
			return nil, mapDomainErr(err)
		}
		s.sec.RecordAudit(ctx, p.Username, "", "security", "pat-delete", in.ID, "success", nil)
		return &struct{}{}, nil
	})

	// Anonymous access settings
	huma.Register(api, huma.Operation{
		OperationID: "anonymous-get",
		Method:      http.MethodGet,
		Path:        "/api/v1/security/anonymous",
		Summary:     "Получить настройки анонимного доступа",
		Tags:        []string{"Security"},
	}, func(ctx context.Context, _ *struct{}) (*struct{ Body *security.AnonymousSettings }, error) {
		if _, err := requirePerm(ctx, "ar:settings:read"); err != nil {
			return nil, err
		}
		st, err := s.sec.GetAnonymousSettings(ctx)
		if err != nil {
			return nil, huma.Error500InternalServerError(err.Error())
		}
		return &struct{ Body *security.AnonymousSettings }{Body: st}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "anonymous-update",
		Method:      http.MethodPut,
		Path:        "/api/v1/security/anonymous",
		Summary:     "Обновить настройки анонимного доступа",
		Tags:        []string{"Security"},
	}, func(ctx context.Context, in *struct {
		Body security.AnonymousSettings
	}) (*struct{ Body *security.AnonymousSettings }, error) {
		p, err := requirePerm(ctx, "ar:settings:update")
		if err != nil {
			return nil, err
		}
		st, err := s.sec.SetAnonymousSettings(ctx, in.Body)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		s.sec.RecordAudit(ctx, p.Username, "", "security", "anonymous-update", "anonymous", "success", map[string]any{"enabled": st.Enabled})
		s.bus.Publish("settings.anonymous", st)
		return &struct{ Body *security.AnonymousSettings }{Body: st}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "anonymous-repositories-get",
		Method:      http.MethodGet,
		Path:        "/api/v1/security/anonymous/repositories",
		Summary:     "Список репозиториев, открытых для анонимного просмотра",
		Tags:        []string{"Security"},
	}, func(ctx context.Context, _ *struct{}) (*struct {
		Body struct {
			Repositories []string `json:"repositories"`
		}
	}, error) {
		if _, err := requirePerm(ctx, "ar:settings:read"); err != nil {
			return nil, err
		}
		var grants []security.AnonymousRepoGrant
		if s.repoRT != nil {
			for _, repo := range s.repoRT.Manager.List() {
				grants = append(grants, security.AnonymousRepoGrant{Name: repo.Name, Format: repo.Format})
			}
		}
		allowed, err := s.sec.GetAnonymousRepositoryNames(ctx, grants)
		if err != nil {
			return nil, huma.Error500InternalServerError(err.Error())
		}
		out := &struct {
			Body struct {
				Repositories []string `json:"repositories"`
			}
		}{}
		out.Body.Repositories = allowed
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "anonymous-repositories-set",
		Method:      http.MethodPut,
		Path:        "/api/v1/security/anonymous/repositories",
		Summary:     "Задать список репозиториев, доступных анонимным пользователям на просмотр",
		Tags:        []string{"Security"},
	}, func(ctx context.Context, in *struct {
		Body struct {
			Repositories []string `json:"repositories"`
		}
	}) (*struct {
		Body struct {
			Repositories []string `json:"repositories"`
		}
	}, error) {
		p, err := requirePerm(ctx, "ar:settings:update")
		if err != nil {
			return nil, err
		}
		grants := make([]security.AnonymousRepoGrant, 0, len(in.Body.Repositories))
		names := make([]string, 0, len(in.Body.Repositories))
		seen := make(map[string]struct{}, len(in.Body.Repositories))
		if s.repoRT != nil {
			for _, rawName := range in.Body.Repositories {
				name := strings.TrimSpace(rawName)
				if name == "" {
					continue
				}
				if _, dup := seen[name]; dup {
					continue
				}
				repo, err := s.repoRT.Manager.Get(name)
				if err != nil {
					return nil, mapDomainErr(err)
				}
				seen[name] = struct{}{}
				grants = append(grants, security.AnonymousRepoGrant{Name: repo.Name, Format: repo.Format})
				names = append(names, repo.Name)
			}
		}
		if err := s.sec.SetAnonymousRepositories(ctx, grants); err != nil {
			return nil, mapDomainErr(err)
		}
		s.sec.RecordAudit(ctx, p.Username, "", "security", "anonymous-repos-update", "anonymous", "success", map[string]any{"repositories": names})
		s.bus.Publish("settings.anonymous", map[string]any{"repositories": names})
		out := &struct {
			Body struct {
				Repositories []string `json:"repositories"`
			}
		}{}
		out.Body.Repositories = names
		return out, nil
	})
}

// --- System Routes ---

func (s *Server) registerSystemRoutes(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "system-read-only-get",
		Method:      http.MethodGet,
		Path:        "/api/v1/system/read-only",
		Summary:     "Статус режима обслуживания системы",
		Tags:        []string{"System"},
	}, func(ctx context.Context, _ *struct{}) (*struct {
		Body struct {
			Frozen bool `json:"frozen"`
		}
	}, error) {
		if _, err := requirePerm(ctx, "ar:settings:read"); err != nil {
			return nil, err
		}
		out := &struct {
			Body struct {
				Frozen bool `json:"frozen"`
			}
		}{}
		out.Body.Frozen = s.db.Freeze.IsFrozen()
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "system-read-only-set",
		Method:      http.MethodPut,
		Path:        "/api/v1/system/read-only",
		Summary:     "Включить или отключить режим обслуживания системы",
		Tags:        []string{"System"},
	}, func(ctx context.Context, in *struct {
		Body struct {
			Frozen bool   `json:"frozen"`
			Reason string `json:"reason,omitempty"`
		}
	}) (*struct {
		Body struct {
			Frozen bool `json:"frozen"`
		}
	}, error) {
		p, err := requirePerm(ctx, "ar:*")
		if err != nil {
			return nil, err
		}
		if err := s.sec.SetReadOnlyFrozen(ctx, in.Body.Frozen, in.Body.Reason); err != nil {
			return nil, huma.Error500InternalServerError(err.Error())
		}
		s.sec.RecordAudit(ctx, p.Username, "", "system", "read-only", "freeze", "success", map[string]any{"frozen": in.Body.Frozen, "reason": in.Body.Reason})
		s.bus.Publish("system.read_only", map[string]any{"frozen": in.Body.Frozen, "reason": in.Body.Reason})
		out := &struct {
			Body struct {
				Frozen bool `json:"frozen"`
			}
		}{}
		out.Body.Frozen = in.Body.Frozen
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "system-info",
		Method:      http.MethodGet,
		Path:        "/api/v1/system/info",
		Summary:     "Системная информация о сервере Artifact Registry",
		Tags:        []string{"System"},
	}, func(ctx context.Context, _ *struct{}) (*struct {
		Body map[string]any
	}, error) {
		if _, err := requirePerm(ctx, "ar:settings:read"); err != nil {
			return nil, err
		}
		var ms runtime.MemStats
		runtime.ReadMemStats(&ms)
		return &struct{ Body map[string]any }{
			Body: map[string]any{
				"version":     AppVersion,
				"go_version":  runtime.Version(),
				"os":          runtime.GOOS,
				"arch":        runtime.GOARCH,
				"cpus":        runtime.NumCPU(),
				"goroutines":  runtime.NumGoroutine(),
				"heap_alloc":  ms.HeapAlloc,
				"started_at":  s.startedAt,
				"uptime_sec":  int64(time.Since(s.startedAt).Seconds()),
				"frozen":      s.db.Freeze.IsFrozen(),
				"storage_v1":  "file",
				"database":    "postgresql",
			},
		}, nil
	})
}

func (s *Server) metricsAccessMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.cfg != nil && s.cfg.Server.MetricsPublic {
			next.ServeHTTP(w, r)
			return
		}
		peer := net.ParseIP(peerIP(r))
		cli := net.ParseIP(clientIP(r))
		hasForwardHeaders := r.Header.Get("X-Forwarded-For") != "" || r.Header.Get("X-Real-IP") != ""
		if !hasForwardHeaders && peer != nil && peer.IsLoopback() && cli != nil && cli.IsLoopback() {
			next.ServeHTTP(w, r)
			return
		}
		p := PrincipalFromContext(r.Context())
		if p != nil && !p.Anonymous {
			if p.HasPermission("ar:settings:read") {
				next.ServeHTTP(w, r)
				return
			}
			http.Error(w, "недостаточно прав: требуется ar:settings:read", http.StatusForbidden)
			return
		}
		http.Error(w, "доступ к /metrics ограничен (loopback или ar:settings:read)", http.StatusUnauthorized)
	})
}

func normalizeAndValidateSoftQuota(q *blobstore.SoftQuotaConfig) error {
	if q == nil {
		return nil
	}
	q.Type = strings.TrimSpace(q.Type)
	switch q.Type {
	case "":
		q.Limit = 0
		return nil
	case "spaceUsedQuota", "spaceRemainingQuota":
		if q.Limit <= 0 {
			return fmt.Errorf("лимит мягкой квоты должен быть больше 0 байт")
		}
		return nil
	default:
		return fmt.Errorf("неизвестный тип мягкой квоты %q (ожидается spaceUsedQuota или spaceRemainingQuota)", q.Type)
	}
}
