package httptransport

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"artifact-registry/internal/domain"
	"artifact-registry/internal/infrastructure/database"
	"artifact-registry/internal/security/audit"
	"artifact-registry/internal/security/auth"
	"artifact-registry/internal/security/gpg"
	"artifact-registry/internal/security/rbac"
	"artifact-registry/internal/transport/http/middleware"

	"github.com/google/uuid"
)

// Router связывает HTTP-маршруты с движком и подсистемами безопасности.
type Router struct {
	mux          *http.ServeMux
	db           *database.PostgresDB
	engine       *domain.RepositoryEngine
	gc           *domain.GarbageCollector
	gpgSigner    *gpg.Signer
	enforcer     *rbac.Enforcer
	auditLog     *audit.Logger
	webUIHandler http.Handler
	ociHandler   http.Handler
	npmHandler   http.Handler
	pypiHandler  http.Handler
	nugetHandler http.Handler
	helmHandler  http.Handler
	mavenHandler http.Handler
	aptHandler   http.Handler
	rpmHandler   http.Handler
}

// NewRouter создает и настраивает HTTP-маршрутизатор со всеми подключенными модулями форматов и Web UI.
func NewRouter(
	db *database.PostgresDB,
	engine *domain.RepositoryEngine,
	gc *domain.GarbageCollector,
	gpgSigner *gpg.Signer,
	enforcer *rbac.Enforcer,
	auditLog *audit.Logger,
	webUIHandler http.Handler,
	ociHandler http.Handler,
	npmHandler http.Handler,
	pypiHandler http.Handler,
	nugetHandler http.Handler,
	helmHandler http.Handler,
	mavenHandler http.Handler,
	aptHandler http.Handler,
	rpmHandler http.Handler,
) http.Handler {
	r := &Router{
		mux:          http.NewServeMux(),
		db:           db,
		engine:       engine,
		gc:           gc,
		gpgSigner:    gpgSigner,
		enforcer:     enforcer,
		auditLog:     auditLog,
		webUIHandler: webUIHandler,
		ociHandler:   ociHandler,
		npmHandler:   npmHandler,
		pypiHandler:  pypiHandler,
		nugetHandler: nugetHandler,
		helmHandler:  helmHandler,
		mavenHandler: mavenHandler,
		aptHandler:   aptHandler,
		rpmHandler:   rpmHandler,
	}

	r.registerRoutes()
	return middleware.AuthMiddleware(db)(r.groupDispatcherMiddleware(r.mux))
}

func (r *Router) registerRoutes() {
	// Встроенный Web UI
	if r.webUIHandler != nil {
		r.mux.Handle("GET /{$}", r.webUIHandler)
		r.mux.Handle("GET /ui/", r.webUIHandler)
	}

	// Системные эндпоинты и безопасность
	r.mux.HandleFunc("GET /api/v1/health", r.handleHealth)
	r.mux.HandleFunc("GET /api/v1/auth/me", r.handleMe)
	r.mux.HandleFunc("POST /api/v1/auth/change-password", r.handleChangePassword)
	r.mux.HandleFunc("POST /api/v1/auth/tokens", r.handleCreateToken)

	// Управление пользователями и просмотр аудита
	r.mux.HandleFunc("GET /api/v1/users", r.handleListUsers)
	r.mux.HandleFunc("POST /api/v1/users", r.handleCreateUser)
	r.mux.HandleFunc("GET /api/v1/audit", r.handleListAudit)

	// Управление сборщиком мусора и GPG-ключом
	r.mux.HandleFunc("GET /api/v1/system/gc", r.handleGetGCStatus)
	r.mux.HandleFunc("POST /api/v1/system/gc", r.handleRunGC)
	r.mux.HandleFunc("GET /api/v1/system/gpg-key", r.handleGetSystemGPGKey)

	// Управление репозиториями, артефактами и виртуальными группами
	r.mux.HandleFunc("GET /api/v1/repositories", r.handleListRepositories)
	r.mux.HandleFunc("POST /api/v1/repositories", r.handleCreateRepository)
	r.mux.HandleFunc("GET /api/v1/repositories/{repoKey}/artifacts", r.handleListRepositoryArtifacts)
	r.mux.HandleFunc("PUT /api/v1/repositories/{repoKey}/members", r.handleUpdateGroupMembers)

	// Подключаемые модули форматов
	if r.ociHandler != nil {
		r.mux.Handle("/v2/", r.ociHandler)
		r.mux.Handle("/v2", r.ociHandler)
	}
	if r.npmHandler != nil {
		r.mux.Handle("/npm/", r.npmHandler)
	}
	if r.pypiHandler != nil {
		r.mux.Handle("/pypi/", r.pypiHandler)
	}
	if r.nugetHandler != nil {
		r.mux.Handle("/nuget/", r.nugetHandler)
	}
	if r.helmHandler != nil {
		r.mux.Handle("/helm/", r.helmHandler)
	}
	if r.mavenHandler != nil {
		r.mux.Handle("/maven/", r.mavenHandler)
	}
	if r.aptHandler != nil {
		r.mux.Handle("/apt/", r.aptHandler)
	}
	if r.rpmHandler != nil {
		r.mux.Handle("/rpm/", r.rpmHandler)
	}

	// Базовый унифицированный транспорт для артефактов (Raw / проверка RBAC и Immutability)
	r.mux.HandleFunc("GET /repository/{repoKey}/{path...}", r.handleDownloadArtifact)
	r.mux.HandleFunc("PUT /repository/{repoKey}/{path...}", r.handleUploadArtifact)
}

