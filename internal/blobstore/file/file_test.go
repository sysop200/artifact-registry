package file_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"sync"
	"testing"
	"time"

	"artifact-registry/internal/blobstore"
	filebs "artifact-registry/internal/blobstore/file"

	"github.com/google/uuid"
)

type memDeleteIndex struct {
	mu      sync.Mutex
	seq     int64
	entries map[string]blobstore.SoftDeletedEntry
}

func newMemDeleteIndex() *memDeleteIndex {
	return &memDeleteIndex{entries: make(map[string]blobstore.SoftDeletedEntry)}
}

func (m *memDeleteIndex) Add(_ context.Context, storeID uuid.UUID, bid blobstore.BlobID, reason string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.seq++
	m.entries[bid.ID] = blobstore.SoftDeletedEntry{
		RecordID:      m.seq,
		BlobStoreID:   storeID,
		BlobID:        bid.ID,
		DatePathRef:   bid.CreatedAt,
		DeletedReason: reason,
		DeletedAt:     time.Now().UTC().Add(-2 * time.Hour),
	}
	return nil
}

func (m *memDeleteIndex) Remove(_ context.Context, _ uuid.UUID, blobID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.entries, blobID)
	return nil
}

func (m *memDeleteIndex) ListOlderThan(_ context.Context, _ uuid.UUID, cutoff time.Time, limit int) ([]blobstore.SoftDeletedEntry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []blobstore.SoftDeletedEntry
	for _, e := range m.entries {
		if !e.DeletedAt.After(cutoff) {
			out = append(out, e)
			if len(out) >= limit {
				break
			}
		}
	}
	return out, nil
}

func TestFileBlobStore_CreateOpenRangeSoftDeleteCompact(t *testing.T) {
	ctx := context.Background()
	idx := newMemDeleteIndex()
	store, err := filebs.New(filebs.Options{
		ID:          uuid.New(),
		Name:        "test-default",
		RootPath:    t.TempDir(),
		DeleteIndex: idx,
		SoftQuota: blobstore.SoftQuotaConfig{
			Type:  "spaceUsedQuota",
			Limit: 10,
		},
	})
	if err != nil {
		t.Fatalf("new file blobstore: %v", err)
	}

	payload := []byte("hello artifact registry streaming blob!")
	info, err := store.Create(ctx, bytes.NewReader(payload), blobstore.BlobHeaders{
		BlobName:       "/test/hello.txt",
		ContentType:    "text/plain",
		RepositoryName: "raw-hosted",
		CreatedBy:      "admin",
	})
	if err != nil {
		t.Fatalf("create blob: %v", err)
	}
	if info.Size != int64(len(payload)) {
		t.Fatalf("unexpected size: got %d want %d", info.Size, len(payload))
	}
	wantSum := sha256.Sum256(payload)
	if info.Checksums.SHA256 != hex.EncodeToString(wantSum[:]) {
		t.Fatalf("sha256 mismatch: got %s", info.Checksums.SHA256)
	}

	// Open full
	rc, _, err := store.Open(ctx, info.BlobID)
	if err != nil {
		t.Fatalf("open blob: %v", err)
	}
	gotBytes, err := io.ReadAll(rc)
	_ = rc.Close()
	if err != nil || !bytes.Equal(gotBytes, payload) {
		t.Fatalf("read mismatch: err=%v got=%q", err, gotBytes)
	}

	// Open range
	rrc, _, err := store.OpenRange(ctx, info.BlobID, 6, 8)
	if err != nil {
		t.Fatalf("open range: %v", err)
	}
	rangeBytes, _ := io.ReadAll(rrc)
	_ = rrc.Close()
	if string(rangeBytes) != "artifact" {
		t.Fatalf("unexpected range: %q", string(rangeBytes))
	}

	// Soft quota violation (39 > 10)
	qs, err := store.QuotaStatus(ctx)
	if err != nil || !qs.IsViolation {
		t.Fatalf("expected quota violation, got %+v err=%v", qs, err)
	}

	// SoftDelete -> Open returns ErrNotFound
	if err := store.SoftDelete(ctx, info.BlobID, "test cleanup"); err != nil {
		t.Fatalf("soft delete: %v", err)
	}
	if _, _, err := store.Open(ctx, info.BlobID); err != blobstore.ErrNotFound {
		t.Fatalf("expected ErrNotFound after soft delete, got %v", err)
	}

	// Compact with inUse=true -> must Undelete!
	stats, err := store.Compact(ctx, time.Hour, func(context.Context, string) (bool, error) {
		return true, nil
	})
	if err != nil || stats.Undeleted != 1 || stats.Deleted != 0 {
		t.Fatalf("expected undelete on in-use blob, got %+v err=%v", stats, err)
	}

	// SoftDelete again + Compact with inUse=false -> HardDelete!
	if err := store.SoftDelete(ctx, info.BlobID, "final delete"); err != nil {
		t.Fatalf("soft delete 2: %v", err)
	}
	stats, err = store.Compact(ctx, time.Hour, func(context.Context, string) (bool, error) {
		return false, nil
	})
	if err != nil || stats.Deleted != 1 || stats.ReclaimedB != int64(len(payload)) {
		t.Fatalf("expected hard delete in compact, got %+v err=%v", stats, err)
	}
	if _, err := store.Stat(ctx, info.BlobID); err != blobstore.ErrNotFound {
		t.Fatalf("expected ErrNotFound after compact, got %v", err)
	}
}

