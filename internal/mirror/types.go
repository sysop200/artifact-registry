package mirror

import (
	"context"
	"errors"
	"time"

	"artifact-registry/internal/repository"

	"github.com/google/uuid"
)

var (
	ErrAlreadyRunning          = errors.New("синхронизация этого репозитория уже выполняется")
	ErrTooManyConcurrentSyncs  = errors.New("превышен лимит одновременных синхронизаций зеркал, повторите позже")
	ErrNotMirroringRepo        = errors.New("операция доступна только для репозиториев типа mirroring")
	ErrUnsupportedMirrorFormat = errors.New("формат репозитория пока не поддерживает mirroring (поддерживаются rpm и apt)")
	ErrDiskQuotaExceeded       = errors.New("недостаточно свободного места или превышена квота BlobStore")
	ErrChecksumMismatch        = errors.New("контрольная сумма загруженного пакета не совпадает с индексом upstream")
	ErrUpstreamGPGVerifyFailed = errors.New("ошибка проверки GPG-подписи upstream-репозитория")
	ErrNotRunning              = errors.New("активная синхронизация для данного репозитория не найдена")
)

const (
	StatusRunning   = "running"
	StatusCompleted = "completed"
	StatusFailed    = "failed"
	StatusCancelled = "cancelled"

	ModeSync   = "sync"
	ModeDryRun = "dry_run"
)

// PackageEntry описывает один пакет, обнаруженный в индексе upstream-репозитория.
type PackageEntry struct {
	Path        string
	RemoteURL   string
	Kind        string
	ContentType string
	SHA256      string
	SHA1        string
	Size        int64
	Name        string
	Version     string
	Arch        string
	Component   string
	Coord       *repository.ComponentCoord
	Attributes  map[string]any
}

// MetadataFile описывает оригинальный файл метаданных upstream для режима upstream_verbatim.
type MetadataFile struct {
	Path        string
	Data        []byte
	ContentType string
	Kind        string
}

// DiscoveryResult — результат разбора индексов upstream до сравнения с локальной БД.
type DiscoveryResult struct {
	Packages         []PackageEntry
	MetadataFiles    []MetadataFile
	TotalRawPackages int
	FilteredOut      int
}

// SyncRun — запись об одном запуске синхронизации или Dry-Run (таблица mirror_sync_runs).
type SyncRun struct {
	ID              uuid.UUID      `json:"id"`
	RepositoryID    uuid.UUID      `json:"repository_id"`
	RepositoryName  string         `json:"repository_name"`
	Format          string         `json:"format"`
	Mode            string         `json:"mode"`
	Trigger         string         `json:"trigger"`
	TriggeredBy     string         `json:"triggered_by"`
	Status          string         `json:"status"`
	Phase           string         `json:"phase"`
	TotalPackages   int            `json:"total_packages"`
	ToDownload      int            `json:"to_download"`
	Downloaded      int            `json:"downloaded"`
	Skipped         int            `json:"skipped"`
	Pruned          int            `json:"pruned"`
	FailedCount     int            `json:"failed_count"`
	TotalBytes      int64          `json:"total_bytes"`
	DownloadedBytes int64          `json:"downloaded_bytes"`
	AvailableBytes  int64          `json:"available_bytes,omitempty"`
	BytesPerSec     int64          `json:"bytes_per_sec,omitempty"`
	Active          bool           `json:"active"`
	ErrorMessage    string         `json:"error_message,omitempty"`
	Details         map[string]any `json:"details,omitempty"`
	StartedAt       time.Time      `json:"started_at"`
	FinishedAt      *time.Time     `json:"finished_at,omitempty"`
}

// DryRunResult — результат предварительной оценки объёма зеркалирования без скачивания пакетов.
type DryRunResult struct {
	RepositoryName        string   `json:"repository_name"`
	Format                string   `json:"format"`
	SigningMode           string   `json:"signing_mode"`
	RemoteURL             string   `json:"remote_url"`
	TotalUpstreamPackages int      `json:"total_upstream_packages"`
	FilteredOut           int      `json:"filtered_out"`
	MatchingPackages      int      `json:"matching_packages"`
	ToDownloadCount       int      `json:"to_download_count"`
	AlreadyCachedCount    int      `json:"already_cached_count"`
	ToPruneCount          int      `json:"to_prune_count"`
	ToDownloadBytes       int64    `json:"to_download_bytes"`
	AvailableBytes        int64    `json:"available_bytes"`
	EnoughSpace           bool     `json:"enough_space"`
	Warning               string   `json:"warning,omitempty"`
	SampleToDownload      []string `json:"sample_to_download,omitempty"`
}

// Driver — формат-специфичный драйвер зеркалирования (RPM, APT и др.).
type Driver interface {
	Format() string
	Discover(ctx context.Context, repo *repository.Repository, fetcher *Fetcher) (*DiscoveryResult, error)
	// ParseDownloadedPackage потоково обогащает метаданные скачанного пакета по пути к временному файлу.
	ParseDownloadedPackage(ctx context.Context, repo *repository.Repository, entry PackageEntry, filePath string) (*repository.ComponentCoord, map[string]any, any, error)
	// OnPackageStored вызывается после сохранения ассета в ContentService (например, для кэширования XML/stanza под re_sign).
	OnPackageStored(ctx context.Context, repo *repository.Repository, entry PackageEntry, ab *repository.AssetWithBlob, parsedMeta any) error
}
