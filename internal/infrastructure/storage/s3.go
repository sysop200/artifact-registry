package storage

import (
	"context"
	"fmt"
	"io"

	"artifact-registry/pkg/hasher"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
)

// S3Store реализует интерфейс BlobStore для работы с S3/MinIO.
type S3Store struct {
	client *minio.Client
	bucket string
}

// NewS3Store инициализирует клиента S3 и проверяет доступность корзины.
func NewS3Store(ctx context.Context, endpoint, accessKey, secretKey, bucket string, useSSL bool) (*S3Store, error) {
	client, err := minio.New(endpoint, &minio.Options{
		Creds:  credentials.NewStaticV4(accessKey, secretKey, ""),
		Secure: useSSL,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to initialize s3 client: %w", err)
	}

	exists, err := client.BucketExists(ctx, bucket)
	if err != nil {
		return nil, fmt.Errorf("failed to check s3 bucket existence: %w", err)
	}
	if !exists {
		if err := client.MakeBucket(ctx, bucket, minio.MakeBucketOptions{}); err != nil {
			return nil, fmt.Errorf("failed to create bucket: %w", err)
		}
	}

	return &S3Store{
		client: client,
		bucket: bucket,
	}, nil
}

func (s *S3Store) objectKey(sha256Hex string) string {
	if len(sha256Hex) < 4 {
		return sha256Hex
	}
	return fmt.Sprintf("%s/%s/%s", sha256Hex[0:2], sha256Hex[2:4], sha256Hex)
}

func (s *S3Store) Put(ctx context.Context, r io.Reader, expectedSHA256 string) (string, string, int64, error) {
	streamHasher := hasher.NewStreamHasher()
	teeReader := io.TeeReader(r, streamHasher)

	// Временный ключ на время загрузки
	tmpObjectKey := fmt.Sprintf("tmp/%s", expectedSHA256)
	if expectedSHA256 == "" {
		tmpObjectKey = fmt.Sprintf("tmp/upload-%d", streamHasher.BytesRead())
	}

	info, err := s.client.PutObject(ctx, s.bucket, tmpObjectKey, teeReader, -1, minio.PutObjectOptions{
		ContentType: "application/octet-stream",
	})
	if err != nil {
		return "", "", 0, fmt.Errorf("failed streaming object to s3: %w", err)
	}

	actualSHA256 := streamHasher.SHA256()
	if expectedSHA256 != "" && actualSHA256 != expectedSHA256 {
		_ = s.client.RemoveObject(ctx, s.bucket, tmpObjectKey, minio.RemoveObjectOptions{})
		return "", "", 0, fmt.Errorf("%w: expected %s, got %s", ErrHashMismatch, expectedSHA256, actualSHA256)
	}

	permanentKey := s.objectKey(actualSHA256)

	// Копируем объект под постоянный CAS-ключ
	src := minio.CopySrcOptions{
		Bucket: s.bucket,
		Object: tmpObjectKey,
	}
	dst := minio.CopyDestOptions{
		Bucket: s.bucket,
		Object: permanentKey,
	}

	if _, err := s.client.CopyObject(ctx, dst, src); err != nil {
		return "", "", 0, fmt.Errorf("failed finalizing blob in s3: %w", err)
	}

	// Удаляем временный объект
	_ = s.client.RemoveObject(ctx, s.bucket, tmpObjectKey, minio.RemoveObjectOptions{})

	return actualSHA256, streamHasher.MD5(), info.Size, nil
}

func (s *S3Store) Get(ctx context.Context, sha256Hex string) (io.ReadCloser, int64, error) {
	key := s.objectKey(sha256Hex)
	obj, err := s.client.GetObject(ctx, s.bucket, key, minio.GetObjectOptions{})
	if err != nil {
		return nil, 0, fmt.Errorf("failed retrieving s3 object: %w", err)
	}

	stat, err := obj.Stat()
	if err != nil {
		_ = obj.Close()
		errResponse := minio.ToErrorResponse(err)
		if errResponse.Code == "NoSuchKey" {
			return nil, 0, ErrBlobNotFound
		}
		return nil, 0, fmt.Errorf("failed to stat s3 object: %w", err)
	}

	return obj, stat.Size, nil
}

func (s *S3Store) Exists(ctx context.Context, sha256Hex string) (bool, error) {
	key := s.objectKey(sha256Hex)
	_, err := s.client.StatObject(ctx, s.bucket, key, minio.StatObjectOptions{})
	if err == nil {
		return true, nil
	}
	errResponse := minio.ToErrorResponse(err)
	if errResponse.Code == "NoSuchKey" {
		return false, nil
	}
	return false, err
}

func (s *S3Store) Delete(ctx context.Context, sha256Hex string) error {
	key := s.objectKey(sha256Hex)
	err := s.client.RemoveObject(ctx, s.bucket, key, minio.RemoveObjectOptions{})
	if err != nil {
		return fmt.Errorf("failed to remove object from s3: %w", err)
	}
	return nil
}
