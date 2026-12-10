package file

import (
	"context"
	"crypto/md5"  //nolint:gosec // требуется для совместимости протоколов пакетов (APT/RPM/Maven)
	"crypto/sha1" //nolint:gosec // требуется для совместимости протоколов пакетов
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"artifact-registry/internal/blobstore"

	"github.com/google/uuid"
)

const (
	contentDirName = "content"
	tmpDirName     = "tmp"
	uploadsDirName = "uploads"
)

// Options задаёт параметры локального FileBlobStore.
type Options struct {
	ID          uuid.UUID
	Name        string
	RootPath    string
	FsyncWrites bool
	SoftQuota   blobstore.SoftQuotaConfig
	DeleteIndex blobstore.SoftDeleteIndex
	InitCount   int64
	InitSize    int64
}

// FileBlobStore реализует атомарное файловое хранилище блобов с date-based раскладкой.
type FileBlobStore struct {
	id          uuid.UUID
	name        string
	rootPath    string
	fsyncWrites bool

	mu        sync.RWMutex
	softQuota blobstore.SoftQuotaConfig
	delIndex  blobstore.SoftDeleteIndex

	uploadMu    sync.Mutex
	uploadLocks map[string]*sync.Mutex

	blobCount      atomic.Int64
	totalSizeBytes atomic.Int64
	uploadBytes    atomic.Int64
	downloadBytes  atomic.Int64
}

// New создаёт и инициализирует каталоги локального FileBlobStore.
func New(opts Options) (*FileBlobStore, error) {
	if strings.TrimSpace(opts.Name) == "" {
		return nil, fmt.Errorf("blobstore name is required")
	}
	if strings.TrimSpace(opts.RootPath) == "" {
		return nil, fmt.Errorf("blobstore root path is required")
	}
	absRoot, err := filepath.Abs(opts.RootPath)
	if err != nil {
		return nil, fmt.Errorf("resolve root path: %w", err)
	}
	for _, sub := range []string{
		filepath.Join(absRoot, contentDirName),
		filepath.Join(absRoot, tmpDirName),
		filepath.Join(absRoot, tmpDirName, uploadsDirName),
	} {
		if err := os.MkdirAll(sub, 0o750); err != nil {
			return nil, fmt.Errorf("create blobstore dir %s: %w", sub, err)
		}
	}

	s := &FileBlobStore{
		id:          opts.ID,
		name:        opts.Name,
		rootPath:    absRoot,
		fsyncWrites: opts.FsyncWrites,
		softQuota:   opts.SoftQuota,
		delIndex:    opts.DeleteIndex,
		uploadLocks: make(map[string]*sync.Mutex),
	}
	s.blobCount.Store(opts.InitCount)
	s.totalSizeBytes.Store(opts.InitSize)

	// Записываем дескриптор metadata.json если отсутствует
	metaFile := filepath.Join(absRoot, "metadata.json")
	if _, err := os.Stat(metaFile); errors.Is(err, os.ErrNotExist) {
		desc := map[string]any{
			"type":       "file/1",
			"name":       opts.Name,
			"created_at": time.Now().UTC().Format(time.RFC3339),
		}
		if raw, mErr := json.MarshalIndent(desc, "", "  "); mErr == nil {
			_ = os.WriteFile(metaFile, raw, 0o640)
		}
	}

	return s, nil
}

func (s *FileBlobStore) ID() uuid.UUID  { return s.id }
func (s *FileBlobStore) Name() string   { return s.name }
func (s *FileBlobStore) Type() string   { return blobstore.TypeFile }
func (s *FileBlobStore) RootPath() string { return s.rootPath }

func (s *FileBlobStore) SetSoftQuota(q blobstore.SoftQuotaConfig) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.softQuota = q
}

