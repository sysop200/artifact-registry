package domain

import (
	"time"

	"github.com/google/uuid"
)

// Artifact описывает метаданные физического бинарного блоба.
type Artifact struct {
	ID          uuid.UUID `json:"id"`
	SHA256      string    `json:"sha256"`
	MD5         string    `json:"md5"`
	SizeBytes   int64     `json:"size_bytes"`
	StoragePath string    `json:"storage_path"`
	IsImmutable bool      `json:"is_immutable"`
	CreatedAt   time.Time `json:"created_at"`
}
