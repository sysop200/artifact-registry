package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"

	"artifact-registry/pkg/hasher"

	"github.com/google/uuid"
)

var validSHA256Regex = regexp.MustCompile(`^[a-f0-9]{64}$`)

// FilesystemStore реализует интерфейс BlobStore с изоляцией доступа через os.Root.
type FilesystemStore struct {
	basePath string
	root     *os.Root
}

// NewFilesystemStore инициализирует локальное хранилище и открывает корневой дескриптор os.Root.
func NewFilesystemStore(basePath string) (*FilesystemStore, error) {
	cleanPath := filepath.Clean(basePath)
	if err := os.MkdirAll(cleanPath, 0750); err != nil {
		return nil, fmt.Errorf("failed to create base storage directory: %w", err)
	}

	root, err := os.OpenRoot(cleanPath)
	if err != nil {
		return nil, fmt.Errorf("failed to open storage root: %w", err)
	}

	return &FilesystemStore{
		basePath: cleanPath,
		root:     root,
	}, nil
}

// Close закрывает корневой дескриптор os.Root.
func (s *FilesystemStore) Close() error {
	if s.root != nil {
		return s.root.Close()
	}
	return nil
}

func validateAndRelPath(sha256Hex string) (string, error) {
	if !validSHA256Regex.MatchString(sha256Hex) {
		return "", fmt.Errorf("invalid sha256 format: %s", sha256Hex)
	}
	// Относительный путь внутри os.Root: ab/cd/abcdef...
	return filepath.Join(sha256Hex[0:2], sha256Hex[2:4], sha256Hex), nil
}

func (s *FilesystemStore) Put(ctx context.Context, r io.Reader, expectedSHA256 string) (string, string, int64, error) {
	if err := s.root.Mkdir("tmp", 0750); err != nil && !errors.Is(err, os.ErrExist) {
		return "", "", 0, fmt.Errorf("failed to create tmp directory: %w", err)
	}

	tmpRelPath := filepath.Join("tmp", "upload-"+uuid.NewString())
	tmpFile, err := s.root.OpenFile(tmpRelPath, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0640)
	if err != nil {
		return "", "", 0, fmt.Errorf("failed to create temp file: %w", err)
	}

	committed := false
	defer func() {
		_ = tmpFile.Close()
		if !committed {
			_ = s.root.Remove(tmpRelPath)
		}
	}()

	streamHasher := hasher.NewStreamHasher()
	teeReader := io.TeeReader(r, streamHasher)

	written, err := io.Copy(tmpFile, teeReader)
	if err != nil {
		return "", "", 0, fmt.Errorf("failed writing stream to temp file: %w", err)
	}

	actualSHA256 := streamHasher.SHA256()
	if expectedSHA256 != "" && actualSHA256 != expectedSHA256 {
		return "", "", 0, fmt.Errorf("%w: expected %s, got %s", ErrHashMismatch, expectedSHA256, actualSHA256)
	}

	relTargetPath, err := validateAndRelPath(actualSHA256)
	if err != nil {
		return "", "", 0, err
	}

	// Создаем иерархию подкаталогов (ab и ab/cd) внутри os.Root
	dirL1 := actualSHA256[0:2]
	dirL2 := filepath.Join(dirL1, actualSHA256[2:4])
	if err := s.root.Mkdir(dirL1, 0750); err != nil && !errors.Is(err, os.ErrExist) {
		return "", "", 0, fmt.Errorf("failed to create level 1 directory: %w", err)
	}
	if err := s.root.Mkdir(dirL2, 0750); err != nil && !errors.Is(err, os.ErrExist) {
		return "", "", 0, fmt.Errorf("failed to create level 2 directory: %w", err)
	}

	if err := tmpFile.Close(); err != nil {
		return "", "", 0, fmt.Errorf("failed to close temp file: %w", err)
	}

	// Атомарное перемещение на уровне дескрипторов ФС
	absTmp := filepath.Join(s.basePath, tmpRelPath)
	absTarget := filepath.Join(s.basePath, relTargetPath)
	if err := os.Rename(absTmp, absTarget); err != nil {
		return "", "", 0, fmt.Errorf("failed to move temp file to permanent storage: %w", err)
	}

	committed = true
	return actualSHA256, streamHasher.MD5(), written, nil
}

func (s *FilesystemStore) Get(ctx context.Context, sha256Hex string) (io.ReadCloser, int64, error) {
	relPath, err := validateAndRelPath(sha256Hex)
	if err != nil {
		return nil, 0, err
	}

	file, err := s.root.Open(relPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, 0, ErrBlobNotFound
		}
		return nil, 0, fmt.Errorf("failed to open blob: %w", err)
	}

	stat, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, 0, fmt.Errorf("failed to stat blob file: %w", err)
	}

	return file, stat.Size(), nil
}

func (s *FilesystemStore) Exists(ctx context.Context, sha256Hex string) (bool, error) {
	relPath, err := validateAndRelPath(sha256Hex)
	if err != nil {
		return false, err
	}

	_, err = s.root.Stat(relPath)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return false, err
}

func (s *FilesystemStore) Delete(ctx context.Context, sha256Hex string) error {
	relPath, err := validateAndRelPath(sha256Hex)
	if err != nil {
		return err
	}

	if err := s.root.Remove(relPath); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ErrBlobNotFound
		}
		return fmt.Errorf("failed to remove blob file: %w", err)
	}
	return nil
}