func (s *FileBlobStore) blobPaths(bid blobstore.BlobID) (bytesPath, metaPath string, err error) {
	if bid.ID == "" || strings.ContainsAny(bid.ID, `/\..`) {
		return "", "", fmt.Errorf("invalid blob id %q", bid.ID)
	}
	t := bid.CreatedAt.UTC()
	dir := filepath.Join(
		s.rootPath,
		contentDirName,
		fmt.Sprintf("%04d", t.Year()),
		fmt.Sprintf("%02d", int(t.Month())),
		fmt.Sprintf("%02d", t.Day()),
		fmt.Sprintf("%02d", t.Hour()),
		fmt.Sprintf("%02d", t.Minute()),
	)
	return filepath.Join(dir, bid.ID+".bytes"), filepath.Join(dir, bid.ID+".meta.json"), nil
}

// Create потоково записывает данные во временный файл, параллельно считая MD5/SHA1/SHA256/SHA512, и атомарно переносит в content/.
func (s *FileBlobStore) Create(_ context.Context, r io.Reader, headers blobstore.BlobHeaders) (*blobstore.BlobInfo, error) {
	now := time.Now().UTC()
	bid := blobstore.BlobID{
		ID:        uuid.NewString(),
		CreatedAt: now,
	}

	tmpFile, err := os.CreateTemp(filepath.Join(s.rootPath, tmpDirName), bid.ID+".*.bytes")
	if err != nil {
		return nil, fmt.Errorf("create temp blob file: %w", err)
	}
	tmpBytesPath := tmpFile.Name()
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = tmpFile.Close()
			_ = os.Remove(tmpBytesPath)
		}
	}()

	hMD5 := md5.New()   //nolint:gosec
	hSHA1 := sha1.New() //nolint:gosec
	hSHA256 := sha256.New()
	hSHA512 := sha512.New()

	written, err := io.Copy(io.MultiWriter(tmpFile, hMD5, hSHA1, hSHA256, hSHA512), r)
	if err != nil {
		return nil, fmt.Errorf("stream blob content: %w", err)
	}
	if s.fsyncWrites {
		if err := tmpFile.Sync(); err != nil {
			return nil, fmt.Errorf("fsync temp blob: %w", err)
		}
	}
	if err := tmpFile.Close(); err != nil {
		return nil, fmt.Errorf("close temp blob: %w", err)
	}

	if headers.ContentType == "" {
		headers.ContentType = "application/octet-stream"
	}

	info := &blobstore.BlobInfo{
		BlobID: bid,
		Size:   written,
		Checksums: blobstore.Checksums{
			MD5:    hex.EncodeToString(hMD5.Sum(nil)),
			SHA1:   hex.EncodeToString(hSHA1.Sum(nil)),
			SHA256: hex.EncodeToString(hSHA256.Sum(nil)),
			SHA512: hex.EncodeToString(hSHA512.Sum(nil)),
		},
		Headers: headers,
	}

	if err := s.commitTempFile(tmpBytesPath, info); err != nil {
		return nil, err
	}
	cleanupTmp = false
	return info, nil
}

func (s *FileBlobStore) commitTempFile(tmpBytesPath string, info *blobstore.BlobInfo) error {
	bytesPath, metaPath, err := s.blobPaths(info.BlobID)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(bytesPath), 0o750); err != nil {
		return fmt.Errorf("mkdir blob dir: %w", err)
	}

	metaRaw, err := json.MarshalIndent(info, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal blob metadata: %w", err)
	}
	tmpMetaFile, err := os.CreateTemp(filepath.Join(s.rootPath, tmpDirName), info.BlobID.ID+".*.meta.json")
	if err != nil {
		return fmt.Errorf("create temp meta file: %w", err)
	}
	tmpMetaPath := tmpMetaFile.Name()
	if _, err := tmpMetaFile.Write(metaRaw); err != nil {
		_ = tmpMetaFile.Close()
		_ = os.Remove(tmpMetaPath)
		return fmt.Errorf("write temp meta: %w", err)
	}
	if s.fsyncWrites {
		_ = tmpMetaFile.Sync()
	}
	if err := tmpMetaFile.Close(); err != nil {
		_ = os.Remove(tmpMetaPath)
		return fmt.Errorf("close temp meta: %w", err)
	}

	if err := os.Rename(tmpBytesPath, bytesPath); err != nil {
		_ = os.Remove(tmpMetaPath)
		return fmt.Errorf("atomic rename bytes: %w", err)
	}
	if err := os.Rename(tmpMetaPath, metaPath); err != nil {
		_ = os.Remove(bytesPath)
		_ = os.Remove(tmpMetaPath)
		return fmt.Errorf("atomic rename meta: %w", err)
	}

	s.blobCount.Add(1)
	s.totalSizeBytes.Add(info.Size)
	s.uploadBytes.Add(info.Size)
	return nil
}

