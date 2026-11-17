package storage

import (
	"context"
	"errors"
	"io"
)

var (
	// ErrBlobNotFound возвращается, если файл с указанным SHA256 не найден в хранилище.
	ErrBlobNotFound = errors.New("blob not found in storage")
	// ErrHashMismatch возвращается при несоответствии рассчитанного SHA-256 ожидаемому.
	ErrHashMismatch = errors.New("calculated sha256 does not match expected hash")
)

// BlobStore — интерфейс для потокового хранения бинарных данных.
type BlobStore interface {
	// Put сохраняет поток данных. Если expectedSHA256 пуст, хэш рассчитывается на лету.
	// Возвращает рассчитанный SHA-256, MD5, размер в байтах или ошибку.
	Put(ctx context.Context, r io.Reader, expectedSHA256 string) (sha256Hex string, md5Hex string, size int64, err error)

	// Get открывает поток на чтение блоба по его SHA-256 хэшу.
	Get(ctx context.Context, sha256Hex string) (io.ReadCloser, int64, error)

	// Exists проверяет физическое присутствие блоба в хранилище.
	Exists(ctx context.Context, sha256Hex string) (bool, error)

	// Delete удаляет блоб из постоянного хранилища.
	Delete(ctx context.Context, sha256Hex string) error
}
