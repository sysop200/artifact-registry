package repository

import (
	"errors"
	"regexp"
	"time"

	"artifact-registry/internal/blobstore"

	"github.com/google/uuid"
)

const (
	TypeHosted    = "hosted"
	TypeProxy     = "proxy"
	TypeMirroring = "mirroring"

	MirrorSignUpstreamVerbatim = "upstream_verbatim"
	MirrorSignReSign           = "re_sign"

	WritePolicyAllow     = "ALLOW"
	WritePolicyAllowOnce = "ALLOW_ONCE"
	WritePolicyDeny      = "DENY"
	WritePolicyReadOnly  = "READ_ONLY"

	DispositionInline     = "INLINE"
	DispositionAttachment = "ATTACHMENT"
)

var (
	repoNameRe    = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,199}$`)
	ociRepoNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,127}$`)

	ErrRepositoryNotFound   = errors.New("репозиторий не найден")
	ErrRepositoryExists     = errors.New("репозиторий с таким именем уже существует")
	ErrInvalidRepoName      = errors.New("некорректное имя репозитория")
	ErrUnsupportedFormat    = errors.New("неподдерживаемый формат репозитория")
	ErrUnsupportedRepoType  = errors.New("поддерживаются только типы репозиториев hosted, proxy и mirroring")
	ErrRepositoryOffline    = errors.New("репозиторий отключён (offline)")
	ErrWriteDenied          = errors.New("запись в данный репозиторий запрещена политикой")
	ErrAssetAlreadyExists   = errors.New("артефакт уже существует (политика ALLOW_ONCE запрещает перезапись)")
	ErrAssetNotFound        = errors.New("артефакт не найден")
	ErrComponentNotFound    = errors.New("компонент не найден")
	ErrInvalidPath          = errors.New("некорректный путь артефакта")
	ErrUpstreamUnavailable  = errors.New("внешний upstream-репозиторий недоступен")
	ErrGPGKeyNotConfigured  = errors.New("GPG-ключ подписи не настроен для данного репозитория")
	ErrInvalidConfiguration = errors.New("некорректная конфигурация репозитория")
	ErrQuotaExceeded        = errors.New("превышена квота хранилища BlobStore")
	ErrPayloadTooLarge      = errors.New("размер загружаемого артефакта превышает допустимый лимит")
)

// ProxyConfig задаёт настройки proxy-репозитория (TTL, Negative Cache, Auto-Block, Auth).
type ProxyConfig struct {
	RemoteURL               string `json:"remote_url"`
	ContentMaxAgeMinutes    int    `json:"content_max_age_minutes,omitempty"`
	MetadataMaxAgeMinutes   int    `json:"metadata_max_age_minutes,omitempty"`
	NegativeCacheEnabled    bool   `json:"negative_cache_enabled,omitempty"`
	NegativeCacheTTLMinutes int    `json:"negative_cache_ttl_minutes,omitempty"`
	AutoBlock               bool   `json:"auto_block,omitempty"`
	Blocked                 bool   `json:"blocked,omitempty"`
	AuthType                string `json:"auth_type,omitempty"`          // "" | "basic" | "bearer"
	Username                string `json:"username,omitempty"`
	PasswordSecretID        string `json:"password_secret_id,omitempty"` // UUID в таблице secrets
	HasPassword             bool   `json:"has_password,omitempty"`
}

// APTConfig задаёт настройки формата APT (Debian/Ubuntu/Kali).
type APTConfig struct {
	Distribution      string   `json:"distribution,omitempty"`
	Component         string   `json:"component,omitempty"`
	Subpaths          []string `json:"subpaths,omitempty"`
	Flat              bool     `json:"flat,omitempty"`
	GPGKeySecretID    string   `json:"gpg_key_secret_id,omitempty"`
	GPGPublicKey      string   `json:"gpg_public_key,omitempty"`
	GPGKeyFingerprint string   `json:"gpg_key_fingerprint,omitempty"`
}

// RPMConfig задаёт настройки формата RPM (YUM/DNF).
type RPMConfig struct {
	RepodataDepth     int      `json:"repodata_depth,omitempty"`
	Subpaths          []string `json:"subpaths,omitempty"`
	GPGSign           bool     `json:"gpg_sign,omitempty"`
	GPGKeySecretID    string   `json:"gpg_key_secret_id,omitempty"`
	GPGPublicKey      string   `json:"gpg_public_key,omitempty"`
	GPGKeyFingerprint string   `json:"gpg_key_fingerprint,omitempty"`
}

// RawConfig задаёт настройки формата Raw.
type RawConfig struct {
	ContentDisposition string `json:"content_disposition,omitempty"` // INLINE | ATTACHMENT
	RedirectIndex      bool   `json:"redirect_index,omitempty"`
}

// OCIConfig задаёт настройки единого формата Docker / OCI.
type OCIConfig struct {
	HTTPPort       int    `json:"http_port,omitempty"`
	HTTPSPort      int    `json:"https_port,omitempty"`
	ForceBasicAuth bool   `json:"force_basic_auth,omitempty"`
	IndexType      string `json:"index_type,omitempty"` // "" | "REGISTRY" | "HUB"
}