func (s *FileBlobStore) readMeta(metaPath string) (*blobstore.BlobInfo, error) {
	raw, err := os.ReadFile(metaPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, blobstore.ErrNotFound
		}
		return nil, fmt.Errorf("read blob meta: %w", err)
	}
	var info blobstore.BlobInfo
	if err := json.Unmarshal(raw, &info); err != nil {
		return nil, fmt.Errorf("unmarshal blob meta: %w", err)
	}
	return &info, nil
}

func (s *FileBlobStore) writeMetaAtomic(metaPath string, info *blobstore.BlobInfo) error {
	raw, err := json.MarshalIndent(info, "", "  ")
	if err != nil {
		return err
	}
	tmpFile, err := os.CreateTemp(filepath.Join(s.rootPath, tmpDirName), info.BlobID.ID+".*.meta.json")
	if err != nil {
		return err
	}
	tmpPath := tmpFile.Name()
	if _, err := tmpFile.Write(raw); err != nil {
		_ = tmpFile.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmpFile.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return os.Rename(tmpPath, metaPath)
}

func (s *FileBlobStore) Stat(_ context.Context, bid blobstore.BlobID) (*blobstore.BlobInfo, error) {
	_, metaPath, err := s.blobPaths(bid)
	if err != nil {
		return nil, err
	}
	return s.readMeta(metaPath)
}

func (s *FileBlobStore) Open(_ context.Context, bid blobstore.BlobID) (io.ReadCloser, *blobstore.BlobInfo, error) {
	bytesPath, metaPath, err := s.blobPaths(bid)
	if err != nil {
		return nil, nil, err
	}
	info, err := s.readMeta(metaPath)
	if err != nil {
		return nil, nil, err
	}
	if info.Deleted {
		return nil, nil, blobstore.ErrNotFound
	}
	f, err := os.Open(bytesPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil, blobstore.ErrNotFound
		}
		return nil, nil, fmt.Errorf("open blob bytes: %w", err)
	}
	s.downloadBytes.Add(info.Size)
	return f, info, nil
}

type sectionReadCloser struct {
	*io.SectionReader
	closer io.Closer
}

func (sr *sectionReadCloser) Close() error { return sr.closer.Close() }

func (s *FileBlobStore) OpenRange(_ context.Context, bid blobstore.BlobID, offset, length int64) (io.ReadCloser, *blobstore.BlobInfo, error) {
	bytesPath, metaPath, err := s.blobPaths(bid)
	if err != nil {
		return nil, nil, err
	}
	info, err := s.readMeta(metaPath)
	if err != nil {
		return nil, nil, err
	}
	if info.Deleted {
		return nil, nil, blobstore.ErrNotFound
	}
	if offset < 0 || offset > info.Size {
		return nil, nil, blobstore.ErrInvalidOffset
	}
	if length <= 0 || offset+length > info.Size {
		length = info.Size - offset
	}
	f, err := os.Open(bytesPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil, blobstore.ErrNotFound
		}
		return nil, nil, fmt.Errorf("open blob bytes for range: %w", err)
	}
	s.downloadBytes.Add(length)
	return &sectionReadCloser{
		SectionReader: io.NewSectionReader(f, offset, length),
		closer:        f,
	}, info, nil
}

