package domain

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/google/uuid"
)

// RepositoryStore описывает контракт доступа к метаданным репозиториев и артефактов.
type RepositoryStore interface {
	GetRepositoryByKey(ctx context.Context, key string) (*Repository, error)
	CreateRepository(ctx context.Context, repo *Repository) error
	LinkArtifactToRepository(ctx context.Context, repoID uuid.UUID, path string, art *Artifact) error
	GetArtifactByPath(ctx context.Context, repoID uuid.UUID, path string) (*Artifact, error)
}

// BlobStorage описывает контракт доступа к физическому хранилищу блобов.
type BlobStorage interface {
	Put(ctx context.Context, r io.Reader, expectedSHA256 string) (sha256Hex string, md5Hex string, size int64, err error)
	Get(ctx context.Context, sha256Hex string) (io.ReadCloser, int64, error)
	Exists(ctx context.Context, sha256Hex string) (bool, error)
	Delete(ctx context.Context, sha256Hex string) error
}

// RepositoryEngine реализует централизованное управление артефактами.
type RepositoryEngine struct {
	metadataStore RepositoryStore
	blobStore     BlobStorage
}

// NewRepositoryEngine инициализирует движок репозиториев.
func NewRepositoryEngine(meta RepositoryStore, blob BlobStorage) *RepositoryEngine {
	return &RepositoryEngine{
		metadataStore: meta,
		blobStore:     blob,
	}
}

// UploadArtifact выполняет сохранение артефакта с проверкой immutability.
func (e *RepositoryEngine) UploadArtifact(ctx context.Context, repoKey, path string, r io.Reader, expectedSHA256 string) (*Artifact, error) {
	repo, err := e.metadataStore.GetRepositoryByKey(ctx, repoKey)
	if err != nil {
		return nil, fmt.Errorf("find repository: %w", err)
	}

	// Проверка Immutability: если репозиторий immutable, проверяем наличие файла до сохранения блоба
	if repo.IsImmutable {
		existing, err := e.metadataStore.GetArtifactByPath(ctx, repo.ID, path)
		if err == nil && existing != nil {
			return nil, fmt.Errorf("%w: path '%s' in repository '%s'", ErrArtifactAlreadyExists, path, repoKey)
		}
		if err != nil && !errors.Is(err, ErrArtifactNotFound) {
			return nil, fmt.Errorf("check existing artifact: %w", err)
		}
	}

	// Потоковое сохранение блоба (CAS дедупликация)
	sha256Hex, md5Hex, sizeBytes, err := e.blobStore.Put(ctx, r, expectedSHA256)
	if err != nil {
		return nil, fmt.Errorf("store blob: %w", err)
	}

	art := &Artifact{
		ID:          uuid.New(),
		SHA256:      sha256Hex,
		MD5:         md5Hex,
		SizeBytes:   sizeBytes,
		StoragePath: sha256Hex,
		IsImmutable: repo.IsImmutable,
	}

	// Привязка метаданных в БД
	if err := e.metadataStore.LinkArtifactToRepository(ctx, repo.ID, path, art); err != nil {
		if errors.Is(err, ErrArtifactAlreadyExists) && repo.IsImmutable {
			return nil, fmt.Errorf("%w: concurrent upload conflict on path '%s'", ErrArtifactAlreadyExists, path)
		}
		return nil, fmt.Errorf("link artifact metadata: %w", err)
	}

	return art, nil
}

// DownloadArtifact возвращает поток на чтение артефакта по пути в репозитории.
func (e *RepositoryEngine) DownloadArtifact(ctx context.Context, repoKey, path string) (io.ReadCloser, *Artifact, error) {
	repo, err := e.metadataStore.GetRepositoryByKey(ctx, repoKey)
	if err != nil {
		return nil, nil, fmt.Errorf("find repository: %w", err)
	}

	art, err := e.metadataStore.GetArtifactByPath(ctx, repo.ID, path)
	if err != nil {
		return nil, nil, fmt.Errorf("find artifact metadata: %w", err)
	}

	stream, _, err := e.blobStore.Get(ctx, art.SHA256)
	if err != nil {
		return nil, nil, fmt.Errorf("read blob: %w", err)
	}

	return stream, art, nil
}
