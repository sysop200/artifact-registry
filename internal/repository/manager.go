package repository

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"regexp"
	"strings"
	"sync"

	"artifact-registry/internal/blobstore"
	"artifact-registry/internal/database"
	"artifact-registry/internal/events"
	"artifact-registry/internal/gpg"
	"artifact-registry/internal/security"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Manager управляет конфигурацией и жизненным циклом hosted/proxy репозиториев и таблицей format_kv.
type Manager struct {
	db       *database.DB
	blobMgr  *blobstore.Manager
	sec      *security.Service
	bus      *events.Bus
	registry *PluginRegistry
	baseURL  string
	logger   *slog.Logger

	proxyStatusProvider func(repoID uuid.UUID) *ProxyStatus
	onCacheInvalidate   func(repoID uuid.UUID)
	onRepoChanged       func(event string, repo *Repository)

	mu     sync.RWMutex
	byName map[string]*Repository
	byID   map[uuid.UUID]*Repository
}

func NewManager(
	db *database.DB,
	blobMgr *blobstore.Manager,
	sec *security.Service,
	bus *events.Bus,
	registry *PluginRegistry,
	baseURL string,
	logger *slog.Logger,
) *Manager {
	return &Manager{
		db:       db,
		blobMgr:  blobMgr,
		sec:      sec,
		bus:      bus,
		registry: registry,
		baseURL:  strings.TrimRight(baseURL, "/"),
		logger:   logger,
		byName:   make(map[string]*Repository),
		byID:     make(map[uuid.UUID]*Repository),
	}
}

func (m *Manager) SetProxyHooks(statusFn func(uuid.UUID) *ProxyStatus, invalidateFn func(uuid.UUID)) {
	m.proxyStatusProvider = statusFn
	m.onCacheInvalidate = invalidateFn
}

func (m *Manager) SetRepoChangeHook(fn func(event string, repo *Repository)) {
	m.onRepoChanged = fn
}

func (m *Manager) Registry() *PluginRegistry { return m.registry }
func (m *Manager) BaseURL() string           { return m.baseURL }

func (m *Manager) repoURL(name string) string {
	return fmt.Sprintf("%s/repository/%s/", m.baseURL, name)
}

func randomCacheToken() string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// LoadAll загружает все репозитории из PostgreSQL в кэш памяти.
func (m *Manager) LoadAll(ctx context.Context) error {
	rows, err := m.db.Pool.Query(ctx, `
		SELECT r.id, r.name, r.format, r.type, r.online, r.blob_store_id, bs.name,
		       r.routing_rule_id, r.config, r.cache_token, r.created_at, r.updated_at
		FROM repositories r
		JOIN blob_stores bs ON bs.id = r.blob_store_id
		ORDER BY r.name ASC
	`)
	if err != nil {
		return fmt.Errorf("query repositories: %w", err)
	}
	defer rows.Close()

	byName := make(map[string]*Repository)
	byID := make(map[uuid.UUID]*Repository)

	for rows.Next() {
		repo, err := m.scanRepo(rows)
		if err != nil {
			return err
		}
		byName[repo.Name] = repo
		byID[repo.ID] = repo
	}
	if err := rows.Err(); err != nil {
		return err
	}

	m.mu.Lock()
	m.byName = byName
	m.byID = byID
	m.mu.Unlock()
	m.logger.Info("repositories loaded", "count", len(byName))
	return nil
}

type rowScanner interface {
	Scan(dest ...any) error
}

func (m *Manager) scanRepo(s rowScanner) (*Repository, error) {
	var (
		r      Repository
		cfgRaw []byte
	)
	if err := s.Scan(
		&r.ID, &r.Name, &r.Format, &r.Type, &r.Online,
		&r.BlobStoreID, &r.BlobStoreName, &r.RoutingRuleID,
		&cfgRaw, &r.CacheToken, &r.CreatedAt, &r.UpdatedAt,
	); err != nil {
		return nil, err
	}
	_ = json.Unmarshal(cfgRaw, &r.Config)
	if r.Config.Proxy != nil && r.Config.Proxy.PasswordSecretID != "" {
		r.Config.Proxy.HasPassword = true
	}
	if r.Config.Mirroring != nil && r.Config.Mirroring.PasswordSecretID != "" {
		r.Config.Mirroring.HasPassword = true
	}
	r.URL = m.repoURL(r.Name)
	return &r, nil
}

func (m *Manager) cloneWithStatus(r *Repository) *Repository {
	if r == nil {
		return nil
	}
	cp := *r
	if cp.Type == TypeProxy && m.proxyStatusProvider != nil {
		cp.ProxyStatus = m.proxyStatusProvider(cp.ID)
	}
	return &cp
}