func (s *FileBlobStore) SoftDelete(ctx context.Context, bid blobstore.BlobID, reason string) error {
	_, metaPath, err := s.blobPaths(bid)
	if err != nil {
		return err
	}
	info, err := s.readMeta(metaPath)
	if err != nil {
		if errors.Is(err, blobstore.ErrNotFound) {
			return nil
		}
		return err
	}
	if info.Deleted {
		return nil
	}
	now := time.Now().UTC()
	info.Deleted = true
	info.DeletedReason = reason
	info.DeletedAt = &now
	if err := s.writeMetaAtomic(metaPath, info); err != nil {
		return fmt.Errorf("mark blob soft-deleted: %w", err)
	}
	if s.delIndex != nil {
		if err := s.delIndex.Add(ctx, s.id, info.BlobID, reason); err != nil {
			return fmt.Errorf("record soft delete index: %w", err)
		}
	}
	return nil
}

func (s *FileBlobStore) Undelete(ctx context.Context, bid blobstore.BlobID) error {
	_, metaPath, err := s.blobPaths(bid)
	if err != nil {
		return err
	}
	info, err := s.readMeta(metaPath)
	if err != nil {
		return err
	}
	info.Deleted = false
	info.DeletedReason = ""
	info.DeletedAt = nil
	if err := s.writeMetaAtomic(metaPath, info); err != nil {
		return fmt.Errorf("undelete blob meta: %w", err)
	}
	if s.delIndex != nil {
		_ = s.delIndex.Remove(ctx, s.id, bid.ID)
	}
	return nil
}

func (s *FileBlobStore) HardDelete(ctx context.Context, bid blobstore.BlobID) error {
	bytesPath, metaPath, err := s.blobPaths(bid)
	if err != nil {
		return err
	}
	var size int64
	if info, err := s.readMeta(metaPath); err == nil {
		size = info.Size
	}
	if err := os.Remove(bytesPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove blob bytes: %w", err)
	}
	if err := os.Remove(metaPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove blob meta: %w", err)
	}
	if s.delIndex != nil {
		_ = s.delIndex.Remove(ctx, s.id, bid.ID)
	}
	if size > 0 {
		s.totalSizeBytes.Add(-size)
	}
	if s.blobCount.Load() > 0 {
		s.blobCount.Add(-1)
	}
	s.pruneEmptyParents(filepath.Dir(bytesPath))
	return nil
}

func (s *FileBlobStore) pruneEmptyParents(dir string) {
	contentRoot := filepath.Join(s.rootPath, contentDirName)
	curr := filepath.Clean(dir)
	for strings.HasPrefix(curr, contentRoot+string(os.PathSeparator)) {
		entries, err := os.ReadDir(curr)
		if err != nil || len(entries) > 0 {
			break
		}
		if err := os.Remove(curr); err != nil {
			break
		}
		curr = filepath.Dir(curr)
	}
}

// Compact физически удаляет soft-deleted блобы старше olderThan, предварительно проверяя inUse.
func (s *FileBlobStore) Compact(ctx context.Context, olderThan time.Duration, inUse blobstore.CheckInUseFunc) (*blobstore.CompactStats, error) {
	stats := &blobstore.CompactStats{}
	if s.delIndex == nil {
		return stats, nil
	}
	cutoff := time.Now().UTC().Add(-olderThan)
	for {
		entries, err := s.delIndex.ListOlderThan(ctx, s.id, cutoff, 500)
		if err != nil {
			return stats, fmt.Errorf("list soft deleted blobs: %w", err)
		}
		if len(entries) == 0 {
			break
		}
		for _, e := range entries {
			select {
			case <-ctx.Done():
				return stats, ctx.Err()
			default:
			}
			stats.Scanned++
			bid := blobstore.BlobID{ID: e.BlobID, CreatedAt: e.DatePathRef}
			if inUse != nil {
				used, err := inUse(ctx, e.BlobID)
				if err != nil {
					stats.ErrorsCount++
					continue
				}
				if used {
					if err := s.Undelete(ctx, bid); err != nil {
						stats.ErrorsCount++
					} else {
						stats.Undeleted++
					}
					continue
				}
			}
			info, _ := s.Stat(ctx, bid)
			var size int64
			if info != nil {
				size = info.Size
			}
			if err := s.HardDelete(ctx, bid); err != nil {
				stats.ErrorsCount++
				continue
			}
			stats.Deleted++
			stats.ReclaimedB += size
		}
		if len(entries) < 500 {
			break
		}
	}
	return stats, nil
}

