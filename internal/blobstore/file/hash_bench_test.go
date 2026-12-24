package file

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"io"
	"testing"

	"artifact-registry/internal/blobstore"

	"github.com/google/uuid"
)

func BenchmarkHash4VsSHA256(b *testing.B) {
	payload := bytes.Repeat([]byte("artifact-registry-bench-0123456789"), 512*1024) // ~17.5 MiB
	b.Run("4_hashes_md5_sha1_sha256_sha512", func(b *testing.B) {
		b.SetBytes(int64(len(payload)))
		for i := 0; i < b.N; i++ {
			_, _ = io.Copy(io.MultiWriter(md5.New(), sha1.New(), sha256.New(), sha512.New()), bytes.NewReader(payload))
		}
	})
	b.Run("sha256_only", func(b *testing.B) {
		b.SetBytes(int64(len(payload)))
		for i := 0; i < b.N; i++ {
			_, _ = io.Copy(sha256.New(), bytes.NewReader(payload))
		}
	})
}

func BenchmarkFileBlobStoreCreate16MiB(b *testing.B) {
	dir := b.TempDir()
	st, err := New(Options{
		ID:       uuid.New(),
		Name:     "bench",
		RootPath: dir,
	})
	if err != nil {
		b.Fatal(err)
	}
	payload := make([]byte, 16<<20)
	b.SetBytes(int64(len(payload)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := st.Create(context.Background(), bytes.NewReader(payload), blobstore.BlobHeaders{ContentType: "application/octet-stream"}); err != nil {
			b.Fatal(err)
		}
	}
}