func TestFileBlobStore_ChunkedUploadAndConcurrency(t *testing.T) {
	ctx := context.Background()
	store, err := filebs.New(filebs.Options{
		ID:       uuid.New(),
		Name:     "chunked",
		RootPath: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("new store: %v", err)
	}

	uid, err := store.InitUpload(ctx)
	if err != nil {
		t.Fatalf("init upload: %v", err)
	}
	n1, err := store.AppendUpload(ctx, uid, 0, bytes.NewReader([]byte("part1-")))
	if err != nil || n1 != 6 {
		t.Fatalf("append 1: n=%d err=%v", n1, err)
	}
	n2, err := store.AppendUpload(ctx, uid, 6, bytes.NewReader([]byte("part2")))
	if err != nil || n2 != 11 {
		t.Fatalf("append 2: n=%d err=%v", n2, err)
	}

	full := []byte("part1-part2")
	sum := sha256.Sum256(full)
	info, err := store.CompleteUpload(ctx, uid, "sha256:"+hex.EncodeToString(sum[:]), blobstore.BlobHeaders{
		BlobName: "layer.tar.gz",
	})
	if err != nil {
		t.Fatalf("complete upload: %v", err)
	}
	if info.Size != 11 {
		t.Fatalf("unexpected completed size: %d", info.Size)
	}

	// Parallel creates under -race
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, err := store.Create(ctx, bytes.NewReader([]byte("concurrent payload")), blobstore.BlobHeaders{
				BlobName: "item",
			})
			if err != nil {
				t.Errorf("concurrent create %d: %v", i, err)
			}
		}(i)
	}
	wg.Wait()

	m, err := store.Metrics(ctx)
	if err != nil || m.BlobCount != 17 {
		t.Fatalf("expected 17 blobs in metrics, got %+v err=%v", m, err)
	}
}

func TestFileBlobStoreConcurrentAppendAndQuota(t *testing.T) {
	ctx := context.Background()
	store, err := filebs.New(filebs.Options{
		ID:       uuid.New(),
		Name:     "chunk-quota",
		RootPath: t.TempDir(),
		SoftQuota: blobstore.SoftQuotaConfig{
			Type:  "spaceUsedQuota",
			Limit: 100,
		},
	})
	if err != nil {
		t.Fatalf("new store: %v", err)
	}

	uid, err := store.InitUpload(ctx)
	if err != nil {
		t.Fatalf("init upload: %v", err)
	}

	var wg sync.WaitGroup
	var okCount, errCount int
	var mu sync.Mutex
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, appErr := store.AppendUpload(ctx, uid, 0, bytes.NewReader([]byte("chunk-1")))
			mu.Lock()
			if appErr == nil {
				okCount++
			} else {
				errCount++
			}
			mu.Unlock()
		}()
	}
	wg.Wait()
	if okCount != 1 || errCount != 3 {
		t.Fatalf("expected exactly 1 writer at offset 0 and 3 ErrInvalidOffset, got ok=%d err=%d", okCount, errCount)
	}

	// Попытка завершить загрузку объёмом больше spaceUsedQuota должна отклоняться
	if _, err := store.AppendUpload(ctx, uid, 7, bytes.NewReader(bytes.Repeat([]byte("x"), 120))); err != nil {
		t.Fatalf("append 2: %v", err)
	}
	if _, err := store.CompleteUpload(ctx, uid, "", blobstore.BlobHeaders{BlobName: "big"}); err == nil {
		t.Fatal("expected CompleteUpload to reject blob exceeding spaceUsedQuota")
	}
}
