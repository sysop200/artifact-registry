package storage

import (
	"context"
	"errors"
	"io"
	"time"
)

var (
	// ErrBlobNotFound возвращается при отсутствии блоба в хранилище.
	ErrBlobNotFound = errors.New("blob not found")
	// ErrHashMismatch возвращается при несовпадении вычисленного SHA-256 с ожидаемым.
	ErrHashMismatch = errors.New("sha256 hash mismatch")
)

// BlobInfo описывает метаданные физического файла в CAS-хранилище для сборщика мусора.
type BlobInfo struct {
	SHA256  string
	Size    int64
	ModTime time.Time
}

// BlobStore определяет контракт контентно-адресуемого хранилища артефактов (CAS).
type BlobStore interface {
	// Put потоково сохраняет данные, вычисляет SHA-256 и MD5 и проверяет expectedSHA256 (если передан).
	Put(ctx context.Context, r io.Reader, expectedSHA256 string) (sha256Hex string, md5Hex string, sizeBytes int64, err error)

	// Get открывает поток чтения блоба по его SHA-256.
	Get(ctx context.Context, sha256Hex string) (io.ReadCloser, int64, error)

	// Exists проверяет наличие блоба в хранилище.
	Exists(ctx context.Context, sha256Hex string) (bool, error)

	// Delete удаляет физический блоб из хранилища по его SHA-256.
	Delete(ctx context.Context, sha256Hex string) error

	// ListBlobs возвращает список всех физических блобов в хранилище для Mark-and-Sweep GC.
	ListBlobs(ctx context.Context) ([]BlobInfo, error)
}