func (s *FileBlobStore) availableDiskBytes() int64 {
	var st syscall.Statfs_t
	if err := syscall.Statfs(s.rootPath, &st); err != nil {
		return 0
	}
	return int64(st.Bavail) * int64(st.Bsize)
}

func (s *FileBlobStore) Metrics(_ context.Context) (*blobstore.Metrics, error) {
	return &blobstore.Metrics{
		BlobCount:      s.blobCount.Load(),
		TotalSizeBytes: s.totalSizeBytes.Load(),
		AvailableBytes: s.availableDiskBytes(),
		UploadBytes:    s.uploadBytes.Load(),
		DownloadBytes:  s.downloadBytes.Load(),
		UpdatedAt:      time.Now().UTC(),
	}, nil
}

func (s *FileBlobStore) QuotaStatus(_ context.Context) (*blobstore.QuotaStatus, error) {
	s.mu.RLock()
	q := s.softQuota
	s.mu.RUnlock()

	status := &blobstore.QuotaStatus{
		BlobStoreName: s.name,
		QuotaType:     q.Type,
		LimitBytes:    q.Limit,
	}
	switch q.Type {
	case "spaceUsedQuota":
		used := s.totalSizeBytes.Load()
		status.CurrentBytes = used
		if q.Limit > 0 && used > q.Limit {
			status.IsViolation = true
			status.Message = fmt.Sprintf("Превышена квота занятого места (%d > %d байт)", used, q.Limit)
		}
	case "spaceRemainingQuota":
		avail := s.availableDiskBytes()
		status.CurrentBytes = avail
		if q.Limit > 0 && avail < q.Limit {
			status.IsViolation = true
			status.Message = fmt.Sprintf("Свободного места меньше порога (%d < %d байт)", avail, q.Limit)
		}
	}
	return status, nil
}

// --- ChunkedUploader (для Docker / OCI многочастевых загрузок) ---

func (s *FileBlobStore) uploadSessionPath(uploadID string) (string, error) {
	if _, err := uuid.Parse(uploadID); err != nil {
		return "", blobstore.ErrUploadNotFound
	}
	return filepath.Join(s.rootPath, tmpDirName, uploadsDirName, uploadID+".part"), nil
}

func (s *FileBlobStore) lockUpload(uploadID string) func() {
	s.uploadMu.Lock()
	m, ok := s.uploadLocks[uploadID]
	if !ok {
		m = &sync.Mutex{}
		s.uploadLocks[uploadID] = m
	}
	s.uploadMu.Unlock()
	m.Lock()
	return m.Unlock
}

func (s *FileBlobStore) releaseUploadLockEntry(uploadID string) {
	s.uploadMu.Lock()
	delete(s.uploadLocks, uploadID)
	s.uploadMu.Unlock()
}

func (s *FileBlobStore) InitUpload(ctx context.Context) (string, error) {
	if qs, qErr := s.QuotaStatus(ctx); qErr == nil && qs != nil && qs.IsViolation {
		return "", fmt.Errorf("%w: %s", blobstore.ErrQuotaExceeded, qs.Message)
	}
	uploadID := uuid.NewString()
	p, err := s.uploadSessionPath(uploadID)
	if err != nil {
		return "", err
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o640)
	if err != nil {
		return "", fmt.Errorf("init chunked upload: %w", err)
	}
	_ = f.Close()
	return uploadID, nil
}

