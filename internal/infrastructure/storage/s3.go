package storage

import (
	"context"
	"crypto/md5" // #nosec G501 -- MD5 требуется для совместимости с протоколами репозиториев (Maven, NPM, PyPI, APT)
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path"
	"strings"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
)

// S3Store реализует CAS-хранилище блобов поверх S3-совместимого объектного хранилища.
type S3Store struct {
	client *minio.Client
	bucket string
}

// NewS3Store инициализирует клиент S3 и проверяет существование бакета.
func NewS3Store(ctx context.Context, endpoint, accessKey, secretKey, bucket string, useSSL bool) (*S3Store, error) {
	client, err := minio.New(endpoint, &minio.Options{
		Creds:  credentials.NewStaticV4(accessKey, secretKey, ""),
		Secure: useSSL,
	})
	if err != nil {
		return nil, fmt.Errorf("create minio client: %w", err)
	}

	exists, err := client.BucketExists(ctx, bucket)
	if err != nil {
		return nil, fmt.Errorf("check s3 bucket exists: %w", err)
	}
	if !exists {
		if err := client.MakeBucket(ctx, bucket, minio.MakeBucketOptions{}); err != nil {
			return nil, fmt.Errorf("create s3 bucket: %w", err)
		}
	}

	return &S3Store{
		client: client,
		bucket: bucket,
	}, nil
}

// Put потоково буферизует данные во временный файл, проверяет SHA-256 и загружает в S3.
func (s *S3Store) Put(ctx context.Context, r io.Reader, expectedSHA256 string) (string, string, int64, error) {
	tmpFile, err := os.CreateTemp("", "s3-upload-*")
	if err != nil {
		return "", "", 0, fmt.Errorf("create temp file for s3: %w", err)
	}
	tmpName := tmpFile.Name()
	defer func() {
		_ = tmpFile.Close()
		_ = os.Remove(tmpName) // #nosec G703 -- Имя создано системным вызовом os.CreateTemp
	}()

	h256 := sha256.New()
	hMD5 := md5.New() // #nosec G401 -- Используется исключительно как контрольная сумма совместимости
	written, err := io.Copy(io.MultiWriter(tmpFile, h256, hMD5), r)
	if err != nil {
		return "", "", 0, fmt.Errorf("hash stream for s3: %w", err)
	}

	sha256Hex := hex.EncodeToString(h256.Sum(nil))
	md5Hex := hex.EncodeToString(hMD5.Sum(nil))
	if expectedSHA256 != "" && !strings.EqualFold(sha256Hex, expectedSHA256) {
		return "", "", 0, fmt.Errorf("%w: expected %s, got %s", ErrHashMismatch, expectedSHA256, sha256Hex)
	}

	objectKey := fmt.Sprintf("sha256/%s/%s", sha256Hex[:2], sha256Hex)
	if _, statErr := s.client.StatObject(ctx, s.bucket, objectKey, minio.StatObjectOptions{}); statErr == nil {
		return sha256Hex, md5Hex, written, nil
	}

	if _, err := tmpFile.Seek(0, io.SeekStart); err != nil {
		return "", "", 0, fmt.Errorf("seek temp file for s3 upload: %w", err)
	}

	_, err = s.client.PutObject(ctx, s.bucket, objectKey, tmpFile, written, minio.PutObjectOptions{
		ContentType: "application/octet-stream",
	})
	if err != nil {
		return "", "", 0, fmt.Errorf("put object to s3: %w", err)
	}

	return sha256Hex, md5Hex, written, nil
}

// Get открывает поток чтения объекта из S3 по SHA-256.
func (s *S3Store) Get(ctx context.Context, sha256Hex string) (io.ReadCloser, int64, error) {
	digest := strings.ToLower(strings.TrimSpace(sha256Hex))
	if !validBlobDigestRegex.MatchString(digest) {
		return nil, 0, ErrBlobNotFound
	}

	objectKey := fmt.Sprintf("sha256/%s/%s", digest[:2], digest)
	stat, err := s.client.StatObject(ctx, s.bucket, objectKey, minio.StatObjectOptions{})
	if err != nil {
		errResp := minio.ToErrorResponse(err)
		if errResp.Code == "NoSuchKey" {
			return nil, 0, ErrBlobNotFound
		}
		return nil, 0, fmt.Errorf("stat s3 object %s: %w", digest, err)
	}

	obj, err := s.client.GetObject(ctx, s.bucket, objectKey, minio.GetObjectOptions{})
	if err != nil {
		return nil, 0, fmt.Errorf("get s3 object %s: %w", digest, err)
	}

	return obj, stat.Size, nil
}

// Exists проверяет наличие объекта в S3.
func (s *S3Store) Exists(ctx context.Context, sha256Hex string) (bool, error) {
	digest := strings.ToLower(strings.TrimSpace(sha256Hex))
	if !validBlobDigestRegex.MatchString(digest) {
		return false, nil
	}

	objectKey := fmt.Sprintf("sha256/%s/%s", digest[:2], digest)
	_, err := s.client.StatObject(ctx, s.bucket, objectKey, minio.StatObjectOptions{})
	if err == nil {
		return true, nil
	}
	errResp := minio.ToErrorResponse(err)
	if errResp.Code == "NoSuchKey" {
		return false, nil
	}
	return false, err
}

// Delete удаляет объект блоба из S3-бакета.
func (s *S3Store) Delete(ctx context.Context, sha256Hex string) error {
	digest := strings.ToLower(strings.TrimSpace(sha256Hex))
	if !validBlobDigestRegex.MatchString(digest) {
		return fmt.Errorf("invalid sha256 digest: %s", sha256Hex)
	}

	objectKey := fmt.Sprintf("sha256/%s/%s", digest[:2], digest)
	if err := s.client.RemoveObject(ctx, s.bucket, objectKey, minio.RemoveObjectOptions{}); err != nil {
		return fmt.Errorf("remove s3 blob %s: %w", digest, err)
	}
	return nil
}

// ListBlobs перечисляет все объекты в префиксе sha256/ S3-бакета.
func (s *S3Store) ListBlobs(ctx context.Context) ([]BlobInfo, error) {
	var result []BlobInfo
	for obj := range s.client.ListObjects(ctx, s.bucket, minio.ListObjectsOptions{
		Prefix:    "sha256/",
		Recursive: true,
	}) {
		if obj.Err != nil {
			return nil, fmt.Errorf("list s3 blobs: %w", obj.Err)
		}
		baseName := strings.ToLower(path.Base(obj.Key))
		if !validBlobDigestRegex.MatchString(baseName) {
			continue
		}
		result = append(result, BlobInfo{
			SHA256:  baseName,
			Size:    obj.Size,
			ModTime: obj.LastModified,
		})
	}
	return result, nil
}
