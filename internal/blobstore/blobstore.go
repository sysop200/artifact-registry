package blobstore

import (
	"context"
	"errors"
	"io"
	"time"

	"github.com/google/uuid"
)

var (
	ErrNotFound         = errors.New("blob not found")
	ErrStoreNotFound    = errors.New("blob store not found")
	ErrStoreExists      = errors.New("blob store already exists")
	ErrStoreInUse       = errors.New("blob store is referenced by repositories")
	ErrDigestMismatch   = errors.New("blob digest mismatch")
	ErrUploadNotFound   = errors.New("upload session not found")
	ErrInvalidOffset    = errors.New("invalid chunk upload offset")
	ErrInvalidStoreType = errors.New("unsupported blob store type")
	ErrQuotaExceeded    = errors.New("blob store quota exceeded")
)

const (
	TypeFile = "file"
	TypeS3   = "s3" // Зарезервировано для Фазы 5 (v2)
)

// BlobID идентифицирует блоб и его дату создания (для date-based пути content/yyyy/MM/dd/HH/mm/<uuid>).
type BlobID struct {
	ID        string    `json:"id"`
	CreatedAt time.Time `json:"created_at"`
}

// BlobHeaders — метаданные при записи блоба.
type BlobHeaders struct {
	BlobName       string `json:"blob_name"`
	ContentType    string `json:"content_type"`
	RepositoryName string `json:"repository_name"`
	CreatedBy      string `json:"created_by"`
	CreatedByIP    string `json:"created_by_ip"`
}

// Checksums содержит вычисленные потоково контрольные суммы.
type Checksums struct {
	MD5    string `json:"md5"`
	SHA1   string `json:"sha1"`
	SHA256 string `json:"sha256"`
	SHA512 string `json:"sha512"`
}

// BlobInfo описывает сохранённый блоб и его метаданные.
type BlobInfo struct {
	BlobID        BlobID      `json:"blob_id"`
	Size          int64       `json:"size"`
	Checksums     Checksums   `json:"checksums"`
	Headers       BlobHeaders `json:"headers"`
	Deleted       bool        `json:"deleted"`
	DeletedReason string      `json:"deleted_reason,omitempty"`
	DeletedAt     *time.Time  `json:"deleted_at,omitempty"`
}

// CompactStats — результат выполнения задачи уплотнения (Compact).
type CompactStats struct {
	Scanned      int64 `json:"scanned"`
	Deleted      int64 `json:"deleted"`
	Undeleted    int64 `json:"undeleted"`
	ReclaimedB   int64 `json:"reclaimed_bytes"`
	ErrorsCount  int64 `json:"errors_count"`
}

// Metrics — текущие метрики BlobStore.
type Metrics struct {
	BlobCount      int64     `json:"blob_count"`
	TotalSizeBytes int64     `json:"total_size_bytes"`
	AvailableBytes int64     `json:"available_bytes"`
	UploadBytes    int64     `json:"upload_bytes"`
	DownloadBytes  int64     `json:"download_bytes"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// SoftQuotaConfig — мягкая квота хранилища.
type SoftQuotaConfig struct {
	Type  string `json:"type,omitempty"`  // "" | "spaceUsedQuota" | "spaceRemainingQuota"
	Limit int64  `json:"limit,omitempty"` // байты
}

// QuotaStatus — статус соблюдения мягкой квоты.
type QuotaStatus struct {
	BlobStoreName string `json:"blob_store_name"`
	IsViolation   bool   `json:"is_violation"`
	Message       string `json:"message,omitempty"`
	QuotaType     string `json:"quota_type,omitempty"`
	LimitBytes    int64  `json:"limit_bytes,omitempty"`
	CurrentBytes  int64  `json:"current_bytes,omitempty"`
}

// SoftDeletedEntry — запись в индексе мягко удалённых блобов.
type SoftDeletedEntry struct {
	RecordID      int64
	BlobStoreID   uuid.UUID
	BlobID        string
	DatePathRef   time.Time
	DeletedReason string
	DeletedAt     time.Time
}

// SoftDeleteIndex абстрагирует таблицу soft_deleted_blobs (БД или in-memory в тестах).
type SoftDeleteIndex interface {
	Add(ctx context.Context, storeID uuid.UUID, blobID BlobID, reason string) error
	Remove(ctx context.Context, storeID uuid.UUID, blobID string) error
	ListOlderThan(ctx context.Context, storeID uuid.UUID, cutoff time.Time, limit int) ([]SoftDeletedEntry, error)
}

// CheckInUseFunc проверяет по БД, ссылается ли какой-либо ассет на данный blobID.
type CheckInUseFunc func(ctx context.Context, blobID string) (bool, error)

// BlobStore — единый интерфейс бинарного хранилища (v1: FileBlobStore, v2: S3BlobStore).
type BlobStore interface {
	ID() uuid.UUID
	Name() string
	Type() string
	Create(ctx context.Context, r io.Reader, headers BlobHeaders) (*BlobInfo, error)
	Open(ctx context.Context, blobID BlobID) (io.ReadCloser, *BlobInfo, error)
	OpenRange(ctx context.Context, blobID BlobID, offset, length int64) (io.ReadCloser, *BlobInfo, error)
	Stat(ctx context.Context, blobID BlobID) (*BlobInfo, error)
	SoftDelete(ctx context.Context, blobID BlobID, reason string) error
	Undelete(ctx context.Context, blobID BlobID) error
	HardDelete(ctx context.Context, blobID BlobID) error
	Compact(ctx context.Context, olderThan time.Duration, inUse CheckInUseFunc) (*CompactStats, error)
	Metrics(ctx context.Context) (*Metrics, error)
	QuotaStatus(ctx context.Context) (*QuotaStatus, error)
}

// ChunkedUploader — опциональный интерфейс потоковых многочастевых загрузок (для Docker / OCI).
type ChunkedUploader interface {
	InitUpload(ctx context.Context) (uploadID string, err error)
	AppendUpload(ctx context.Context, uploadID string, expectedOffset int64, r io.Reader) (newSize int64, err error)
	CompleteUpload(ctx context.Context, uploadID string, expectedSHA256 string, headers BlobHeaders) (*BlobInfo, error)
	AbortUpload(ctx context.Context, uploadID string) error
}

// StoreConfigRecord — представление конфигурации BlobStore в БД и REST API.
type StoreConfigRecord struct {
	ID        uuid.UUID       `json:"id"`
	Name      string          `json:"name"`
	Type      string          `json:"type"`
	Path      string          `json:"path,omitempty"`
	SoftQuota SoftQuotaConfig `json:"soft_quota"`
	Metrics   *Metrics        `json:"metrics,omitempty"`
	Quota     *QuotaStatus    `json:"quota_status,omitempty"`
	CreatedAt time.Time       `json:"created_at"`
	UpdatedAt time.Time       `json:"updated_at"`
}