func (s *FileBlobStore) AppendUpload(ctx context.Context, uploadID string, expectedOffset int64, r io.Reader) (int64, error) {
	unlock := s.lockUpload(uploadID)
	defer unlock()

	if qs, qErr := s.QuotaStatus(ctx); qErr == nil && qs != nil && qs.IsViolation {
		return 0, fmt.Errorf("%w: %s", blobstore.ErrQuotaExceeded, qs.Message)
	}
	p, err := s.uploadSessionPath(uploadID)
	if err != nil {
		return 0, err
	}
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_APPEND, 0o640)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0, blobstore.ErrUploadNotFound
		}
		return 0, fmt.Errorf("open upload session: %w", err)
	}
	defer func() { _ = f.Close() }()

	st, err := f.Stat()
	if err != nil {
		return 0, err
	}
	if expectedOffset >= 0 && st.Size() != expectedOffset {
		return st.Size(), fmt.Errorf("%w: have %d, expected %d", blobstore.ErrInvalidOffset, st.Size(), expectedOffset)
	}
	n, err := io.Copy(f, r)
	if err != nil {
		return st.Size(), fmt.Errorf("append upload chunk: %w", err)
	}
	return st.Size() + n, nil
}

func (s *FileBlobStore) CompleteUpload(ctx context.Context, uploadID string, expectedSHA256 string, headers blobstore.BlobHeaders) (*blobstore.BlobInfo, error) {
	unlock := s.lockUpload(uploadID)
	defer func() {
		unlock()
		s.releaseUploadLockEntry(uploadID)
	}()

	p, err := s.uploadSessionPath(uploadID)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, blobstore.ErrUploadNotFound
		}
		return nil, fmt.Errorf("open upload for completion: %w", err)
	}

	hMD5 := md5.New()   //nolint:gosec
	hSHA1 := sha1.New() //nolint:gosec
	hSHA256 := sha256.New()
	hSHA512 := sha512.New()

	written, err := io.Copy(io.MultiWriter(hMD5, hSHA1, hSHA256, hSHA512), f)
	_ = f.Close()
	if err != nil {
		return nil, fmt.Errorf("hash completed upload: %w", err)
	}
	if qs, qErr := s.QuotaStatus(ctx); qErr == nil && qs != nil {
		if qs.IsViolation {
			return nil, fmt.Errorf("%w: %s", blobstore.ErrQuotaExceeded, qs.Message)
		}
		if qs.QuotaType == "spaceUsedQuota" && qs.LimitBytes > 0 && qs.CurrentBytes+written > qs.LimitBytes {
			return nil, fmt.Errorf("%w: загрузка превысит квоту (%d + %d > %d)", blobstore.ErrQuotaExceeded, qs.CurrentBytes, written, qs.LimitBytes)
		}
	}

	actualSHA256 := hex.EncodeToString(hSHA256.Sum(nil))
	expected := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(expectedSHA256)), "sha256:")
	if expected != "" && actualSHA256 != expected {
		return nil, fmt.Errorf("%w: expected sha256:%s, got sha256:%s", blobstore.ErrDigestMismatch, expected, actualSHA256)
	}

	if headers.ContentType == "" {
		headers.ContentType = "application/octet-stream"
	}
	info := &blobstore.BlobInfo{
		BlobID: blobstore.BlobID{
			ID:        uuid.NewString(),
			CreatedAt: time.Now().UTC(),
		},
		Size: written,
		Checksums: blobstore.Checksums{
			MD5:    hex.EncodeToString(hMD5.Sum(nil)),
			SHA1:   hex.EncodeToString(hSHA1.Sum(nil)),
			SHA256: actualSHA256,
			SHA512: hex.EncodeToString(hSHA512.Sum(nil)),
		},
		Headers: headers,
	}

	if err := s.commitTempFile(p, info); err != nil {
		return nil, err
	}
	return info, nil
}

func (s *FileBlobStore) AbortUpload(_ context.Context, uploadID string) error {
	unlock := s.lockUpload(uploadID)
	defer func() {
		unlock()
		s.releaseUploadLockEntry(uploadID)
	}()
	p, err := s.uploadSessionPath(uploadID)
	if err != nil {
		return err
	}
	if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
