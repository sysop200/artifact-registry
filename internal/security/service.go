package security

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"artifact-registry/internal/config"
	"artifact-registry/internal/database"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

var (
	ErrInvalidCredentials = errors.New("неверное имя пользователя или пароль")
	ErrUserNotFound       = errors.New("пользователь не найден")
	ErrUserExists         = errors.New("пользователь уже существует")
	ErrRoleNotFound       = errors.New("роль не найдена")
	ErrRoleExists         = errors.New("роль уже существует")
	ErrPrivilegeNotFound  = errors.New("привилегия не найдена")
	ErrPrivilegeExists    = errors.New("привилегия уже существует")
	ErrTokenExists        = errors.New("токен с таким именем уже существует")
	ErrReadOnlyEntity     = errors.New("системную запись нельзя изменить или удалить")
	ErrTokenNotFound      = errors.New("токен не найден")
	ErrTokenRevoked       = errors.New("сессия отозвана или истекла")
	ErrWeakPassword       = errors.New("пароль не соответствует требованиям сложности")
)

// Principal описывает аутентифицированного (или анонимного) субъекта запроса.
type Principal struct {
	UserID             string   `json:"user_id"`
	Username           string   `json:"username"`
	FirstName          string   `json:"first_name"`
	LastName           string   `json:"last_name"`
	Email              string   `json:"email"`
	Source             string   `json:"source"`
	Anonymous          bool     `json:"anonymous"`
	MustChangePassword bool     `json:"must_change_password"`
	Roles              []string `json:"roles"`
	Permissions        []string `json:"permissions"`
	SessionJTI         string   `json:"-"`
}

func (p *Principal) HasPermission(req string) bool {
	if p == nil {
		return false
	}
	return HasPermission(p.Permissions, req)
}

// User — модель локального пользователя для API.
type User struct {
	ID                 string    `json:"id"`
	Username           string    `json:"username"`
	FirstName          string    `json:"first_name"`
	LastName           string    `json:"last_name"`
	Email              string    `json:"email"`
	Source             string    `json:"source"`
	Status             string    `json:"status"`
	MustChangePassword bool      `json:"must_change_password"`
	Roles              []string  `json:"roles"`
	CreatedAt          time.Time `json:"created_at"`
	UpdatedAt          time.Time `json:"updated_at"`
}

