package storage

import (
	"context"
	"crypto/md5" // #nosec G501 -- MD5 требуется для совместимости с протоколами репозиториев (Maven, NPM, PyPI, APT)
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var validBlobDigestRegex = regexp.MustCompile(`^[a-f0-9]{64}$`)

// FilesystemStore реализует CAS-хранилище блобов на локальной POSIX файловой системе.
type FilesystemStore struct {
	basePath string
}

// NewFilesystemStore инициализирует локальное хранилище с шардированием по первым двум символам SHA-256.
func NewFilesystemStore(basePath string) (*FilesystemStore, error) {
	if err := os.MkdirAll(filepath.Join(basePath, "sha256"), 0750); err != nil {
		return nil, fmt.Errorf("create sha256 root dir: %w", err)
	}
	if err := os.MkdirAll(filepath.Join(basePath, "tmp"), 0750); err != nil {
		return nil, fmt.Errorf("create tmp dir: %w", err)
	}
	return &FilesystemStore{basePath: basePath}, nil
}

// Put потоково записывает данные во временный файл, считает SHA-256/MD5 и атомарно переносит в CAS.
func (s *FilesystemStore) Put(_ context.Context, r io.Reader, expectedSHA256 string) (string, string, int64, error) {
	tmpDir := filepath.Join(s.basePath, "tmp")
	tmpFile, err := os.CreateTemp(tmpDir, "upload-*")
	if err != nil {
		return "", "", 0, fmt.Errorf("create temp upload file: %w", err)
	}
	tmpName := tmpFile.Name()
	defer func() {
		_ = tmpFile.Close()
		_ = os.Remove(tmpName) // #nosec G703 -- Имя создано системным вызовом os.CreateTemp
	}()

	h256 := sha256.New()
	hMD5 := md5.New() // #nosec G401 -- Используется исключительно как контрольная сумма совместимости, не для криптозащиты
	written, err := io.Copy(io.MultiWriter(tmpFile, h256, hMD5), r)
	if err != nil {
		return "", "", 0, fmt.Errorf("stream blob to temp file: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		return "", "", 0, fmt.Errorf("close temp file: %w", err)
	}

	sha256Hex := hex.EncodeToString(h256.Sum(nil))
	md5Hex := hex.EncodeToString(hMD5.Sum(nil))
	if expectedSHA256 != "" && !strings.EqualFold(sha256Hex, expectedSHA256) {
		return "", "", 0, fmt.Errorf("%w: expected %s, got %s", ErrHashMismatch, expectedSHA256, sha256Hex)
	}

	shardDir := filepath.Join(s.basePath, "sha256", sha256Hex[:2])
	if err := os.MkdirAll(shardDir, 0750); err != nil {
		return "", "", 0, fmt.Errorf("create shard dir: %w", err)
	}

	finalPath := filepath.Join(shardDir, sha256Hex)
	if _, statErr := os.Stat(finalPath); statErr == nil {
		// Дедупликация: идентичный блоб уже существует
		return sha256Hex, md5Hex, written, nil
	}

	if err := os.Rename(tmpName, finalPath); err != nil { // #nosec G703 -- Путь сформирован из hex-дайджеста SHA-256
		return "", "", 0, fmt.Errorf("atomic rename blob: %w", err)
	}

	return sha256Hex, md5Hex, written, nil
}

// Get открывает поток чтения блоба по SHA-256.
func (s *FilesystemStore) Get(_ context.Context, sha256Hex string) (io.ReadCloser, int64, error) {
	digest := strings.ToLower(strings.TrimSpace(sha256Hex))
	if !validBlobDigestRegex.MatchString(digest) {
		return nil, 0, ErrBlobNotFound
	}

	blobPath := filepath.Join(s.basePath, "sha256", digest[:2], digest)
	f, err := os.Open(blobPath) // #nosec G304 G703 -- digest провалидирован регулярным выражением ^[a-f0-9]{64}$
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, 0, ErrBlobNotFound
		}
		return nil, 0, fmt.Errorf("open blob %s: %w", digest, err)
	}

	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, 0, fmt.Errorf("stat blob %s: %w", digest, err)
	}

	return f, info.Size(), nil
}

// Exists проверяет наличие блоба на диске.
func (s *FilesystemStore) Exists(_ context.Context, sha256Hex string) (bool, error) {
	digest := strings.ToLower(strings.TrimSpace(sha256Hex))
	if !validBlobDigestRegex.MatchString(digest) {
		return false, nil
	}

	blobPath := filepath.Join(s.basePath, "sha256", digest[:2], digest)
	_, err := os.Stat(blobPath)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return false, err
}

// Delete удаляет физический файл блоба из локальной файловой системы.
func (s *FilesystemStore) Delete(_ context.Context, sha256Hex string) error {
	digest := strings.ToLower(strings.TrimSpace(sha256Hex))
	if !validBlobDigestRegex.MatchString(digest) {
		return fmt.Errorf("invalid sha256 digest: %s", sha256Hex)
	}

	blobPath := filepath.Join(s.basePath, "sha256", digest[:2], digest)
	if err := os.Remove(blobPath); err != nil && !os.IsNotExist(err) { // #nosec G703 -- digest строго провалидирован регулярным выражением ^[a-f0-9]{64}$
		return fmt.Errorf("remove blob %s: %w", digest, err)
	}
	return nil
}

// ListBlobs обходит шардированный каталог sha256/ и возвращает информацию обо всех блобах.
func (s *FilesystemStore) ListBlobs(ctx context.Context) ([]BlobInfo, error) {
	rootDir := filepath.Join(s.basePath, "sha256")
	if _, err := os.Stat(rootDir); os.IsNotExist(err) {
		return nil, nil
	}

	var result []BlobInfo
	err := filepath.WalkDir(rootDir, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}

		if d.IsDir() {
			return nil
		}

		name := strings.ToLower(d.Name())
		if !validBlobDigestRegex.MatchString(name) {
			return nil
		}

		info, infoErr := d.Info()
		if infoErr != nil {
			return nil
		}

		result = append(result, BlobInfo{
			SHA256:  name,
			Size:    info.Size(),
			ModTime: info.ModTime(),
		})
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("walk blob directory: %w", err)
	}

	return result, nil
}