// Maven2Config задаёт настройки формата Maven 2 (GAV / SNAPSHOT).
type Maven2Config struct {
	VersionPolicy string `json:"version_policy,omitempty"` // RELEASE | SNAPSHOT | MIXED
	LayoutPolicy  string `json:"layout_policy,omitempty"`  // STRICT | PERMISSIVE
}

// MirroringConfig задаёт настройки полного зеркалирования удалённого репозитория (RPM / APT).
type MirroringConfig struct {
	RemoteURL         string   `json:"remote_url"`
	AuthType          string   `json:"auth_type,omitempty"`           // "" | "basic" | "bearer"
	Username          string   `json:"username,omitempty"`
	PasswordSecretID  string   `json:"password_secret_id,omitempty"`  // UUID в таблице secrets
	HasPassword       bool     `json:"has_password,omitempty"`
	SigningMode       string   `json:"signing_mode,omitempty"`        // "upstream_verbatim" | "re_sign"
	Prune             bool     `json:"prune,omitempty"`               // удалять пакеты, исчезнувшие из upstream
	Concurrency       int      `json:"concurrency,omitempty"`         // потоки загрузки (1..16, default 4)
	MaxBandwidthMBps  int      `json:"max_bandwidth_mbps,omitempty"`  // лимит скорости МБ/с (0 = без лимита)
	ContinueOnError   bool     `json:"continue_on_error,omitempty"`   // пропускать единичные битые файлы
	VerifyUpstreamGPG bool     `json:"verify_upstream_gpg,omitempty"` // проверять GPG-подпись upstream
	UpstreamGPGKey    string   `json:"upstream_gpg_key,omitempty"`    // публичный GPG-ключ upstream (ASCII-armored)
	Architectures     []string `json:"architectures,omitempty"`       // фильтр архитектур (x86_64, noarch, amd64, all...)
	Components        []string `json:"components,omitempty"`          // APT компоненты (main, contrib, non-free...)
	ExcludeDebugInfo  bool     `json:"exclude_debuginfo,omitempty"`   // исключить *-debuginfo*, *-dbgsym*
	ExcludeSource     bool     `json:"exclude_source,omitempty"`      // исключить *.src.rpm / source
	IncludeRegex      string   `json:"include_regex,omitempty"`       // опциональный RE2 фильтр включения
	ExcludeRegex      string   `json:"exclude_regex,omitempty"`       // опциональный RE2 фильтр исключения
	KeepLastNVersions int      `json:"keep_last_n_versions,omitempty"` // 0 = все; >0 = N последних версий пакета
}

// RepositoryConfig хранится в столбце repositories.config (JSONB).
type RepositoryConfig struct {
	WritePolicy                 string           `json:"write_policy,omitempty"`
	StrictContentTypeValidation bool             `json:"strict_content_type_validation,omitempty"`
	Raw                         *RawConfig       `json:"raw,omitempty"`
	Proxy                       *ProxyConfig     `json:"proxy,omitempty"`
	Mirroring                   *MirroringConfig `json:"mirroring,omitempty"`
	APT                         *APTConfig       `json:"apt,omitempty"`
	RPM                         *RPMConfig       `json:"rpm,omitempty"`
	OCI                         *OCIConfig       `json:"oci,omitempty"`
	Maven2                      *Maven2Config    `json:"maven2,omitempty"`
}

// ProxyStatus отражает текущее runtime-состояние Auto-Block для proxy-репозитория.
type ProxyStatus struct {
	AutoBlocked       bool       `json:"auto_blocked"`
	ConsecutiveErrors int        `json:"consecutive_errors"`
	LastError         string     `json:"last_error,omitempty"`
	BlockedUntil      *time.Time `json:"blocked_until,omitempty"`
}

// Repository — доменная модель репозитория (hosted или proxy).
type Repository struct {
	ID            uuid.UUID        `json:"id"`
	Name          string           `json:"name"`
	Format        string           `json:"format"`
	Type          string           `json:"type"`
	Online        bool             `json:"online"`
	BlobStoreID   uuid.UUID        `json:"blob_store_id"`
	BlobStoreName string           `json:"blob_store_name"`
	RoutingRuleID *uuid.UUID       `json:"routing_rule_id,omitempty"`
	Config        RepositoryConfig `json:"config"`
	CacheToken    string           `json:"cache_token"`
	URL           string           `json:"url"`
	ProxyStatus   *ProxyStatus     `json:"proxy_status,omitempty"`
	CreatedAt     time.Time        `json:"created_at"`
	UpdatedAt     time.Time        `json:"updated_at"`
}

// CreateRepositoryRequest — входная структура создания репозитория (включая опциональные секреты).
type CreateRepositoryRequest struct {
	Name          string           `json:"name"`
	Format        string           `json:"format"`
	Type          string           `json:"type"`
	Online        *bool            `json:"online,omitempty"`
	BlobStoreName string           `json:"blob_store_name,omitempty"`
	RoutingRuleID *uuid.UUID       `json:"routing_rule_id,omitempty"`
	Config         RepositoryConfig `json:"config,omitempty"`
	ProxyPassword  string           `json:"proxy_password,omitempty"`
	MirrorPassword string           `json:"mirror_password,omitempty"`
	GPGPrivateKey  string           `json:"gpg_private_key,omitempty"`
	GPGPassphrase  string           `json:"gpg_passphrase,omitempty"`
}