// APIToken — метаданные Personal Access Token (секрет не хранится).
type APIToken struct {
	ID          string     `json:"id"`
	Name        string     `json:"name"`
	TokenPrefix string     `json:"token_prefix"`
	Scopes      []string   `json:"scopes"`
	ExpiresAt   *time.Time `json:"expires_at,omitempty"`
	LastUsedAt  *time.Time `json:"last_used_at,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
}

// AnonymousSettings — настройки анонимного доступа.
type AnonymousSettings struct {
	Enabled  bool   `json:"enabled"`
	Username string `json:"username"`
	Realm    string `json:"realm"`
}

// OnboardingStatus — статус первичной настройки при первом запуске.
type OnboardingStatus struct {
	Required          bool   `json:"required"`
	AdminPasswordFile string `json:"admin_password_file,omitempty"`
}

// AuthRealm — подключаемый источник аутентификации (v1: LocalRealm; v2: OpenLDAPRealm).
type AuthRealm interface {
	Name() string
	Authenticate(ctx context.Context, username, secret string) (*Principal, error)
}

type cachedPrincipal struct {
	principal *Principal
	expiresAt time.Time
}

const (
	principalCacheTTL        = 10 * time.Second
	principalCacheMaxEntries = 2048
)

type auditSpoolRecord struct {
	OccurredAt time.Time `json:"occurred_at"`
	Actor      string    `json:"actor"`
	IP         string    `json:"ip,omitempty"`
	Domain     string    `json:"domain"`
	Action     string    `json:"action"`
	Target     string    `json:"target"`
	Outcome    string    `json:"outcome"`
	DetailsRaw []byte    `json:"details_raw,omitempty"`
}

// Service управляет аутентификацией, RBAC, токенами, сессиями, Onboarding и аудитом.
type Service struct {
	db        *database.DB
	cfg       config.SecurityConfig
	dataDir   string
	secretBox *SecretBox
	jwtSecret []byte
	logger    *slog.Logger

	mu        sync.RWMutex
	realms    []AuthRealm
	protector *AuthProtector

	pCacheMu     sync.RWMutex
	pCache       map[string]cachedPrincipal
	auditSpoolMu sync.Mutex
	hasSpool     atomic.Bool
}

func NewService(db *database.DB, cfg config.SecurityConfig, dataDir string, box *SecretBox, logger *slog.Logger) *Service {
	s := &Service{
		db:        db,
		cfg:       cfg,
		dataDir:   dataDir,
		secretBox: box,
		jwtSecret: box.DeriveJWTSecret(cfg.JWTSecret),
		logger:    logger,
		protector: NewAuthProtector(),
		pCache:    make(map[string]cachedPrincipal),
	}
	s.realms = []AuthRealm{&localRealm{svc: s}}
	if dataDir != "" {
		if _, err := os.Stat(s.auditSpoolPath()); err == nil {
			s.hasSpool.Store(true)
		}
	}
	return s
}

func (s *Service) CheckLoginRateLimit(ip, username string) error {
	if s.protector == nil {
		return nil
	}
	return s.protector.CheckLoginAllowed(ip, username)
}

func (s *Service) CheckFailureLockout(ip, username string) error {
	if s.protector == nil {
		return nil
	}
	return s.protector.CheckFailureLockout(ip, username)
}

func (s *Service) CheckActionRateLimit(bucket, key string, limit int, window time.Duration) error {
	if s.protector == nil {
		return nil
	}
	return s.protector.CheckActionRateLimit(bucket, key, limit, window)
}

func (s *Service) RecordAuthResult(ip, username string, success bool) {
	if s.protector != nil {
		s.protector.RecordAuthResult(ip, username, success)
	}
}

func (s *Service) SecretBox() *SecretBox { return s.secretBox }

func (s *Service) AdminPasswordFilePath() string {
	return filepath.Join(s.dataDir, "admin.password")
}

// Bootstrap инициализирует системные привилегии, роли (admin, anonymous), настройки и первичного администратора.
func (s *Service) Bootstrap(ctx context.Context) error {
	// 1. Встроенные привилегии
	builtinPrivs := []Privilege{
		{Name: "ar-all", Description: "Полный административный доступ ко всей системе", Type: PrivilegeTypeWildcard, Properties: map[string]string{"pattern": "ar:*"}, ReadOnly: true},
		{Name: "ar-search-read", Description: "Поиск компонентов и ассетов", Type: PrivilegeTypeApplication, Properties: map[string]string{"domain": "search", "actions": "read"}, ReadOnly: true},
		{Name: "ar-repository-view-all-read", Description: "Просмотр и скачивание из всех репозиториев", Type: PrivilegeTypeRepositoryView, Properties: map[string]string{"format": "*", "repository": "*", "actions": "browse,read"}, ReadOnly: true},
		{Name: "ar-repository-view-all-write", Description: "Публикация артефактов во все репозитории", Type: PrivilegeTypeRepositoryView, Properties: map[string]string{"format": "*", "repository": "*", "actions": "browse,read,add,edit"}, ReadOnly: true},
		{Name: "ar-repository-admin-all", Description: "Управление всеми репозиториями", Type: PrivilegeTypeRepositoryAdmin, Properties: map[string]string{"format": "*", "repository": "*", "actions": "*"}, ReadOnly: true},
		{Name: "ar-blobstores-all", Description: "Управление файловыми хранилищами BlobStore", Type: PrivilegeTypeApplication, Properties: map[string]string{"domain": "blobstores", "actions": "*"}, ReadOnly: true},
		{Name: "ar-users-all", Description: "Управление пользователями", Type: PrivilegeTypeApplication, Properties: map[string]string{"domain": "users", "actions": "*"}, ReadOnly: true},
		{Name: "ar-roles-all", Description: "Управление ролями", Type: PrivilegeTypeApplication, Properties: map[string]string{"domain": "roles", "actions": "*"}, ReadOnly: true},
		{Name: "ar-privileges-all", Description: "Управление привилегиями", Type: PrivilegeTypeApplication, Properties: map[string]string{"domain": "privileges", "actions": "*"}, ReadOnly: true},
		{Name: "ar-settings-all", Description: "Управление системными настройками", Type: PrivilegeTypeApplication, Properties: map[string]string{"domain": "settings", "actions": "*"}, ReadOnly: true},
	}

	for _, p := range builtinPrivs {
		propsJSON, _ := json.Marshal(p.Properties)
		_, err := s.db.Pool.Exec(ctx, `
			INSERT INTO privileges (name, description, type, properties, read_only)
			VALUES ($1, $2, $3, $4, $5)
			ON CONFLICT (name) DO NOTHING
		`, p.Name, p.Description, p.Type, propsJSON, p.ReadOnly)
		if err != nil {
			return fmt.Errorf("seed privilege %s: %w", p.Name, err)
		}
	}

	// 2. Встроенные роли
	if err := s.seedRole(ctx, "admin", "Администратор системы", true, []string{"ar-all"}); err != nil {
		return err
	}
	// Роль anonymous редактируема (read_only=false, удаление запрещено в DeleteRole) и по умолчанию
	// НЕ даёт wildcard-доступ ко всем репозиториям — администратор явно выдаёт просмотр на нужные репозитории.
	if err := s.seedRole(ctx, "anonymous", "Анонимный доступ (только просмотр разрешённых репозиториев)", false, []string{"ar-search-read"}); err != nil {
		return err
	}
	// Однократная миграция существующих БД, где роль anonymous ранее создавалась как read_only=TRUE с wildcard на все репозитории
	if err := s.migrateLegacyAnonymousRole(ctx); err != nil {
		return err
	}
	if err := s.seedRole(ctx, "developer", "Разработчик (чтение и публикация артефактов)", false, []string{"ar-search-read", "ar-repository-view-all-write"}); err != nil {
		return err
	}

	// 3. Дефолтная конфигурация Realms
	_, _ = s.db.Pool.Exec(ctx, `
		INSERT INTO realms_config (id, active_realms) VALUES (1, '["local"]'::jsonb)
		ON CONFLICT (id) DO NOTHING
	`)

	// 4. Дефолтные настройки Anonymous и Read-Only
	anonDefault, _ := json.Marshal(AnonymousSettings{
		Enabled:  s.cfg.AllowAnonymousByDefault,
		Username: "anonymous",
		Realm:    "local",
	})
	_, _ = s.db.Pool.Exec(ctx, `
		INSERT INTO system_settings (key, value) VALUES ('anonymous', $1)
		ON CONFLICT (key) DO NOTHING
	`, anonDefault)

	// Загружаем сохранённый статус Freeze в FreezeGuard
	var freezeRaw []byte
	if err := s.db.Pool.QueryRow(ctx, `SELECT value FROM system_settings WHERE key = 'read_only'`).Scan(&freezeRaw); err == nil {
		var st struct {
			Frozen bool `json:"frozen"`
		}
		if json.Unmarshal(freezeRaw, &st) == nil {
			s.db.Freeze.SetFrozen(st.Frozen)
		}
	}

	// 5. Создание первичного администратора, если таблица users пуста
	var userCount int
	if err := s.db.Pool.QueryRow(ctx, `SELECT COUNT(*) FROM users`).Scan(&userCount); err != nil {
		return fmt.Errorf("count users: %w", err)
	}
	if userCount == 0 {
		initialPass, err := GenerateRandomPassword(18)
		if err != nil {
			return fmt.Errorf("generate admin password: %w", err)
		}
		hash, err := HashPassword(initialPass)
		if err != nil {
			return fmt.Errorf("hash admin password: %w", err)
		}
		var adminID uuid.UUID
		err = s.db.WithTx(ctx, func(tx pgx.Tx) error {
			if err := tx.QueryRow(ctx, `
				INSERT INTO users (username, first_name, last_name, email, password_hash, source, status, must_change_password)
				VALUES ('admin', 'Системный', 'Администратор', 'admin@localhost', $1, 'local', 'active', TRUE)
				RETURNING id
			`, hash).Scan(&adminID); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, `
				INSERT INTO user_roles (user_id, role_id)
				SELECT $1, id FROM roles WHERE name = 'admin'
			`, adminID)
			return err
		})
		if err != nil {
			return fmt.Errorf("create initial admin: %w", err)
		}

		if err := os.MkdirAll(s.dataDir, 0o750); err != nil {
			return fmt.Errorf("mkdir data dir for admin.password: %w", err)
		}
		passFile := s.AdminPasswordFilePath()
		if err := os.WriteFile(passFile, []byte(initialPass+"\n"), 0o600); err != nil {
			return fmt.Errorf("write admin.password: %w", err)
		}
		s.logger.Warn("создан первичный администратор 'admin'; одноразовый пароль сохранён в файл", "file", passFile)
	}

	return nil
}

func (s *Service) seedRole(ctx context.Context, name, desc string, readOnly bool, privNames []string) error {
	var (
		roleID  uuid.UUID
		created bool
	)
	err := s.db.Pool.QueryRow(ctx, `
		INSERT INTO roles (name, description, source, read_only)
		VALUES ($1, $2, 'local', $3)
		ON CONFLICT (name) DO UPDATE SET description = roles.description
		RETURNING id, (xmax = 0)
	`, name, desc, readOnly).Scan(&roleID, &created)
	if err != nil {
		return fmt.Errorf("seed role %s: %w", name, err)
	}
	if !created && !readOnly {
		return nil
	}
	for _, pn := range privNames {
		_, err := s.db.Pool.Exec(ctx, `
			INSERT INTO role_privileges (role_id, privilege_id)
			SELECT $1, id FROM privileges WHERE name = $2
			ON CONFLICT DO NOTHING
		`, roleID, pn)
		if err != nil {
			return err
		}
	}
	return nil
}

// migrateLegacyAnonymousRole переводит роль anonymous со старого read_only=TRUE + wildcard-доступа
// на редактируемую модель с явной выдачей прав на конкретные репозитории (выполняется однократно).
func (s *Service) migrateLegacyAnonymousRole(ctx context.Context) error {
	var (
		roleID   uuid.UUID
		readOnly bool
	)
	err := s.db.Pool.QueryRow(ctx, `SELECT id, read_only FROM roles WHERE name = 'anonymous'`).Scan(&roleID, &readOnly)
	if err != nil || !readOnly {
		return nil
	}
	return s.db.WithTx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `
			UPDATE roles
			SET read_only = FALSE,
			    description = 'Анонимный доступ (только просмотр разрешённых репозиториев)',
			    updated_at = NOW()
			WHERE id = $1
		`, roleID); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `
			DELETE FROM role_privileges
			WHERE role_id = $1
			  AND privilege_id IN (SELECT id FROM privileges WHERE name = 'ar-repository-view-all-read')
		`, roleID)
		return err
	})
}

// --- Authentication & Realms ---

type localRealm struct {
	svc *Service
}

func (r *localRealm) Name() string { return "local" }

func (r *localRealm) Authenticate(ctx context.Context, username, secret string) (*Principal, error) {
	// 1. Проверка Personal Access Token (если secret начинается с ar_pat_)
	if strings.HasPrefix(secret, "ar_pat_") {
		return r.svc.AuthenticatePAT(ctx, secret)
	}

	var (
		id                 uuid.UUID
		firstName          string
		lastName           string
		email              string
		passwordHash       string
		source             string
		status             string
		mustChangePassword bool
	)
	err := r.svc.db.Pool.QueryRow(ctx, `
		SELECT id, first_name, last_name, email, password_hash, source, status, must_change_password
		FROM users
		WHERE username = $1
	`, username).Scan(&id, &firstName, &lastName, &email, &passwordHash, &source, &status, &mustChangePassword)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrInvalidCredentials
		}
		return nil, err
	}
	if status != "active" {
		return nil, ErrInvalidCredentials
	}
	if r.svc.protector != nil {
		ip := ClientIPFromContext(ctx)
		if err := r.svc.protector.acquireArgon2(ctx, ip); err != nil {
			return nil, err
		}
		defer r.svc.protector.releaseArgon2(ip)
	}
	ok, err := VerifyPassword(secret, passwordHash)
	if err != nil || !ok {
		return nil, ErrInvalidCredentials
	}

	return r.svc.buildPrincipal(ctx, id, username, firstName, lastName, email, source, mustChangePassword)
}

// Authenticate последовательно проверяет активные Realms.
func (s *Service) Authenticate(ctx context.Context, username, secret string) (*Principal, error) {
	s.mu.RLock()
	realms := append([]AuthRealm(nil), s.realms...)
	s.mu.RUnlock()

	for _, r := range realms {
		p, err := r.Authenticate(ctx, username, secret)
		if err == nil && p != nil {
			return p, nil
		}
		if errors.Is(err, ErrArgonBusy) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, err
		}
	}
	return nil, ErrInvalidCredentials
}

// AuthenticatePAT проверяет Personal Access Token по SHA-256 хэшу и применяет ограничения scopes.
func (s *Service) AuthenticatePAT(ctx context.Context, plainToken string) (*Principal, error) {
	hash := HashToken(plainToken)
	var (
		tokenID            uuid.UUID
		userID             uuid.UUID
		username           string
		firstName          string
		lastName           string
		email              string
		source             string
		status             string
		mustChangePassword bool
		expiresAt          *time.Time
		scopesRaw          []byte
	)
	err := s.db.Pool.QueryRow(ctx, `
		SELECT t.id, t.scopes, t.expires_at, u.id, u.username, u.first_name, u.last_name, u.email, u.source, u.status, u.must_change_password
		FROM api_tokens t
		JOIN users u ON u.id = t.user_id
		WHERE t.token_hash = $1
	`, hash).Scan(&tokenID, &scopesRaw, &expiresAt, &userID, &username, &firstName, &lastName, &email, &source, &status, &mustChangePassword)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrInvalidCredentials
		}
		return nil, err
	}
	if status != "active" {
		return nil, ErrInvalidCredentials
	}
	if expiresAt != nil && time.Now().UTC().After(*expiresAt) {
		return nil, ErrInvalidCredentials
	}
	_, _ = s.db.Pool.Exec(ctx, `UPDATE api_tokens SET last_used_at = NOW() WHERE id = $1`, tokenID)
	p, err := s.buildPrincipal(ctx, userID, username, firstName, lastName, email, source, mustChangePassword)
	if err != nil {
		return nil, err
	}
	var scopes []string
	if len(scopesRaw) > 0 {
		_ = json.Unmarshal(scopesRaw, &scopes)
	}
	p.Permissions = FilterPermissionsByScopes(p.Permissions, scopes)
	return p, nil
}

// AnonymousPrincipal возвращает субъекта анонимного доступа, если он включён.
func (s *Service) AnonymousPrincipal(ctx context.Context) (*Principal, error) {
	st, err := s.GetAnonymousSettings(ctx)
	if err != nil || !st.Enabled {
		return nil, nil
	}
	perms, err := s.resolveRolePermissions(ctx, []string{"anonymous"})
	if err != nil {
		return nil, err
	}
	// Жёсткая защита: анонимному субъекту разрешены исключительно права просмотра/чтения и поиска
	perms = FilterAnonymousReadOnlyPermissions(perms)
	return &Principal{
		Username:    st.Username,
		Source:      "anonymous",
		Anonymous:   true,
		Roles:       []string{"anonymous"},
		Permissions: perms,
	}, nil
}

func (s *Service) buildPrincipal(ctx context.Context, userID uuid.UUID, username, firstName, lastName, email, source string, mustChange bool) (*Principal, error) {
	rows, err := s.db.Pool.Query(ctx, `
		SELECT r.name
		FROM roles r
		JOIN user_roles ur ON ur.role_id = r.id
		WHERE ur.user_id = $1
		ORDER BY r.name ASC
	`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var roleNames []string
	for rows.Next() {
		var rn string
		if err := rows.Scan(&rn); err != nil {
			return nil, err
		}
		roleNames = append(roleNames, rn)
	}
	if roleNames == nil {
		roleNames = []string{}
	}

	perms, err := s.resolveRolePermissions(ctx, roleNames)
	if err != nil {
		return nil, err
	}

	return &Principal{
		UserID:             userID.String(),
		Username:           username,
		FirstName:          firstName,
		LastName:           lastName,
		Email:              email,
		Source:             source,
		Anonymous:          false,
		MustChangePassword: mustChange,
		Roles:              roleNames,
		Permissions:        perms,
	}, nil
}

// resolveRolePermissions разворачивает иерархию ролей в итоговый список паттернов разрешений.
func (s *Service) resolveRolePermissions(ctx context.Context, rootRoles []string) ([]string, error) {
	if len(rootRoles) == 0 {
		return []string{}, nil
	}
	// Рекурсивный CTE в PostgreSQL собирает все достижимые роли (с защитой от циклов) и их привилегии
	rows, err := s.db.Pool.Query(ctx, `
		WITH RECURSIVE role_tree(id, visited) AS (
			SELECT r.id, ARRAY[r.id]
			FROM roles r
			WHERE r.name = ANY($1)
			UNION ALL
			SELECT rr.child_role_id, rt.visited || rr.child_role_id
			FROM role_roles rr
			JOIN role_tree rt ON rr.parent_role_id = rt.id
			WHERE NOT (rr.child_role_id = ANY(rt.visited))
		)
		SELECT DISTINCT p.type, p.properties
		FROM role_tree rt
		JOIN role_privileges rp ON rp.role_id = rt.id
		JOIN privileges p ON p.id = rp.privilege_id
	`, rootRoles)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	seen := make(map[string]struct{})
	var perms []string
	for rows.Next() {
		var (
			pType    string
			propsRaw []byte
		)
		if err := rows.Scan(&pType, &propsRaw); err != nil {
			return nil, err
		}
		props := make(map[string]string)
		_ = json.Unmarshal(propsRaw, &props)
		priv := Privilege{Type: pType, Properties: props}
		for _, pat := range priv.ToPermissionPatterns() {
			if _, ok := seen[pat]; !ok {
				seen[pat] = struct{}{}
				perms = append(perms, pat)
			}
		}
	}
	if perms == nil {
		perms = []string{}
	}
	return perms, rows.Err()
}

// --- JWT Sessions ---

type sessionClaims struct {
	Username string `json:"usr"`
	jwt.RegisteredClaims
}

func (s *Service) IssueSessionJWT(p *Principal) (tokenString, jti string, expiresAt time.Time, err error) {
	jti = uuid.NewString()
	now := time.Now().UTC()
	expiresAt = now.Add(s.cfg.SessionTTL)

	claims := sessionClaims{
		Username: p.Username,
		RegisteredClaims: jwt.RegisteredClaims{
			ID:        jti,
			Subject:   p.UserID,
			Issuer:    "artifact-registry",
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(expiresAt),
		},
	}
	tok := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	tokenString, err = tok.SignedString(s.jwtSecret)
	return tokenString, jti, expiresAt, err
}

func clonePrincipal(p *Principal) *Principal {
	if p == nil {
		return nil
	}
	cp := *p
	cp.Roles = append([]string(nil), p.Roles...)
	cp.Permissions = append([]string(nil), p.Permissions...)
	return &cp
}

func (s *Service) getCachedPrincipal(jti string) (*Principal, bool) {
	if jti == "" {
		return nil, false
	}
	now := time.Now()
	s.pCacheMu.RLock()
	entry, ok := s.pCache[jti]
	s.pCacheMu.RUnlock()
	if !ok || now.After(entry.expiresAt) {
		if ok {
			s.pCacheMu.Lock()
			if cur, still := s.pCache[jti]; still && now.After(cur.expiresAt) {
				delete(s.pCache, jti)
			}
			s.pCacheMu.Unlock()
		}
		return nil, false
	}
	return clonePrincipal(entry.principal), true
}

func (s *Service) setCachedPrincipal(jti string, p *Principal) {
	if jti == "" || p == nil {
		return
	}
	now := time.Now()
	s.pCacheMu.Lock()
	defer s.pCacheMu.Unlock()
	if s.pCache == nil {
		s.pCache = make(map[string]cachedPrincipal)
	}
	if len(s.pCache) >= principalCacheMaxEntries {
		for k, v := range s.pCache {
			if now.After(v.expiresAt) {
				delete(s.pCache, k)
			}
		}
		if len(s.pCache) >= principalCacheMaxEntries {
			s.pCache = make(map[string]cachedPrincipal)
		}
	}
	s.pCache[jti] = cachedPrincipal{
		principal: clonePrincipal(p),
		expiresAt: now.Add(principalCacheTTL),
	}
}

// InvalidatePrincipalCache очищает TTL-кэш принципалов (или конкретный JWT при непустом jti).
func (s *Service) InvalidatePrincipalCache(jti ...string) {
	s.pCacheMu.Lock()
	defer s.pCacheMu.Unlock()
	if len(jti) == 0 {
		s.pCache = make(map[string]cachedPrincipal)
		return
	}
	for _, id := range jti {
		if id != "" {
			delete(s.pCache, id)
		}
	}
}

func (s *Service) VerifySessionJWT(ctx context.Context, tokenString string) (*Principal, error) {
	var claims sessionClaims
	tok, err := jwt.ParseWithClaims(tokenString, &claims, func(t *jwt.Token) (any, error) {
		if t.Method != jwt.SigningMethodHS256 {
			return nil, fmt.Errorf("unexpected signing method: %v", t.Header["alg"])
		}
		return s.jwtSecret, nil
	}, jwt.WithValidMethods([]string{"HS256"}))
	if err != nil || !tok.Valid {
		return nil, ErrTokenRevoked
	}

	if cached, hit := s.getCachedPrincipal(claims.ID); hit {
		return cached, nil
	}

	var revoked bool
	_ = s.db.Pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM revoked_jwts WHERE jti = $1)`, claims.ID).Scan(&revoked)
	if revoked {
		s.InvalidatePrincipalCache(claims.ID)
		return nil, ErrTokenRevoked
	}

	uid, err := uuid.Parse(claims.Subject)
	if err != nil {
		return nil, ErrTokenRevoked
	}
	var (
		username, firstName, lastName, email, source, status string
		mustChange                                           bool
	)
	err = s.db.Pool.QueryRow(ctx, `
		SELECT username, first_name, last_name, email, source, status, must_change_password
		FROM users WHERE id = $1
	`, uid).Scan(&username, &firstName, &lastName, &email, &source, &status, &mustChange)
	if err != nil || status != "active" {
		return nil, ErrTokenRevoked
	}

	p, err := s.buildPrincipal(ctx, uid, username, firstName, lastName, email, source, mustChange)
	if err != nil {
		return nil, err
	}
	p.SessionJTI = claims.ID
	s.setCachedPrincipal(claims.ID, p)
	return p, nil
}