func (r *Router) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (r *Router) handleMe(w http.ResponseWriter, req *http.Request) {
	actor := middleware.GetActor(req.Context())
	if actor.IsAnonymous {
		http.Error(w, "требуется аутентификация", http.StatusUnauthorized)
		return
	}
	writeJSON(w, http.StatusOK, actor)
}

func (r *Router) handleGetSystemGPGKey(w http.ResponseWriter, req *http.Request) {
	actor := middleware.GetActor(req.Context())
	if err := r.enforcer.Authorize(actor, rbac.PermRead, nil); err != nil {
		handleSecurityError(w, err)
		return
	}
	if r.gpgSigner == nil {
		http.Error(w, "GPG-подписант не инициализирован", http.StatusServiceUnavailable)
		return
	}
	pubKey := r.gpgSigner.PublicKeyArmored()
	w.Header().Set("Content-Type", "application/pgp-keys; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(pubKey))
}

func (r *Router) handleListUsers(w http.ResponseWriter, req *http.Request) {
	actor := middleware.GetActor(req.Context())
	if err := r.enforcer.Authorize(actor, rbac.PermAdmin, nil); err != nil {
		handleSecurityError(w, err)
		return
	}
	users, err := r.db.ListUsers(req.Context())
	if err != nil {
		http.Error(w, "ошибка получения списка пользователей", http.StatusInternalServerError)
		return
	}
	if users == nil {
		users = []domain.User{}
	}
	writeJSON(w, http.StatusOK, users)
}

type createUserRequest struct {
	Username string      `json:"username"`
	Email    string      `json:"email"`
	Password string      `json:"password"`
	Role     domain.Role `json:"role"`
}

func (r *Router) handleCreateUser(w http.ResponseWriter, req *http.Request) {
	actor := middleware.GetActor(req.Context())
	if err := r.enforcer.Authorize(actor, rbac.PermAdmin, nil); err != nil {
		handleSecurityError(w, err)
		return
	}

	var body createUserRequest
	if err := json.NewDecoder(req.Body).Decode(&body); err != nil || body.Username == "" || len(body.Password) < 10 {
		http.Error(w, "укажите логин и пароль длиной не менее 10 символов", http.StatusBadRequest)
		return
	}
	if body.Role == "" {
		body.Role = domain.RoleReader
	}

	hash, err := auth.HashPassword(body.Password)
	if err != nil {
		http.Error(w, "ошибка хэширования пароля", http.StatusInternalServerError)
		return
	}

	user := &domain.User{
		Username:           body.Username,
		PasswordHash:       hash,
		Email:              body.Email,
		Role:               body.Role,
		IsActive:           true,
		MustChangePassword: false,
	}
	if err := r.db.CreateUser(req.Context(), user); err != nil {
		http.Error(w, fmt.Sprintf("ошибка создания пользователя: %v", err), http.StatusConflict)
		return
	}
	user.PasswordHash = ""
	writeJSON(w, http.StatusCreated, user)
}

func (r *Router) handleListAudit(w http.ResponseWriter, req *http.Request) {
	actor := middleware.GetActor(req.Context())
	if err := r.enforcer.Authorize(actor, rbac.PermAdmin, nil); err != nil {
		handleSecurityError(w, err)
		return
	}
	repoFilter := req.URL.Query().Get("repo")
	actorFilter := req.URL.Query().Get("actor")
	events, err := r.db.ListAuditLogs(req.Context(), repoFilter, actorFilter, 100)
	if err != nil {
		http.Error(w, "ошибка чтения журнала аудита", http.StatusInternalServerError)
		return
	}
	if events == nil {
		events = []domain.AuditEvent{}
	}
	writeJSON(w, http.StatusOK, events)
}

func (r *Router) handleListRepositoryArtifacts(w http.ResponseWriter, req *http.Request) {
	repoKey := req.PathValue("repoKey")
	repo, err := r.db.GetRepositoryByKey(req.Context(), repoKey)
	if err != nil {
		if errors.Is(err, domain.ErrRepositoryNotFound) {
			http.Error(w, "репозиторий не найден", http.StatusNotFound)
			return
		}
		http.Error(w, "ошибка поиска репозитория", http.StatusInternalServerError)
		return
	}

	actor := middleware.GetActor(req.Context())
	if err := r.enforcer.Authorize(actor, rbac.PermRead, repo); err != nil {
		handleSecurityError(w, err)
		return
	}

	items, err := r.db.ListRepositoryArtifacts(req.Context(), repo.ID, 200)
	if err != nil {
		http.Error(w, "ошибка получения списка артефактов", http.StatusInternalServerError)
		return
	}
	if items == nil {
		items = []database.RepositoryArtifactItem{}
	}
	writeJSON(w, http.StatusOK, items)
}

type runGCRequest struct {
	DryRun             bool `json:"dry_run"`
	GracePeriodSeconds *int `json:"grace_period_seconds,omitempty"`
}

func (r *Router) handleGetGCStatus(w http.ResponseWriter, req *http.Request) {
	actor := middleware.GetActor(req.Context())
	if err := r.enforcer.Authorize(actor, rbac.PermAdmin, nil); err != nil {
		handleSecurityError(w, err)
		return
	}
	if r.gc == nil {
		http.Error(w, "сборщик мусора не инициализирован", http.StatusServiceUnavailable)
		return
	}

	last := r.gc.LastResult()
	if last == nil {
		writeJSON(w, http.StatusOK, map[string]any{"status": "never_run"})
		return
	}
	writeJSON(w, http.StatusOK, last)
}

func (r *Router) handleRunGC(w http.ResponseWriter, req *http.Request) {
	actor := middleware.GetActor(req.Context())
	if err := r.enforcer.Authorize(actor, rbac.PermAdmin, nil); err != nil {
		handleSecurityError(w, err)
		return
	}
	if r.gc == nil {
		http.Error(w, "сборщик мусора не инициализирован", http.StatusServiceUnavailable)
		return
	}

	var body runGCRequest
	if req.Body != nil {
		_ = json.NewDecoder(req.Body).Decode(&body)
	}

	var res *domain.GCResult
	var err error
	if body.GracePeriodSeconds != nil && *body.GracePeriodSeconds >= 0 {
		res, err = r.gc.Run(req.Context(), body.DryRun, time.Duration(*body.GracePeriodSeconds)*time.Second)
	} else {
		res, err = r.gc.Run(req.Context(), body.DryRun)
	}

	if err != nil {
		if errors.Is(err, domain.ErrGCAlreadyRunning) {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		http.Error(w, fmt.Sprintf("ошибка сборки мусора: %v", err), http.StatusInternalServerError)
		return
	}

	r.auditLog.Log(domain.AuditEvent{
		ActorID:       actor.UserID,
		ActorUsername: actor.Username,
		Action:        domain.AuditActionDelete,
		Path:          fmt.Sprintf("/api/v1/system/gc (dry_run=%v, deleted=%d)", body.DryRun, res.DeletedBlobs),
		ClientIP:      extractIP(req),
		UserAgent:     req.UserAgent(),
	})

	writeJSON(w, http.StatusOK, res)
}

type changePasswordRequest struct {
	NewPassword string `json:"new_password"`
}

func (r *Router) handleChangePassword(w http.ResponseWriter, req *http.Request) {
	actor := middleware.GetActor(req.Context())
	if actor.IsAnonymous || actor.UserID == nil {
		http.Error(w, "требуется аутентификация", http.StatusUnauthorized)
		return
	}

	var body changePasswordRequest
	if err := json.NewDecoder(req.Body).Decode(&body); err != nil || len(body.NewPassword) < 10 {
		http.Error(w, "новый пароль должен содержать минимум 10 символов", http.StatusBadRequest)
		return
	}

	hash, err := auth.HashPassword(body.NewPassword)
	if err != nil {
		http.Error(w, "ошибка хэширования пароля", http.StatusInternalServerError)
		return
	}

	if err := r.db.UpdateUserPassword(req.Context(), *actor.UserID, hash); err != nil {
		http.Error(w, "ошибка обновления пароля", http.StatusInternalServerError)
		return
	}

	r.auditLog.Log(domain.AuditEvent{
		ActorID:       actor.UserID,
		ActorUsername: actor.Username,
		Action:        domain.AuditActionLogin,
		Path:          "/api/v1/auth/change-password",
		ClientIP:      extractIP(req),
		UserAgent:     req.UserAgent(),
	})

	writeJSON(w, http.StatusOK, map[string]string{"message": "пароль успешно обновлен"})
}

type createTokenRequest struct {
	Name string      `json:"name"`
	Role domain.Role `json:"role"`
}

func (r *Router) handleCreateToken(w http.ResponseWriter, req *http.Request) {
	actor := middleware.GetActor(req.Context())
	if err := r.enforcer.Authorize(actor, rbac.PermWrite, nil); err != nil {
		handleSecurityError(w, err)
		return
	}
	if actor.UserID == nil {
		http.Error(w, "требуется аутентификация", http.StatusUnauthorized)
		return
	}

	var body createTokenRequest
	if err := json.NewDecoder(req.Body).Decode(&body); err != nil || body.Name == "" {
		http.Error(w, "некорректные параметры запроса", http.StatusBadRequest)
		return
	}

	targetRole := body.Role
	if targetRole == "" || actor.Role != domain.RoleAdmin {
		targetRole = actor.Role
	}

	plainToken, tokenHash, err := auth.GenerateAPIToken()
	if err != nil {
		http.Error(w, "ошибка генерации токена", http.StatusInternalServerError)
		return
	}

	tokenRecord := &domain.Token{
		ID:        uuid.New(),
		UserID:    *actor.UserID,
		Name:      body.Name,
		TokenHash: tokenHash,
		Role:      targetRole,
	}

	if err := r.db.CreateToken(req.Context(), tokenRecord); err != nil {
		http.Error(w, "ошибка сохранения токена", http.StatusInternalServerError)
		return
	}

	writeJSON(w, http.StatusCreated, map[string]any{
		"id":    tokenRecord.ID,
		"name":  tokenRecord.Name,
		"role":  tokenRecord.Role,
		"token": plainToken,
	})
}

func (r *Router) handleListRepositories(w http.ResponseWriter, req *http.Request) {
	actor := middleware.GetActor(req.Context())
	if err := r.enforcer.Authorize(actor, rbac.PermRead, nil); err != nil {
		handleSecurityError(w, err)
		return
	}

	repos, err := r.db.ListRepositories(req.Context())
	if err != nil {
		http.Error(w, "ошибка получения списка репозиториев", http.StatusInternalServerError)
		return
	}
	if repos == nil {
		repos = []domain.Repository{}
	}

	writeJSON(w, http.StatusOK, repos)
}

func (r *Router) handleCreateRepository(w http.ResponseWriter, req *http.Request) {
	actor := middleware.GetActor(req.Context())
	if err := r.enforcer.Authorize(actor, rbac.PermAdmin, nil); err != nil {
		handleSecurityError(w, err)
		return
	}

	var repo domain.Repository
	if err := json.NewDecoder(req.Body).Decode(&repo); err != nil || repo.Key == "" || repo.Format == "" {
		http.Error(w, "некорректная конфигурация репозитория", http.StatusBadRequest)
		return
	}
	if repo.Type == "" {
		repo.Type = domain.RepoTypeHosted
	}

	if repo.Type == domain.RepoTypeGroup {
		if err := r.validateGroupMembers(req.Context(), repo.Key, repo.Format, repo.GroupMemberKeys); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}

	if err := r.db.CreateRepository(req.Context(), &repo); err != nil {
		http.Error(w, fmt.Sprintf("ошибка создания репозитория: %v", err), http.StatusConflict)
		return
	}

	writeJSON(w, http.StatusCreated, repo)
}

type updateGroupMembersRequest struct {
	GroupMemberKeys []string `json:"group_member_keys"`
}

func (r *Router) handleUpdateGroupMembers(w http.ResponseWriter, req *http.Request) {
	actor := middleware.GetActor(req.Context())
	if err := r.enforcer.Authorize(actor, rbac.PermAdmin, nil); err != nil {
		handleSecurityError(w, err)
		return
	}

	repoKey := req.PathValue("repoKey")
	repo, err := r.db.GetRepositoryByKey(req.Context(), repoKey)
	if err != nil {
		if errors.Is(err, domain.ErrRepositoryNotFound) {
			http.Error(w, "репозиторий не найден", http.StatusNotFound)
			return
		}
		http.Error(w, "ошибка поиска репозитория", http.StatusInternalServerError)
		return
	}

	if repo.Type != domain.RepoTypeGroup {
		http.Error(w, "обновление участников применимо только к репозиториям типа group", http.StatusBadRequest)
		return
	}

	var body updateGroupMembersRequest
	if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
		http.Error(w, "некорректное тело запроса", http.StatusBadRequest)
		return
	}

	if err := r.validateGroupMembers(req.Context(), repo.Key, repo.Format, body.GroupMemberKeys); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	if err := r.db.UpdateRepositoryGroupMembers(req.Context(), repo.Key, body.GroupMemberKeys); err != nil {
		http.Error(w, fmt.Sprintf("ошибка обновления состава группы: %v", err), http.StatusInternalServerError)
		return
	}

	repo.GroupMemberKeys = body.GroupMemberKeys
	writeJSON(w, http.StatusOK, repo)
}

func (r *Router) validateGroupMembers(ctx context.Context, groupKey, groupFormat string, memberKeys []string) error {
	visited := map[string]bool{groupKey: true}

	var check func(keys []string) error
	check = func(keys []string) error {
		for _, mk := range keys {
			if mk == groupKey {
				return fmt.Errorf("обнаружена циклическая зависимость в группе %s", groupKey)
			}
			mRepo, err := r.db.GetRepositoryByKey(ctx, mk)
			if err != nil {
				return fmt.Errorf("участник группы '%s' не найден", mk)
			}
			if mRepo.Format != groupFormat {
				return fmt.Errorf("формат участника '%s' (%s) не совпадает с форматом группы (%s)", mk, mRepo.Format, groupFormat)
			}
			if mRepo.Type == domain.RepoTypeGroup {
				if visited[mk] {
					return fmt.Errorf("обнаружен цикл через вложенную группу '%s'", mk)
				}
				visited[mk] = true
				if err := check(mRepo.GroupMemberKeys); err != nil {
					return err
				}
			}
		}
		return nil
	}

	return check(memberKeys)
}

func (r *Router) handleUploadArtifact(w http.ResponseWriter, req *http.Request) {
	repoKey := req.PathValue("repoKey")
	artPath := req.PathValue("path")

	repo, err := r.db.GetRepositoryByKey(req.Context(), repoKey)
	if err != nil {
		if errors.Is(err, domain.ErrRepositoryNotFound) {
			http.Error(w, "репозиторий не найден", http.StatusNotFound)
			return
		}
		http.Error(w, "внутренняя ошибка сервера", http.StatusInternalServerError)
		return
	}

	actor := middleware.GetActor(req.Context())
	if err := r.enforcer.Authorize(actor, rbac.PermWrite, repo); err != nil {
		handleSecurityError(w, err)
		return
	}

	expectedSHA256 := req.Header.Get("X-Checksum-Sha256")
	art, err := r.engine.UploadArtifact(req.Context(), repoKey, artPath, req.Body, expectedSHA256)
	if err != nil {
		if errors.Is(err, domain.ErrArtifactAlreadyExists) {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	r.auditLog.Log(domain.AuditEvent{
		ActorID:        actor.UserID,
		ActorUsername:  actor.Username,
		Action:         domain.AuditActionUpload,
		RepositoryKey:  repoKey,
		ArtifactSHA256: art.SHA256,
		Path:           artPath,
		ClientIP:       extractIP(req),
		UserAgent:      req.UserAgent(),
	})

	writeJSON(w, http.StatusCreated, art)
}

func (r *Router) handleDownloadArtifact(w http.ResponseWriter, req *http.Request) {
	repoKey := req.PathValue("repoKey")
	artPath := req.PathValue("path")

	repo, err := r.db.GetRepositoryByKey(req.Context(), repoKey)
	if err != nil {
		if errors.Is(err, domain.ErrRepositoryNotFound) {
			http.Error(w, "репозиторий не найден", http.StatusNotFound)
			return
		}
		http.Error(w, "внутренняя ошибка сервера", http.StatusInternalServerError)
		return
	}

	actor := middleware.GetActor(req.Context())
	if err := r.enforcer.Authorize(actor, rbac.PermRead, repo); err != nil {
		handleSecurityError(w, err)
		return
	}

	stream, art, err := r.engine.DownloadArtifact(req.Context(), repoKey, artPath)
	if err != nil && errors.Is(err, domain.ErrArtifactNotFound) && repo.Type == domain.RepoTypeProxy && repo.UpstreamURL != "" {
		baseURL, parseErr := url.Parse(strings.TrimRight(repo.UpstreamURL, "/"))
		if parseErr != nil || (baseURL.Scheme != "http" && baseURL.Scheme != "https") {
			http.Error(w, "некорректный upstream URL", http.StatusBadGateway)
			return
		}
		joinedPath, joinErr := url.JoinPath(baseURL.Path, strings.Split(artPath, "/")...)
		if joinErr != nil {
			http.Error(w, "некорректный путь артефакта", http.StatusBadRequest)
			return
		}
		baseURL.Path = joinedPath

		upReq, reqErr := http.NewRequestWithContext(req.Context(), http.MethodGet, baseURL.String(), nil) // #nosec G107 G704 -- Базовый URL задан администратором, путь прошел нормализацию
		if reqErr != nil {
			http.Error(w, "ошибка формирования upstream-запроса", http.StatusInternalServerError)
			return
		}

		upClient := &http.Client{Timeout: 5 * time.Minute}
		upResp, doErr := upClient.Do(upReq) // #nosec G107 G704 -- Сквозное кэширование артефакта из upstream-репозитория
		if doErr != nil {
			http.Error(w, "upstream-репозиторий недоступен", http.StatusBadGateway)
			return
		}
		defer func() { _ = upResp.Body.Close() }()

		if upResp.StatusCode == http.StatusNotFound {
			http.Error(w, "артефакт не найден", http.StatusNotFound)
			return
		}
		if upResp.StatusCode != http.StatusOK {
			http.Error(w, fmt.Sprintf("upstream вернул статус %d", upResp.StatusCode), http.StatusBadGateway)
			return
		}

		if _, upErr := r.engine.UploadArtifact(req.Context(), repoKey, artPath, upResp.Body, ""); upErr != nil {
			http.Error(w, "ошибка кэширования артефакта из upstream", http.StatusInternalServerError)
			return
		}

		stream, art, err = r.engine.DownloadArtifact(req.Context(), repoKey, artPath)
	}

	if err != nil {
		if errors.Is(err, domain.ErrArtifactNotFound) {
			http.Error(w, "артефакт не найден", http.StatusNotFound)
			return
		}
		http.Error(w, "внутренняя ошибка сервера", http.StatusInternalServerError)
		return
	}
	defer func() { _ = stream.Close() }()

	r.auditLog.Log(domain.AuditEvent{
		ActorID:        actor.UserID,
		ActorUsername:  actor.Username,
		Action:         domain.AuditActionDownload,
		RepositoryKey:  repoKey,
		ArtifactSHA256: art.SHA256,
		Path:           artPath,
		ClientIP:       extractIP(req),
		UserAgent:      req.UserAgent(),
	})

	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.FormatInt(art.SizeBytes, 10))
	w.Header().Set("X-Checksum-Sha256", art.SHA256)
	w.Header().Set("ETag", fmt.Sprintf(`"%s"`, art.SHA256))
	w.WriteHeader(http.StatusOK)

	_, _ = io.Copy(w, stream)
}

func handleSecurityError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, domain.ErrUnauthorized):
		w.Header().Set("WWW-Authenticate", `Basic realm="Artifact Registry"`)
		http.Error(w, err.Error(), http.StatusUnauthorized)
	case errors.Is(err, domain.ErrPasswordChangeReq):
		http.Error(w, err.Error(), http.StatusForbidden)
	case errors.Is(err, domain.ErrForbidden):
		http.Error(w, err.Error(), http.StatusForbidden)
	default:
		http.Error(w, "доступ запрещен", http.StatusForbidden)
	}
}

func writeJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

func extractIP(req *http.Request) string {
	host, _, err := net.SplitHostPort(req.RemoteAddr)
	if err != nil {
		return req.RemoteAddr
	}
	return host
}