// UpdateRepositoryRequest — обновление настроек существующего репозитория.
type UpdateRepositoryRequest struct {
	Online         *bool            `json:"online,omitempty"`
	RoutingRuleID  *uuid.UUID       `json:"routing_rule_id,omitempty"`
	ClearRouting   bool             `json:"clear_routing_rule,omitempty"`
	Config         RepositoryConfig `json:"config,omitempty"`
	ProxyPassword  *string          `json:"proxy_password,omitempty"`
	MirrorPassword *string          `json:"mirror_password,omitempty"`
	GPGPrivateKey  *string          `json:"gpg_private_key,omitempty"`
	GPGPassphrase  string           `json:"gpg_passphrase,omitempty"`
}

// ComponentCoord задаёт координаты компонента при сохранении ассета.
type ComponentCoord struct {
	Namespace         string
	Name              string
	Version           string
	NormalizedVersion string
	BaseVersion       string
	Kind              string
	Prerelease        bool
	Attributes        map[string]any
}

// Component — модель компонента из таблицы components.
type Component struct {
	ID                uuid.UUID      `json:"id"`
	RepositoryID      uuid.UUID      `json:"repository_id"`
	RepositoryName    string         `json:"repository_name,omitempty"`
	Format            string         `json:"format"`
	Namespace         string         `json:"namespace"`
	Name              string         `json:"name"`
	Version           string         `json:"version"`
	NormalizedVersion string         `json:"normalized_version"`
	BaseVersion       string         `json:"base_version"`
	Kind              string         `json:"kind"`
	Prerelease        bool           `json:"prerelease"`
	Attributes        map[string]any `json:"attributes"`
	EntityVersion     int64          `json:"entity_version"`
	Assets            []Asset        `json:"assets,omitempty"`
	CreatedAt         time.Time      `json:"created_at"`
	UpdatedAt         time.Time      `json:"updated_at"`
}

// AssetBlob — метаданные бинарного блоба в таблице asset_blobs.
type AssetBlob struct {
	ID          uuid.UUID           `json:"id"`
	BlobStoreID uuid.UUID           `json:"blob_store_id"`
	BlobRef     string              `json:"blob_ref"`
	BlobSize    int64               `json:"blob_size"`
	ContentType string              `json:"content_type"`
	Checksums   blobstore.Checksums `json:"checksums"`
	CreatedBy   string              `json:"created_by"`
	CreatedByIP string              `json:"created_by_ip,omitempty"`
	CreatedAt   time.Time           `json:"created_at"`
}

// Asset — модель файла/артефакта из таблицы assets.
type Asset struct {
	ID             uuid.UUID            `json:"id"`
	RepositoryID   uuid.UUID            `json:"repository_id"`
	RepositoryName string               `json:"repository_name,omitempty"`
	Format         string               `json:"format,omitempty"`
	ComponentID    *uuid.UUID           `json:"component_id,omitempty"`
	AssetBlobID    *uuid.UUID           `json:"asset_blob_id,omitempty"`
	Path           string               `json:"path"`
	Kind           string               `json:"kind"`
	BlobSize       int64                `json:"blob_size"`
	ContentType    string               `json:"content_type,omitempty"`
	Checksums      *blobstore.Checksums `json:"checksums,omitempty"`
	Attributes     map[string]any       `json:"attributes"`
	DownloadURL    string               `json:"download_url,omitempty"`
	LastDownloaded *time.Time           `json:"last_downloaded,omitempty"`
	CreatedAt      time.Time            `json:"created_at"`
	UpdatedAt      time.Time            `json:"updated_at"`
}

// AssetWithBlob объединяет ассет и связанный AssetBlob (с разбором BlobID для чтения из BlobStore).
type AssetWithBlob struct {
	Asset Asset
	Blob  AssetBlob
}

// BrowseNode — узел иерархического дерева обзора репозитория.
type BrowseNode struct {
	ID          int64      `json:"id"`
	ParentID    int64      `json:"parent_id"`
	DisplayName string     `json:"display_name"`
	RequestPath string     `json:"request_path"`
	IsLeaf      bool       `json:"is_leaf"`
	ComponentID *uuid.UUID `json:"component_id,omitempty"`
	AssetID     *uuid.UUID `json:"asset_id,omitempty"`
	PackageURL  string     `json:"package_url,omitempty"`
}

// Snippet описывает готовую команду подключения/установки для Web UI.
type Snippet struct {
	Title    string `json:"title"`
	Language string `json:"language"`
	Command  string `json:"command"`
}

// FormatInfo описывает метаданные зарегистрированного плагина формата.
type FormatInfo struct {
	Name          string   `json:"name"`
	DisplayName   string   `json:"display_name"`
	SupportedType []string `json:"supported_types"`
	SupportsGPG   bool     `json:"supports_gpg"`
}