func (s *Service) RevokeSessionJWT(ctx context.Context, jti string) error {
	if jti == "" {
		return nil
	}
	s.InvalidatePrincipalCache(jti)
	_, err := s.db.Pool.Exec(ctx, `
		INSERT INTO revoked_jwts (jti, expires_at)
		VALUES ($1, NOW() + $2::interval)
		ON CONFLICT (jti) DO NOTHING
	`, jti, fmt.Sprintf("%d seconds", int(s.cfg.SessionTTL.Seconds())))
	return err
}

// --- Onboarding & Password ---

func (s *Service) GetOnboardingStatus(ctx context.Context) (*OnboardingStatus, error) {
	var mustChange bool
	err := s.db.Pool.QueryRow(ctx, `SELECT must_change_password FROM users WHERE username = 'admin'`).Scan(&mustChange)
	if err != nil {
		return &OnboardingStatus{Required: false}, nil
	}
	st := &OnboardingStatus{Required: mustChange}
	if mustChange {
		if _, statErr := os.Stat(s.AdminPasswordFilePath()); statErr == nil {
			st.AdminPasswordFile = s.AdminPasswordFilePath()
		}
	}
	return st, nil
}

func (s *Service) ChangePassword(ctx context.Context, userID, newPassword string) error {
	if err := s.db.Freeze.CheckWritable(); err != nil {
		return err
	}
	if len(newPassword) < s.cfg.PasswordMinLength {
		return fmt.Errorf("%w: минимальная длина %d символов", ErrWeakPassword, s.cfg.PasswordMinLength)
	}
	hash, err := HashPassword(newPassword)
	if err != nil {
		return err
	}
	var username string
	err = s.db.Pool.QueryRow(ctx, `
		UPDATE users
		SET password_hash = $2, must_change_password = FALSE, updated_at = NOW()
		WHERE id = $1
		RETURNING username
	`, userID, hash).Scan(&username)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrUserNotFound
		}
		return err
	}
	if username == "admin" {
		_ = os.Remove(s.AdminPasswordFilePath())
	}
	s.InvalidatePrincipalCache()
	return nil
}