func (m *Manager) Get(name string) (*Repository, error) {
	m.mu.RLock()
	r, ok := m.byName[name]
	m.mu.RUnlock()
	if !ok {
		return nil, ErrRepositoryNotFound
	}
	return m.cloneWithStatus(r), nil
}

func (m *Manager) GetByID(id uuid.UUID) (*Repository, error) {
	m.mu.RLock()
	r, ok := m.byID[id]
	m.mu.RUnlock()
	if !ok {
		return nil, ErrRepositoryNotFound
	}
	return m.cloneWithStatus(r), nil
}

func (m *Manager) List() []Repository {
	m.mu.RLock()
	out := make([]Repository, 0, len(m.byName))
	for _, r := range m.byName {
		out = append(out, *m.cloneWithStatus(r))
	}
	m.mu.RUnlock()
	// Детерминированная сортировка по имени
	for i := 0; i < len(out); i++ {
		for j := i + 1; j < len(out); j++ {
			if out[j].Name < out[i].Name {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	return out
}

func validateRepoName(format, name string) error {
	if format == "oci" {
		if !ociRepoNameRe.MatchString(name) {
			return fmt.Errorf("%w: для формата oci допускаются только строчные буквы, цифры, точка, дефис и подчёркивание", ErrInvalidRepoName)
		}
		return nil
	}
	if !repoNameRe.MatchString(name) {
		return fmt.Errorf("%w: имя %q должно соответствовать ^[a-zA-Z0-9][a-zA-Z0-9._-]{0,199}$", ErrInvalidRepoName, name)
	}
	return nil
}

func normalizeBaseConfig(repoType string, cfg *RepositoryConfig) error {
	switch repoType {
	case TypeHosted:
		if cfg.WritePolicy == "" {
			cfg.WritePolicy = WritePolicyAllow
		}
		switch cfg.WritePolicy {
		case WritePolicyAllow, WritePolicyAllowOnce, WritePolicyDeny, WritePolicyReadOnly:
		default:
			return fmt.Errorf("%w: неизвестная политика записи %q", ErrInvalidConfiguration, cfg.WritePolicy)
		}
		cfg.Proxy = nil
		cfg.Mirroring = nil
	case TypeProxy:
		if cfg.Proxy == nil || strings.TrimSpace(cfg.Proxy.RemoteURL) == "" {
			return fmt.Errorf("%w: для proxy-репозитория обязателен remote_url", ErrInvalidConfiguration)
		}
		u, err := url.Parse(strings.TrimSpace(cfg.Proxy.RemoteURL))
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
			return fmt.Errorf("%w: некорректный remote_url %q (ожидается http:// или https:// без учётных данных в URL)", ErrInvalidConfiguration, cfg.Proxy.RemoteURL)
		}
		cfg.Proxy.RemoteURL = strings.TrimRight(strings.TrimSpace(cfg.Proxy.RemoteURL), "/")
		if cfg.Proxy.ContentMaxAgeMinutes == 0 {
			cfg.Proxy.ContentMaxAgeMinutes = 1440
		}
		if cfg.Proxy.MetadataMaxAgeMinutes == 0 {
			cfg.Proxy.MetadataMaxAgeMinutes = 1440
		}
		if cfg.Proxy.NegativeCacheTTLMinutes <= 0 {
			cfg.Proxy.NegativeCacheTTLMinutes = 1440
		}
		cfg.Mirroring = nil
	case TypeMirroring:
		if cfg.Mirroring == nil || strings.TrimSpace(cfg.Mirroring.RemoteURL) == "" {
			return fmt.Errorf("%w: для mirroring-репозитория обязателен remote_url", ErrInvalidConfiguration)
		}
		u, err := url.Parse(strings.TrimSpace(cfg.Mirroring.RemoteURL))
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
			return fmt.Errorf("%w: некорректный remote_url %q (ожидается http:// или https:// без учётных данных в URL)", ErrInvalidConfiguration, cfg.Mirroring.RemoteURL)
		}
		cfg.Mirroring.RemoteURL = strings.TrimRight(strings.TrimSpace(cfg.Mirroring.RemoteURL), "/")
		if cfg.Mirroring.SigningMode == "" {
			cfg.Mirroring.SigningMode = MirrorSignReSign
		}
		if cfg.Mirroring.SigningMode != MirrorSignUpstreamVerbatim && cfg.Mirroring.SigningMode != MirrorSignReSign {
			return fmt.Errorf("%w: неизвестный signing_mode %q (ожидается upstream_verbatim или re_sign)", ErrInvalidConfiguration, cfg.Mirroring.SigningMode)
		}
		if cfg.Mirroring.Concurrency <= 0 {
			cfg.Mirroring.Concurrency = 4
		}
		if cfg.Mirroring.Concurrency > 16 {
			cfg.Mirroring.Concurrency = 16
		}
		if cfg.Mirroring.MaxBandwidthMBps < 0 {
			cfg.Mirroring.MaxBandwidthMBps = 0
		}
		if cfg.Mirroring.KeepLastNVersions < 0 {
			cfg.Mirroring.KeepLastNVersions = 0
		}
		if inc := strings.TrimSpace(cfg.Mirroring.IncludeRegex); inc != "" {
			if _, err := regexp.Compile(inc); err != nil {
				return fmt.Errorf("%w: некорректный include_regex: %v", ErrInvalidConfiguration, err)
			}
		}
		if exc := strings.TrimSpace(cfg.Mirroring.ExcludeRegex); exc != "" {
			if _, err := regexp.Compile(exc); err != nil {
				return fmt.Errorf("%w: некорректный exclude_regex: %v", ErrInvalidConfiguration, err)
			}
		}
		if cfg.Mirroring.SigningMode == MirrorSignUpstreamVerbatim {
			if cfg.Mirroring.ExcludeDebugInfo || cfg.Mirroring.ExcludeSource ||
				strings.TrimSpace(cfg.Mirroring.IncludeRegex) != "" ||
				strings.TrimSpace(cfg.Mirroring.ExcludeRegex) != "" ||
				cfg.Mirroring.KeepLastNVersions > 0 {
				return fmt.Errorf("%w: фильтрация отдельных пакетов (exclude_debuginfo/exclude_source/regex/keep_last_n) несовместима с режимом upstream_verbatim — переключитесь в режим re_sign", ErrInvalidConfiguration)
			}
		}
		if cfg.Mirroring.VerifyUpstreamGPG && strings.TrimSpace(cfg.Mirroring.UpstreamGPGKey) == "" {
			return fmt.Errorf("%w: при включённом verify_upstream_gpg необходимо указать публичный ключ upstream_gpg_key", ErrInvalidConfiguration)
		}
		cfg.Proxy = nil
		cfg.WritePolicy = WritePolicyReadOnly
	default:
		return ErrUnsupportedRepoType
	}
	return nil
}

// Create создаёт новый hosted или proxy репозиторий, при необходимости генерируя/шифруя GPG-ключ и секреты upstream.
func (m *Manager) Create(ctx context.Context, req CreateRepositoryRequest) (*Repository, error) {
	if err := m.db.Freeze.CheckWritable(); err != nil {
		return nil, err
	}
	req.Name = strings.TrimSpace(req.Name)
	req.Format = strings.ToLower(strings.TrimSpace(req.Format))
	req.Type = strings.ToLower(strings.TrimSpace(req.Type))
	if req.BlobStoreName == "" {
		req.BlobStoreName = "default"
	}

	if req.Type != TypeHosted && req.Type != TypeProxy && req.Type != TypeMirroring {
		return nil, ErrUnsupportedRepoType
	}
	if err := validateRepoName(req.Format, req.Name); err != nil {
		return nil, err
	}
	plugin, ok := m.registry.Get(req.Format)
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrUnsupportedFormat, req.Format)
	}
	typeSupported := false
	for _, st := range plugin.Info().SupportedType {
		if st == req.Type {
			typeSupported = true
			break
		}
	}
	if !typeSupported {
		return nil, fmt.Errorf("%w: формат %s не поддерживает тип %s", ErrUnsupportedRepoType, req.Format, req.Type)
	}
	bs, err := m.blobMgr.Get(req.BlobStoreName)
	if err != nil {
		return nil, err
	}

	cfg := req.Config
	if err := normalizeBaseConfig(req.Type, &cfg); err != nil {
		return nil, err
	}
	if err := plugin.ValidateConfig(req.Type, &cfg); err != nil {
		return nil, err
	}

	// Шифруем пароль upstream (proxy или mirroring) и отслеживаем созданные секреты для отката при ошибке INSERT
	var createdSecretIDs []uuid.UUID
	cleanupCreatedSecrets := func() {
		for _, sid := range createdSecretIDs {
			_ = m.sec.DeleteSecret(ctx, sid)
		}
	}

	if req.Type == TypeProxy && req.ProxyPassword != "" {
		secID, err := m.sec.StoreSecret(ctx, "proxy-password:"+req.Name, []byte(req.ProxyPassword))
		if err != nil {
			return nil, fmt.Errorf("store proxy password: %w", err)
		}
		createdSecretIDs = append(createdSecretIDs, secID)
		cfg.Proxy.PasswordSecretID = secID.String()
		cfg.Proxy.HasPassword = true
	}
	mirrorPass := req.MirrorPassword
	if mirrorPass == "" {
		mirrorPass = req.ProxyPassword
	}
	if req.Type == TypeMirroring && mirrorPass != "" {
		secID, err := m.sec.StoreSecret(ctx, "mirror-password:"+req.Name, []byte(mirrorPass))
		if err != nil {
			cleanupCreatedSecrets()
			return nil, fmt.Errorf("store mirror password: %w", err)
		}
		createdSecretIDs = append(createdSecretIDs, secID)
		cfg.Mirroring.PasswordSecretID = secID.String()
		cfg.Mirroring.HasPassword = true
	}

	// Настройка / автогенерация GPG-ключа для hosted APT и RPM
	if err := m.provisionGPGKey(ctx, req.Name, req.Format, req.Type, &cfg, req.GPGPrivateKey, req.GPGPassphrase); err != nil {
		cleanupCreatedSecrets()
		return nil, err
	}
	for _, idStr := range []string{
		func() string {
			if cfg.APT != nil {
				return cfg.APT.GPGKeySecretID
			}
			return ""
		}(),
		func() string {
			if cfg.RPM != nil {
				return cfg.RPM.GPGKeySecretID
			}
			return ""
		}(),
	} {
		if sid, parseErr := uuid.Parse(idStr); parseErr == nil {
			createdSecretIDs = append(createdSecretIDs, sid)
		}
	}

	online := true
	if req.Online != nil {
		online = *req.Online
	}
	cacheToken := randomCacheToken()
	cfgJSON, _ := json.Marshal(cfg)

	var repo Repository
	var outCfg []byte
	err = m.db.Pool.QueryRow(ctx, `
		INSERT INTO repositories (name, format, type, online, blob_store_id, routing_rule_id, config, cache_token, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, NOW(), NOW())
		RETURNING id, name, format, type, online, blob_store_id, routing_rule_id, config, cache_token, created_at, updated_at
	`, req.Name, req.Format, req.Type, online, bs.ID(), req.RoutingRuleID, cfgJSON, cacheToken).Scan(
		&repo.ID, &repo.Name, &repo.Format, &repo.Type, &repo.Online,
		&repo.BlobStoreID, &repo.RoutingRuleID, &outCfg, &repo.CacheToken, &repo.CreatedAt, &repo.UpdatedAt,
	)
	if err != nil {
		cleanupCreatedSecrets()
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return nil, ErrRepositoryExists
		}
		return nil, fmt.Errorf("insert repository: %w", err)
	}
	repo.BlobStoreName = bs.Name()
	_ = json.Unmarshal(outCfg, &repo.Config)
	if repo.Config.Proxy != nil && repo.Config.Proxy.PasswordSecretID != "" {
		repo.Config.Proxy.HasPassword = true
	}
	if repo.Config.Mirroring != nil && repo.Config.Mirroring.PasswordSecretID != "" {
		repo.Config.Mirroring.HasPassword = true
	}
	repo.URL = m.repoURL(repo.Name)

	m.mu.Lock()
	m.byName[repo.Name] = &repo
	m.byID[repo.ID] = &repo
	m.mu.Unlock()

	if m.onRepoChanged != nil {
		m.onRepoChanged("created", &repo)
	}
	if m.bus != nil {
		m.bus.Publish("repository.created", map[string]any{"name": repo.Name, "format": repo.Format, "type": repo.Type})
	}
	return m.cloneWithStatus(&repo), nil
}