// --- Anonymous & Freeze Settings ---

func (s *Service) GetAnonymousSettings(ctx context.Context) (*AnonymousSettings, error) {
	var raw []byte
	err := s.db.Pool.QueryRow(ctx, `SELECT value FROM system_settings WHERE key = 'anonymous'`).Scan(&raw)
	if err != nil {
		return &AnonymousSettings{Enabled: false, Username: "anonymous", Realm: "local"}, nil
	}
	var st AnonymousSettings
	if err := json.Unmarshal(raw, &st); err != nil {
		return nil, err
	}
	return &st, nil
}

func (s *Service) SetAnonymousSettings(ctx context.Context, st AnonymousSettings) (*AnonymousSettings, error) {
	if err := s.db.Freeze.CheckWritable(); err != nil {
		return nil, err
	}
	if st.Username == "" {
		st.Username = "anonymous"
	}
	if st.Realm == "" {
		st.Realm = "local"
	}
	raw, _ := json.Marshal(st)
	_, err := s.db.Pool.Exec(ctx, `
		INSERT INTO system_settings (key, value, updated_at) VALUES ('anonymous', $1, NOW())
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = NOW()
	`, raw)
	return &st, err
}

func (s *Service) SetReadOnlyFrozen(ctx context.Context, frozen bool, reason string) error {
	raw, _ := json.Marshal(map[string]any{"frozen": frozen, "reason": reason, "updated_at": time.Now().UTC()})
	_, err := s.db.Pool.Exec(ctx, `
		INSERT INTO system_settings (key, value, updated_at) VALUES ('read_only', $1, NOW())
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = NOW()
	`, raw)
	if err != nil {
		return err
	}
	s.db.Freeze.SetFrozen(frozen)
	return nil
}