func (m *Manager) provisionGPGKey(ctx context.Context, repoName, format, repoType string, cfg *RepositoryConfig, customPriv, passphrase string) error {
	needsGPG := repoType == TypeHosted ||
		(repoType == TypeMirroring && cfg.Mirroring != nil && cfg.Mirroring.SigningMode == MirrorSignReSign)
	if !needsGPG {
		return nil
	}
	switch format {
	case "apt":
		if cfg.APT == nil {
			cfg.APT = &APTConfig{Distribution: "stable", Component: "main"}
		}
		if cfg.APT.GPGKeySecretID != "" && customPriv == "" {
			return nil
		}
		var (
			kp  *gpg.KeyPair
			err error
		)
		if strings.TrimSpace(customPriv) != "" {
			kp, err = gpg.ParsePrivateKey(customPriv, passphrase)
		} else {
			kp, err = gpg.GenerateKey(fmt.Sprintf("Artifact Registry APT - %s", repoName), fmt.Sprintf("apt-%s@localhost", repoName))
		}
		if err != nil {
			return fmt.Errorf("configure APT GPG key: %w", err)
		}
		secID, err := m.sec.StoreSecret(ctx, "apt-gpg:"+repoName, encodeGPGSecret(kp.PrivateArmored, passphrase))
		if err != nil {
			return fmt.Errorf("store APT GPG key: %w", err)
		}
		cfg.APT.GPGKeySecretID = secID.String()
		cfg.APT.GPGPublicKey = kp.PublicArmored
		cfg.APT.GPGKeyFingerprint = kp.Fingerprint

	case "rpm":
		if cfg.RPM == nil {
			cfg.RPM = &RPMConfig{GPGSign: true}
		}
		if !cfg.RPM.GPGSign && strings.TrimSpace(customPriv) == "" {
			return nil
		}
		if cfg.RPM.GPGKeySecretID != "" && strings.TrimSpace(customPriv) == "" {
			return nil
		}
		var (
			kp  *gpg.KeyPair
			err error
		)
		if strings.TrimSpace(customPriv) != "" {
			kp, err = gpg.ParsePrivateKey(customPriv, passphrase)
			cfg.RPM.GPGSign = true
		} else {
			kp, err = gpg.GenerateKey(fmt.Sprintf("Artifact Registry RPM - %s", repoName), fmt.Sprintf("rpm-%s@localhost", repoName))
		}
		if err != nil {
			return fmt.Errorf("configure RPM GPG key: %w", err)
		}
		secID, err := m.sec.StoreSecret(ctx, "rpm-gpg:"+repoName, encodeGPGSecret(kp.PrivateArmored, passphrase))
		if err != nil {
			return fmt.Errorf("store RPM GPG key: %w", err)
		}
		cfg.RPM.GPGKeySecretID = secID.String()
		cfg.RPM.GPGPublicKey = kp.PublicArmored
		cfg.RPM.GPGKeyFingerprint = kp.Fingerprint
	}
	return nil
}