// --- Users CRUD ---

func (s *Service) ListUsers(ctx context.Context) ([]User, error) {
	rows, err := s.db.Pool.Query(ctx, `
		SELECT u.id, u.username, u.first_name, u.last_name, u.email, u.source, u.status,
		       u.must_change_password, u.created_at, u.updated_at,
		       COALESCE(ARRAY_AGG(r.name ORDER BY r.name) FILTER (WHERE r.name IS NOT NULL), '{}')
		FROM users u
		LEFT JOIN user_roles ur ON ur.user_id = u.id
		LEFT JOIN roles r ON r.id = ur.role_id
		GROUP BY u.id
		ORDER BY u.username ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []User
	for rows.Next() {
		var u User
		if err := rows.Scan(&u.ID, &u.Username, &u.FirstName, &u.LastName, &u.Email, &u.Source, &u.Status, &u.MustChangePassword, &u.CreatedAt, &u.UpdatedAt, &u.Roles); err != nil {
			return nil, err
		}
		if u.Roles == nil {
			u.Roles = []string{}
		}
		list = append(list, u)
	}
	if list == nil {
		list = []User{}
	}
	return list, rows.Err()
}

func (s *Service) CreateUser(ctx context.Context, u User, password string) (*User, error) {
	if err := s.db.Freeze.CheckWritable(); err != nil {
		return nil, err
	}
	if len(password) < s.cfg.PasswordMinLength {
		return nil, fmt.Errorf("%w: минимальная длина %d символов", ErrWeakPassword, s.cfg.PasswordMinLength)
	}
	if u.Status == "" {
		u.Status = "active"
	}
	hash, err := HashPassword(password)
	if err != nil {
		return nil, err
	}

	var created User
	err = s.db.WithTx(ctx, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `
			INSERT INTO users (username, first_name, last_name, email, password_hash, source, status)
			VALUES ($1, $2, $3, $4, $5, 'local', $6)
			RETURNING id, username, first_name, last_name, email, source, status, must_change_password, created_at, updated_at
		`, u.Username, u.FirstName, u.LastName, u.Email, hash, u.Status).Scan(
			&created.ID, &created.Username, &created.FirstName, &created.LastName, &created.Email,
			&created.Source, &created.Status, &created.MustChangePassword, &created.CreatedAt, &created.UpdatedAt,
		)
		if err != nil {
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && pgErr.Code == "23505" {
				return ErrUserExists
			}
			return err
		}
		for _, rName := range u.Roles {
			_, err := tx.Exec(ctx, `
				INSERT INTO user_roles (user_id, role_id)
				SELECT $1, id FROM roles WHERE name = $2
				ON CONFLICT DO NOTHING
			`, created.ID, rName)
			if err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	created.Roles = u.Roles
	if created.Roles == nil {
		created.Roles = []string{}
	}
	return &created, nil
}

func (s *Service) UpdateUser(ctx context.Context, username string, u User) (*User, error) {
	if err := s.db.Freeze.CheckWritable(); err != nil {
		return nil, err
	}
	var updated User
	err := s.db.WithTx(ctx, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `
			UPDATE users
			SET first_name = $2, last_name = $3, email = $4, status = COALESCE(NULLIF($5, ''), status), updated_at = NOW()
			WHERE username = $1
			RETURNING id, username, first_name, last_name, email, source, status, must_change_password, created_at, updated_at
		`, username, u.FirstName, u.LastName, u.Email, u.Status).Scan(
			&updated.ID, &updated.Username, &updated.FirstName, &updated.LastName, &updated.Email,
			&updated.Source, &updated.Status, &updated.MustChangePassword, &updated.CreatedAt, &updated.UpdatedAt,
		)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrUserNotFound
			}
			return err
		}
		if u.Roles != nil {
			if _, err := tx.Exec(ctx, `DELETE FROM user_roles WHERE user_id = $1`, updated.ID); err != nil {
				return err
			}
			for _, rName := range u.Roles {
				if _, err := tx.Exec(ctx, `
					INSERT INTO user_roles (user_id, role_id)
					SELECT $1, id FROM roles WHERE name = $2
					ON CONFLICT DO NOTHING
				`, updated.ID, rName); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	updated.Roles = u.Roles
	s.InvalidatePrincipalCache()
	return &updated, nil
}

func (s *Service) DeleteUser(ctx context.Context, username string) error {
	if err := s.db.Freeze.CheckWritable(); err != nil {
		return err
	}
	if username == "admin" {
		return ErrReadOnlyEntity
	}
	tag, err := s.db.Pool.Exec(ctx, `DELETE FROM users WHERE username = $1`, username)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrUserNotFound
	}
	s.InvalidatePrincipalCache()
	return nil
}

// --- Roles CRUD ---

func (s *Service) ListRoles(ctx context.Context) ([]Role, error) {
	rows, err := s.db.Pool.Query(ctx, `
		SELECT r.id, r.name, r.description, r.source, r.read_only,
		       COALESCE((SELECT ARRAY_AGG(p.name ORDER BY p.name) FROM role_privileges rp JOIN privileges p ON p.id = rp.privilege_id WHERE rp.role_id = r.id), '{}'),
		       COALESCE((SELECT ARRAY_AGG(cr.name ORDER BY cr.name) FROM role_roles rr JOIN roles cr ON cr.id = rr.child_role_id WHERE rr.parent_role_id = r.id), '{}')
		FROM roles r
		ORDER BY r.name ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []Role
	for rows.Next() {
		var r Role
		if err := rows.Scan(&r.ID, &r.Name, &r.Description, &r.Source, &r.ReadOnly, &r.Privileges, &r.Roles); err != nil {
			return nil, err
		}
		list = append(list, r)
	}
	if list == nil {
		list = []Role{}
	}
	return list, rows.Err()
}

func (s *Service) CreateOrUpdateRole(ctx context.Context, r Role, isUpdate bool) (*Role, error) {
	if err := s.db.Freeze.CheckWritable(); err != nil {
		return nil, err
	}
	// Проверка циклов в графе ролей
	allRoles, err := s.ListRoles(ctx)
	if err != nil {
		return nil, err
	}
	graph := make(map[string][]string, len(allRoles))
	for _, existing := range allRoles {
		graph[existing.Name] = existing.Roles
	}
	if err := DetectRoleCycle(r.Name, r.Roles, graph); err != nil {
		return nil, err
	}

	var out Role
	err = s.db.WithTx(ctx, func(tx pgx.Tx) error {
		if isUpdate {
			var ro bool
			if err := tx.QueryRow(ctx, `SELECT read_only FROM roles WHERE name = $1`, r.Name).Scan(&ro); err != nil {
				if errors.Is(err, pgx.ErrNoRows) {
					return ErrRoleNotFound
				}
				return err
			}
			if ro {
				return ErrReadOnlyEntity
			}
			err := tx.QueryRow(ctx, `
				UPDATE roles SET description = $2, updated_at = NOW() WHERE name = $1
				RETURNING id, name, description, source, read_only
			`, r.Name, r.Description).Scan(&out.ID, &out.Name, &out.Description, &out.Source, &out.ReadOnly)
			if err != nil {
				return err
			}
			_, _ = tx.Exec(ctx, `DELETE FROM role_privileges WHERE role_id = $1`, out.ID)
			_, _ = tx.Exec(ctx, `DELETE FROM role_roles WHERE parent_role_id = $1`, out.ID)
		} else {
			err := tx.QueryRow(ctx, `
				INSERT INTO roles (name, description, source, read_only)
				VALUES ($1, $2, 'local', FALSE)
				RETURNING id, name, description, source, read_only
			`, r.Name, r.Description).Scan(&out.ID, &out.Name, &out.Description, &out.Source, &out.ReadOnly)
			if err != nil {
				var pgErr *pgconn.PgError
				if errors.As(err, &pgErr) && pgErr.Code == "23505" {
					return ErrRoleExists
				}
				return err
			}
		}

		for _, pn := range r.Privileges {
			_, err := tx.Exec(ctx, `
				INSERT INTO role_privileges (role_id, privilege_id)
				SELECT $1, id FROM privileges WHERE name = $2
				ON CONFLICT DO NOTHING
			`, out.ID, pn)
			if err != nil {
				return err
			}
		}
		for _, rn := range r.Roles {
			_, err := tx.Exec(ctx, `
				INSERT INTO role_roles (parent_role_id, child_role_id)
				SELECT $1, id FROM roles WHERE name = $2
				ON CONFLICT DO NOTHING
			`, out.ID, rn)
			if err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	out.Privileges = r.Privileges
	out.Roles = r.Roles
	if out.Privileges == nil {
		out.Privileges = []string{}
	}
	if out.Roles == nil {
		out.Roles = []string{}
	}
	s.InvalidatePrincipalCache()
	return &out, nil
}

func (s *Service) DeleteRole(ctx context.Context, name string) error {
	if err := s.db.Freeze.CheckWritable(); err != nil {
		return err
	}
	if name == "admin" || name == "anonymous" {
		return ErrReadOnlyEntity
	}
	var ro bool
	if err := s.db.Pool.QueryRow(ctx, `SELECT read_only FROM roles WHERE name = $1`, name).Scan(&ro); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrRoleNotFound
		}
		return err
	}
	if ro {
		return ErrReadOnlyEntity
	}
	_, err := s.db.Pool.Exec(ctx, `DELETE FROM roles WHERE name = $1`, name)
	if err == nil {
		s.InvalidatePrincipalCache()
	}
	return err
}

// AnonymousRepoGrant описывает репозиторий для управления анонимными привилегиями просмотра.
type AnonymousRepoGrant struct {
	Name   string `json:"name"`
	Format string `json:"format"`
}

// GetAnonymousRepositoryNames возвращает список имён репозиториев из allRepos,
// на которые у роли anonymous есть право просмотра (browse или read).
func (s *Service) GetAnonymousRepositoryNames(ctx context.Context, allRepos []AnonymousRepoGrant) ([]string, error) {
	perms, err := s.resolveRolePermissions(ctx, []string{"anonymous"})
	if err != nil {
		return nil, err
	}
	perms = FilterAnonymousReadOnlyPermissions(perms)
	allowed := make([]string, 0, len(allRepos))
	for _, repo := range allRepos {
		if HasPermission(perms, fmt.Sprintf("ar:repository-view:%s:%s:browse", repo.Format, repo.Name)) ||
			HasPermission(perms, fmt.Sprintf("ar:repository-view:%s:%s:read", repo.Format, repo.Name)) {
			allowed = append(allowed, repo.Name)
		}
	}
	return allowed, nil
}

// SetAnonymousRepositories назначает роли anonymous привилегии просмотра (browse, read)
// строго для указанного списка репозиториев, снимая wildcard-доступ ко всем репозиториям.
func (s *Service) SetAnonymousRepositories(ctx context.Context, selected []AnonymousRepoGrant) error {
	if err := s.db.Freeze.CheckWritable(); err != nil {
		return err
	}
	err := s.db.WithTx(ctx, func(tx pgx.Tx) error {
		var roleID uuid.UUID
		if err := tx.QueryRow(ctx, `SELECT id FROM roles WHERE name = 'anonymous'`).Scan(&roleID); err != nil {
			return err
		}

		// Удаляем у роли anonymous wildcard-привилегию на все репозитории и все ранее выданные repository-view привилегии
		if _, err := tx.Exec(ctx, `
			DELETE FROM role_privileges
			WHERE role_id = $1
			  AND privilege_id IN (
				SELECT id FROM privileges
				WHERE name = 'ar-repository-view-all-read'
				   OR type = 'repository-view'
			  )
		`, roleID); err != nil {
			return err
		}

		// Гарантируем наличие ar-search-read
		if _, err := tx.Exec(ctx, `
			INSERT INTO role_privileges (role_id, privilege_id)
			SELECT $1, id FROM privileges WHERE name = 'ar-search-read'
			ON CONFLICT DO NOTHING
		`, roleID); err != nil {
			return err
		}

		// Создаём/обновляем именную привилегию просмотра для каждого выбранного репозитория и назначаем роли anonymous
		for _, r := range selected {
			privName := fmt.Sprintf("ar-anon-view-%s-%s", r.Format, r.Name)
			desc := fmt.Sprintf("Анонимный просмотр и скачивание из репозитория %s (%s)", r.Name, r.Format)
			propsJSON, _ := json.Marshal(map[string]string{
				"format":     r.Format,
				"repository": r.Name,
				"actions":    "browse,read",
			})
			var privID uuid.UUID
			if err := tx.QueryRow(ctx, `
				INSERT INTO privileges (name, description, type, properties, read_only)
				VALUES ($1, $2, 'repository-view', $3, FALSE)
				ON CONFLICT (name) DO UPDATE SET description = EXCLUDED.description, properties = EXCLUDED.properties
				RETURNING id
			`, privName, desc, propsJSON).Scan(&privID); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `
				INSERT INTO role_privileges (role_id, privilege_id)
				VALUES ($1, $2)
				ON CONFLICT DO NOTHING
			`, roleID, privID); err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil {
		s.InvalidatePrincipalCache()
	}
	return err
}

// --- Privileges CRUD ---

func (s *Service) ListPrivileges(ctx context.Context) ([]Privilege, error) {
	rows, err := s.db.Pool.Query(ctx, `
		SELECT id, name, description, type, properties, read_only
		FROM privileges
		ORDER BY name ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []Privilege
	for rows.Next() {
		var (
			p        Privilege
			propsRaw []byte
		)
		if err := rows.Scan(&p.ID, &p.Name, &p.Description, &p.Type, &propsRaw, &p.ReadOnly); err != nil {
			return nil, err
		}
		p.Properties = make(map[string]string)
		_ = json.Unmarshal(propsRaw, &p.Properties)
		list = append(list, p)
	}
	if list == nil {
		list = []Privilege{}
	}
	return list, rows.Err()
}

func (s *Service) CreatePrivilege(ctx context.Context, p Privilege) (*Privilege, error) {
	if err := s.db.Freeze.CheckWritable(); err != nil {
		return nil, err
	}
	propsJSON, _ := json.Marshal(p.Properties)
	var out Privilege
	var outProps []byte
	err := s.db.Pool.QueryRow(ctx, `
		INSERT INTO privileges (name, description, type, properties, read_only)
		VALUES ($1, $2, $3, $4, FALSE)
		RETURNING id, name, description, type, properties, read_only
	`, p.Name, p.Description, p.Type, propsJSON).Scan(&out.ID, &out.Name, &out.Description, &out.Type, &outProps, &out.ReadOnly)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return nil, ErrPrivilegeExists
		}
		return nil, err
	}
	out.Properties = make(map[string]string)
	_ = json.Unmarshal(outProps, &out.Properties)
	return &out, nil
}

func (s *Service) DeletePrivilege(ctx context.Context, name string) error {
	if err := s.db.Freeze.CheckWritable(); err != nil {
		return err
	}
	var ro bool
	if err := s.db.Pool.QueryRow(ctx, `SELECT read_only FROM privileges WHERE name = $1`, name).Scan(&ro); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrPrivilegeNotFound
		}
		return err
	}
	if ro {
		return ErrReadOnlyEntity
	}
	_, err := s.db.Pool.Exec(ctx, `DELETE FROM privileges WHERE name = $1`, name)
	if err == nil {
		s.InvalidatePrincipalCache()
	}
	return err
}

// --- Personal Access Tokens ---

func (s *Service) ListTokens(ctx context.Context, userID string) ([]APIToken, error) {
	rows, err := s.db.Pool.Query(ctx, `
		SELECT id, name, token_prefix, scopes, expires_at, last_used_at, created_at
		FROM api_tokens
		WHERE user_id = $1
		ORDER BY created_at DESC
	`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []APIToken
	for rows.Next() {
		var (
			t         APIToken
			scopesRaw []byte
		)
		if err := rows.Scan(&t.ID, &t.Name, &t.TokenPrefix, &scopesRaw, &t.ExpiresAt, &t.LastUsedAt, &t.CreatedAt); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(scopesRaw, &t.Scopes)
		list = append(list, t)
	}
	if list == nil {
		list = []APIToken{}
	}
	return list, rows.Err()
}

func (s *Service) CreateToken(ctx context.Context, userID, name string, scopes []string, expiresAt *time.Time) (*APIToken, string, error) {
	if err := s.db.Freeze.CheckWritable(); err != nil {
		return nil, "", err
	}
	if len(scopes) == 0 {
		scopes = []string{"*"}
	}
	plain, prefix, hash, err := GeneratePAT()
	if err != nil {
		return nil, "", err
	}
	scopesJSON, _ := json.Marshal(scopes)
	var tok APIToken
	err = s.db.Pool.QueryRow(ctx, `
		INSERT INTO api_tokens (user_id, name, token_prefix, token_hash, scopes, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6)
		RETURNING id, name, token_prefix, expires_at, created_at
	`, userID, name, prefix, hash, scopesJSON, expiresAt).Scan(&tok.ID, &tok.Name, &tok.TokenPrefix, &tok.ExpiresAt, &tok.CreatedAt)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return nil, "", ErrTokenExists
		}
		return nil, "", err
	}
	tok.Scopes = scopes
	return &tok, plain, nil
}

func (s *Service) DeleteToken(ctx context.Context, userID, tokenID string) error {
	if err := s.db.Freeze.CheckWritable(); err != nil {
		return err
	}
	tag, err := s.db.Pool.Exec(ctx, `DELETE FROM api_tokens WHERE id = $1 AND user_id = $2`, tokenID, userID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrTokenNotFound
	}
	return nil
}

// --- Audit Logging ---

type clientIPCtxKey struct{}

// WithClientIP сохраняет IP-адрес клиента в контексте запроса для автоматической записи в аудит.
func WithClientIP(ctx context.Context, ip string) context.Context {
	if strings.TrimSpace(ip) == "" {
		return ctx
	}
	return context.WithValue(ctx, clientIPCtxKey{}, strings.TrimSpace(ip))
}

// ClientIPFromContext извлекает IP-адрес клиента из контекста запроса.
func ClientIPFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	if v, ok := ctx.Value(clientIPCtxKey{}).(string); ok {
		return v
	}
	return ""
}

// AuditRecord — запись журнала аудита из таблицы audit_logs.
type AuditRecord struct {
	ID            int64          `json:"id"`
	OccurredAt    time.Time      `json:"occurred_at"`
	ActorUsername string         `json:"actor_username"`
	ActorIP       string         `json:"actor_ip,omitempty"`
	Domain        string         `json:"domain"`
	Action        string         `json:"action"`
	Target        string         `json:"target"`
	Outcome       string         `json:"outcome"`
	Details       map[string]any `json:"details,omitempty"`
}

func (s *Service) ListAuditLogs(ctx context.Context, domain, actor string, limit int) ([]AuditRecord, error) {
	const maxAuditLogLimit = 2000
	if limit <= 0 {
		limit = 100
	} else if limit > maxAuditLogLimit {
		limit = maxAuditLogLimit
	}
	rows, err := s.db.Pool.Query(ctx, `
		SELECT id, occurred_at, actor_username, COALESCE(host(actor_ip), ''), domain, action, target, outcome, details
		FROM audit_logs
		WHERE ($1 = '' OR domain = $1)
		  AND ($2 = '' OR actor_username ILIKE '%' || $2 || '%')
		ORDER BY occurred_at DESC, id DESC
		LIMIT $3
	`, strings.TrimSpace(domain), strings.TrimSpace(actor), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []AuditRecord
	for rows.Next() {
		var (
			rec AuditRecord
			raw []byte
		)
		if err := rows.Scan(&rec.ID, &rec.OccurredAt, &rec.ActorUsername, &rec.ActorIP, &rec.Domain, &rec.Action, &rec.Target, &rec.Outcome, &raw); err != nil {
			return nil, err
		}
		if len(raw) > 0 {
			_ = json.Unmarshal(raw, &rec.Details)
		}
		out = append(out, rec)
	}
	if out == nil {
		out = []AuditRecord{}
	}
	return out, rows.Err()
}

func (s *Service) auditSpoolPath() string {
	if s.dataDir == "" {
		return ""
	}
	return filepath.Join(s.dataDir, "audit-spool.jsonl")
}

func (s *Service) spoolAuditRecord(rec auditSpoolRecord) error {
	spoolPath := s.auditSpoolPath()
	if spoolPath == "" {
		return errors.New("audit spool path not configured")
	}
	line, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	s.auditSpoolMu.Lock()
	defer s.auditSpoolMu.Unlock()
	if err := os.MkdirAll(filepath.Dir(spoolPath), 0o750); err != nil {
		return err
	}
	f, err := os.OpenFile(spoolPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	if _, err := f.Write(append(line, '\n')); err != nil {
		return err
	}
	s.hasSpool.Store(true)
	return nil
}

// FlushAuditSpool переносит накопленные в локальном spool-файле записи аудита в PostgreSQL.
func (s *Service) FlushAuditSpool(ctx context.Context) (int, error) {
	spoolPath := s.auditSpoolPath()
	if spoolPath == "" || s.db == nil || s.db.Pool == nil {
		return 0, nil
	}
	s.auditSpoolMu.Lock()
	defer s.auditSpoolMu.Unlock()

	raw, err := os.ReadFile(spoolPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			s.hasSpool.Store(false)
			return 0, nil
		}
		return 0, err
	}

	flushed := 0
	var remaining [][]byte
	scanner := bufio.NewScanner(bytes.NewReader(raw))
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		var rec auditSpoolRecord
		if uErr := json.Unmarshal(line, &rec); uErr != nil {
			continue // повреждённую строку не переотправляем бесконечно
		}
		if len(remaining) > 0 {
			remaining = append(remaining, append([]byte(nil), line...))
			continue
		}
		var ipVal any
		if rec.IP != "" {
			ipVal = rec.IP
		}
		_, insErr := s.db.Pool.Exec(ctx, `
			INSERT INTO audit_logs (occurred_at, actor_username, actor_ip, domain, action, target, outcome, details)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		`, rec.OccurredAt, rec.Actor, ipVal, rec.Domain, rec.Action, rec.Target, rec.Outcome, rec.DetailsRaw)
		if insErr != nil {
			remaining = append(remaining, append([]byte(nil), line...))
			continue
		}
		flushed++
	}
	if len(remaining) == 0 {
		_ = os.Remove(spoolPath)
		s.hasSpool.Store(false)
	} else {
		var out bytes.Buffer
		for _, r := range remaining {
			out.Write(r)
			out.WriteByte('\n')
		}
		_ = os.WriteFile(spoolPath, out.Bytes(), 0o600)
		s.hasSpool.Store(true)
	}
	return flushed, scanner.Err()
}

func (s *Service) RecordAudit(ctx context.Context, actor, ip, domain, action, target, outcome string, details map[string]any) {
	raw, _ := json.Marshal(details)
	ipStr := strings.TrimSpace(ip)
	if ipStr == "" {
		ipStr = ClientIPFromContext(ctx)
	}
	ipStr = strings.TrimPrefix(strings.TrimSuffix(ipStr, "]"), "[")
	var (
		ipVal any
		ipTxt string
	)
	if parsed := net.ParseIP(ipStr); parsed != nil {
		ipTxt = parsed.String()
		ipVal = ipTxt
	}
	var err error
	if s.db != nil && s.db.Pool != nil {
		_, err = s.db.Pool.Exec(ctx, `
			INSERT INTO audit_logs (actor_username, actor_ip, domain, action, target, outcome, details)
			VALUES ($1, $2, $3, $4, $5, $6, $7)
		`, actor, ipVal, domain, action, target, outcome, raw)
	} else {
		err = errors.New("database pool is unavailable")
	}
	if err != nil {
		if spoolErr := s.spoolAuditRecord(auditSpoolRecord{
			OccurredAt: time.Now().UTC(),
			Actor:      actor,
			IP:         ipTxt,
			Domain:     domain,
			Action:     action,
			Target:     target,
			Outcome:    outcome,
			DetailsRaw: raw,
		}); spoolErr != nil && s.logger != nil {
			s.logger.Warn("failed to persist audit record and spool", "domain", domain, "action", action, "db_err", err, "spool_err", spoolErr)
		} else if s.logger != nil {
			s.logger.Warn("audit DB unavailable; spooled audit record locally", "domain", domain, "action", action, "error", err)
		}
		return
	}
	if s.hasSpool.Load() {
		if _, flushErr := s.FlushAuditSpool(ctx); flushErr != nil && s.logger != nil {
			s.logger.Warn("audit spool flush error", "error", flushErr)
		}
	}
}