// Update обновляет настройки существующего репозитория.
func (m *Manager) Update(ctx context.Context, name string, req UpdateRepositoryRequest) (*Repository, error) {
	if err := m.db.Freeze.CheckWritable(); err != nil {
		return nil, err
	}
	existing, err := m.Get(name)
	if err != nil {
		return nil, err
	}
	plugin, ok := m.registry.Get(existing.Format)
	if !ok {
		return nil, ErrUnsupportedFormat
	}

	cfg := req.Config
	// Сохраняем существующие ссылки на секреты, если новые не переданы
	if existing.Type == TypeProxy && existing.Config.Proxy != nil && cfg.Proxy != nil {
		if cfg.Proxy.PasswordSecretID == "" {
			cfg.Proxy.PasswordSecretID = existing.Config.Proxy.PasswordSecretID
		}
	}
	if existing.Type == TypeMirroring && existing.Config.Mirroring != nil && cfg.Mirroring != nil {
		if cfg.Mirroring.PasswordSecretID == "" {
			cfg.Mirroring.PasswordSecretID = existing.Config.Mirroring.PasswordSecretID
		}
	}
	if existing.Format == "apt" && existing.Config.APT != nil {
		if cfg.APT == nil {
			cfg.APT = existing.Config.APT
		} else if cfg.APT.GPGKeySecretID == "" {
			cfg.APT.GPGKeySecretID = existing.Config.APT.GPGKeySecretID
			cfg.APT.GPGPublicKey = existing.Config.APT.GPGPublicKey
			cfg.APT.GPGKeyFingerprint = existing.Config.APT.GPGKeyFingerprint
		}
	}
	if existing.Format == "rpm" && existing.Config.RPM != nil {
		if cfg.RPM == nil {
			cfg.RPM = existing.Config.RPM
		} else if cfg.RPM.GPGKeySecretID == "" {
			cfg.RPM.GPGKeySecretID = existing.Config.RPM.GPGKeySecretID
			cfg.RPM.GPGPublicKey = existing.Config.RPM.GPGPublicKey
			cfg.RPM.GPGKeyFingerprint = existing.Config.RPM.GPGKeyFingerprint
		}
	}

	if err := normalizeBaseConfig(existing.Type, &cfg); err != nil {
		return nil, err
	}
	if err := plugin.ValidateConfig(existing.Type, &cfg); err != nil {
		return nil, err
	}

	if existing.Type == TypeProxy && req.ProxyPassword != nil && *req.ProxyPassword != "" {
		if cfg.Proxy.PasswordSecretID != "" {
			sid, parseErr := uuid.Parse(cfg.Proxy.PasswordSecretID)
			if parseErr != nil {
				return nil, fmt.Errorf("invalid proxy password_secret_id: %w", parseErr)
			}
			if uerr := m.sec.UpdateSecret(ctx, sid, []byte(*req.ProxyPassword)); uerr != nil {
				return nil, fmt.Errorf("update proxy password: %w", uerr)
			}
		} else {
			sid, err := m.sec.StoreSecret(ctx, "proxy-password:"+existing.Name, []byte(*req.ProxyPassword))
			if err != nil {
				return nil, err
			}
			cfg.Proxy.PasswordSecretID = sid.String()
		}
		cfg.Proxy.HasPassword = true
	}
	var mirrorPassPtr *string
	if req.MirrorPassword != nil && *req.MirrorPassword != "" {
		mirrorPassPtr = req.MirrorPassword
	} else if req.ProxyPassword != nil && *req.ProxyPassword != "" {
		mirrorPassPtr = req.ProxyPassword
	}
	if existing.Type == TypeMirroring && mirrorPassPtr != nil {
		if cfg.Mirroring.PasswordSecretID != "" {
			sid, parseErr := uuid.Parse(cfg.Mirroring.PasswordSecretID)
			if parseErr != nil {
				return nil, fmt.Errorf("invalid mirror password_secret_id: %w", parseErr)
			}
			if uerr := m.sec.UpdateSecret(ctx, sid, []byte(*mirrorPassPtr)); uerr != nil {
				return nil, fmt.Errorf("update mirror password: %w", uerr)
			}
		} else {
			sid, err := m.sec.StoreSecret(ctx, "mirror-password:"+existing.Name, []byte(*mirrorPassPtr))
			if err != nil {
				return nil, err
			}
			cfg.Mirroring.PasswordSecretID = sid.String()
		}
		cfg.Mirroring.HasPassword = true
	}

	if req.GPGPrivateKey != nil && strings.TrimSpace(*req.GPGPrivateKey) != "" {
		if err := m.provisionGPGKey(ctx, existing.Name, existing.Format, existing.Type, &cfg, *req.GPGPrivateKey, req.GPGPassphrase); err != nil {
			return nil, err
		}
	} else if existing.Format == "rpm" && (existing.Type == TypeHosted || (existing.Type == TypeMirroring && cfg.Mirroring != nil && cfg.Mirroring.SigningMode == MirrorSignReSign)) && cfg.RPM != nil && cfg.RPM.GPGSign && cfg.RPM.GPGKeySecretID == "" {
		if err := m.provisionGPGKey(ctx, existing.Name, existing.Format, existing.Type, &cfg, "", ""); err != nil {
			return nil, err
		}
	} else if existing.Format == "apt" && existing.Type == TypeMirroring && cfg.Mirroring != nil && cfg.Mirroring.SigningMode == MirrorSignReSign && (cfg.APT == nil || cfg.APT.GPGKeySecretID == "") {
		if err := m.provisionGPGKey(ctx, existing.Name, existing.Format, existing.Type, &cfg, "", ""); err != nil {
			return nil, err
		}
	}

	online := existing.Online
	if req.Online != nil {
		online = *req.Online
	}
	routingID := existing.RoutingRuleID
	if req.ClearRouting {
		routingID = nil
	} else if req.RoutingRuleID != nil {
		routingID = req.RoutingRuleID
	}
	cfgJSON, _ := json.Marshal(cfg)

	var updated Repository
	var outCfg []byte
	err = m.db.Pool.QueryRow(ctx, `
		UPDATE repositories
		SET online = $2, routing_rule_id = $3, config = $4, updated_at = NOW()
		WHERE id = $1
		RETURNING id, name, format, type, online, blob_store_id, routing_rule_id, config, cache_token, created_at, updated_at
	`, existing.ID, online, routingID, cfgJSON).Scan(
		&updated.ID, &updated.Name, &updated.Format, &updated.Type, &updated.Online,
		&updated.BlobStoreID, &updated.RoutingRuleID, &outCfg, &updated.CacheToken, &updated.CreatedAt, &updated.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	updated.BlobStoreName = existing.BlobStoreName
	_ = json.Unmarshal(outCfg, &updated.Config)
	if updated.Config.Proxy != nil && updated.Config.Proxy.PasswordSecretID != "" {
		updated.Config.Proxy.HasPassword = true
	}
	if updated.Config.Mirroring != nil && updated.Config.Mirroring.PasswordSecretID != "" {
		updated.Config.Mirroring.HasPassword = true
	}
	updated.URL = m.repoURL(updated.Name)

	m.mu.Lock()
	m.byName[updated.Name] = &updated
	m.byID[updated.ID] = &updated
	m.mu.Unlock()

	if m.onRepoChanged != nil {
		m.onRepoChanged("updated", &updated)
	}
	if m.bus != nil {
		m.bus.Publish("repository.updated", map[string]any{"name": updated.Name, "online": updated.Online})
	}
	return m.cloneWithStatus(&updated), nil
}

// Delete удаляет репозиторий, помечая связанные блобы в soft-delete.
func (m *Manager) Delete(ctx context.Context, name string) error {
	if err := m.db.Freeze.CheckWritable(); err != nil {
		return err
	}
	existing, err := m.Get(name)
	if err != nil {
		return err
	}

	// Собираем blob_ref ассетов репозитория для мягкого удаления после каскадного DELETE
	type blobMeta struct {
		ref       string
		createdAt any
	}
	var refs []struct {
		ref       string
		createdAt string
	}
	rows, err := m.db.Pool.Query(ctx, `
		SELECT ab.blob_ref, ab.created_at::text
		FROM assets a
		JOIN asset_blobs ab ON ab.id = a.asset_blob_id
		WHERE a.repository_id = $1
	`, existing.ID)
	if err == nil {
		for rows.Next() {
			var r struct {
				ref       string
				createdAt string
			}
			if rows.Scan(&r.ref, &r.createdAt) == nil {
				refs = append(refs, r)
			}
		}
		rows.Close()
	}

	tag, err := m.db.Pool.Exec(ctx, `DELETE FROM repositories WHERE id = $1`, existing.ID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrRepositoryNotFound
	}

	// Очищаем связанные секреты
	for _, sidStr := range []string{
		func() string {
			if existing.Config.Proxy != nil {
				return existing.Config.Proxy.PasswordSecretID
			}
			return ""
		}(),
		func() string {
			if existing.Config.Mirroring != nil {
				return existing.Config.Mirroring.PasswordSecretID
			}
			return ""
		}(),
		func() string {
			if existing.Config.APT != nil {
				return existing.Config.APT.GPGKeySecretID
			}
			return ""
		}(),
		func() string {
			if existing.Config.RPM != nil {
				return existing.Config.RPM.GPGKeySecretID
			}
			return ""
		}(),
	} {
		if sid, parseErr := uuid.Parse(sidStr); parseErr == nil {
			_ = m.sec.DeleteSecret(ctx, sid)
		}
	}

	m.mu.Lock()
	delete(m.byName, existing.Name)
	delete(m.byID, existing.ID)
	m.mu.Unlock()

	// Soft-delete неиспользуемых блобов (best-effort)
	if st, err := m.blobMgr.GetByID(existing.BlobStoreID); err == nil {
		for _, item := range refs {
			if bid, ok := parseBlobRef(item.ref); ok {
				var stillUsed bool
				_ = m.db.Pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM assets a JOIN asset_blobs ab ON ab.id = a.asset_blob_id WHERE ab.blob_ref = $1)`, item.ref).Scan(&stillUsed)
				if !stillUsed {
					_ = st.SoftDelete(ctx, bid, "repository deleted: "+existing.Name)
				}
			}
		}
	}

	if m.onRepoChanged != nil {
		m.onRepoChanged("deleted", existing)
	}
	if m.bus != nil {
		m.bus.Publish("repository.deleted", map[string]any{"name": existing.Name})
	}
	return nil
}

// InvalidateCache обновляет cache_token репозитория и очищает Negative Cache / Auto-Block.
func (m *Manager) InvalidateCache(ctx context.Context, name string) (*Repository, error) {
	if err := m.db.Freeze.CheckWritable(); err != nil {
		return nil, err
	}
	existing, err := m.Get(name)
	if err != nil {
		return nil, err
	}
	newTok := randomCacheToken()
	_, err = m.db.Pool.Exec(ctx, `
		UPDATE repositories SET cache_token = $2, updated_at = NOW() WHERE id = $1
	`, existing.ID, newTok)
	if err != nil {
		return nil, err
	}

	m.mu.Lock()
	if r, ok := m.byID[existing.ID]; ok {
		r.CacheToken = newTok
	}
	m.mu.Unlock()

	if m.onCacheInvalidate != nil {
		m.onCacheInvalidate(existing.ID)
	}
	if m.bus != nil {
		m.bus.Publish("repository.cache_invalidated", map[string]any{"name": existing.Name})
	}
	return m.Get(name)
}

type gpgSecretEnvelope struct {
	PrivateKey string `json:"private_key"`
	Passphrase string `json:"passphrase,omitempty"`
}

func encodeGPGSecret(privArmored, passphrase string) []byte {
	if passphrase == "" {
		return []byte(privArmored)
	}
	raw, _ := json.Marshal(gpgSecretEnvelope{
		PrivateKey: privArmored,
		Passphrase: passphrase,
	})
	return raw
}

// GetGPGSigningKey возвращает расшифрованный приватный GPG-ключ и опциональный passphrase для подписи на лету.
func (m *Manager) GetGPGSigningKey(ctx context.Context, repo *Repository) (string, string, error) {
	var secIDStr string
	switch repo.Format {
	case "apt":
		if repo.Config.APT != nil {
			secIDStr = repo.Config.APT.GPGKeySecretID
		}
	case "rpm":
		if repo.Config.RPM != nil {
			secIDStr = repo.Config.RPM.GPGKeySecretID
		}
	}
	if secIDStr == "" {
		return "", "", ErrGPGKeyNotConfigured
	}
	sid, err := uuid.Parse(secIDStr)
	if err != nil {
		return "", "", ErrGPGKeyNotConfigured
	}
	plain, err := m.sec.GetSecret(ctx, sid)
	if err != nil {
		return "", "", err
	}
	trimmed := strings.TrimSpace(string(plain))
	if strings.HasPrefix(trimmed, "{") {
		var env gpgSecretEnvelope
		if err := json.Unmarshal([]byte(trimmed), &env); err == nil && env.PrivateKey != "" {
			return env.PrivateKey, env.Passphrase, nil
		}
	}
	return string(plain), "", nil
}

// GetGPGPrivateKey возвращает расшифрованный ASCII-armored приватный GPG-ключ репозитория.
func (m *Manager) GetGPGPrivateKey(ctx context.Context, repo *Repository) (string, error) {
	priv, _, err := m.GetGPGSigningKey(ctx, repo)
	return priv, err
}

// GetGPGPublicKey возвращает публичный ASCII-armored GPG-ключ репозитория.
func (m *Manager) GetGPGPublicKey(repo *Repository) (string, error) {
	switch repo.Format {
	case "apt":
		if repo.Config.APT != nil && repo.Config.APT.GPGPublicKey != "" {
			return repo.Config.APT.GPGPublicKey, nil
		}
	case "rpm":
		if repo.Config.RPM != nil && repo.Config.RPM.GPGPublicKey != "" {
			return repo.Config.RPM.GPGPublicKey, nil
		}
	}
	return "", ErrGPGKeyNotConfigured
}

// GetProxyPassword возвращает расшифрованный пароль upstream для proxy-репозитория.
func (m *Manager) GetProxyPassword(ctx context.Context, repo *Repository) (string, error) {
	if repo.Config.Proxy == nil || repo.Config.Proxy.PasswordSecretID == "" {
		return "", nil
	}
	sid, err := uuid.Parse(repo.Config.Proxy.PasswordSecretID)
	if err != nil {
		return "", nil
	}
	plain, err := m.sec.GetSecret(ctx, sid)
	if err != nil {
		return "", err
	}
	return string(plain), nil
}

// GetMirrorPassword возвращает расшифрованный пароль upstream для mirroring-репозитория.
func (m *Manager) GetMirrorPassword(ctx context.Context, repo *Repository) (string, error) {
	if repo.Config.Mirroring == nil || repo.Config.Mirroring.PasswordSecretID == "" {
		return "", nil
	}
	sid, err := uuid.Parse(repo.Config.Mirroring.PasswordSecretID)
	if err != nil {
		return "", nil
	}
	plain, err := m.sec.GetSecret(ctx, sid)
	if err != nil {
		return "", err
	}
	return string(plain), nil
}

// --- format_kv helpers (кэш APT control, RPM XML и др.) ---

func (m *Manager) SetKV(ctx context.Context, repoID uuid.UUID, category, key, value string) error {
	_, err := m.db.Pool.Exec(ctx, `
		INSERT INTO format_kv (repository_id, category, key, value, created_at, updated_at)
		VALUES ($1, $2, $3, $4, NOW(), NOW())
		ON CONFLICT (repository_id, category, key)
		DO UPDATE SET value = EXCLUDED.value, updated_at = NOW()
	`, repoID, category, key, value)
	return err
}

func (m *Manager) GetKV(ctx context.Context, repoID uuid.UUID, category, key string) (string, bool, error) {
	var val string
	err := m.db.Pool.QueryRow(ctx, `
		SELECT value FROM format_kv WHERE repository_id = $1 AND category = $2 AND key = $3
	`, repoID, category, key).Scan(&val)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", false, nil
		}
		return "", false, err
	}
	return val, true, nil
}

func (m *Manager) DeleteKV(ctx context.Context, repoID uuid.UUID, category, key string) error {
	_, err := m.db.Pool.Exec(ctx, `
		DELETE FROM format_kv WHERE repository_id = $1 AND category = $2 AND key = $3
	`, repoID, category, key)
	return err
}

func (m *Manager) ListKV(ctx context.Context, repoID uuid.UUID, category string) ([]KVEntry, error) {
	rows, err := m.db.Pool.Query(ctx, `
		SELECT repository_id, category, key, value
		FROM format_kv
		WHERE repository_id = $1 AND category = $2
		ORDER BY key ASC
	`, repoID, category)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []KVEntry
	for rows.Next() {
		var e KVEntry
		if err := rows.Scan(&e.RepositoryID, &e.Category, &e.Key, &e.Value); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}
