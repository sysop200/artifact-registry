// Package shared содержит переиспользуемые примитивы для форматных плагинов APT и RPM.
package shared

import (
	"bytes"
	"compress/bzip2"
	"compress/gzip"
	"context"
	"crypto/sha1" //nolint:gosec // требуется для обратной совместимости со старыми RPM-репозиториями (repomd.xml checksum type=sha/sha1)
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"fmt"
	"io"
	"log/slog"
	"sort"
	"strings"
	"sync"

	"artifact-registry/internal/gpg"
	"artifact-registry/internal/mirror"
	"artifact-registry/internal/repository"

	"github.com/google/uuid"
	"github.com/klauspost/compress/zstd"
	"github.com/ulikunitz/xz"
)

// RepoLockMap обеспечивает потокобезопасную per-repository блокировку операций пересборки индексов и KV.
type RepoLockMap struct {
	mu    sync.Mutex
	locks map[uuid.UUID]*sync.Mutex
}

// NewRepoLockMap создаёт потокобезопасную карту per-repo мьютексов.
func NewRepoLockMap() *RepoLockMap {
	return &RepoLockMap{locks: make(map[uuid.UUID]*sync.Mutex)}
}

// Mutex возвращает детерминированный *sync.Mutex для указанного репозитория.
func (m *RepoLockMap) Mutex(repoID uuid.UUID) *sync.Mutex {
	m.mu.Lock()
	defer m.mu.Unlock()
	lock, ok := m.locks[repoID]
	if !ok {
		lock = &sync.Mutex{}
		m.locks[repoID] = lock
	}
	return lock
}

// OpenCompressedReader возвращает декомпрессор по расширению имени файла (.gz, .zst/.zstd, .xz, .bz2 или raw).
func OpenCompressedReader(filename string, raw []byte) (io.Reader, func(), error) {
	lower := strings.ToLower(filename)
	switch {
	case strings.HasSuffix(lower, ".gz"):
		gr, err := gzip.NewReader(bytes.NewReader(raw))
		if err != nil {
			return nil, func() {}, err
		}
		return gr, func() { _ = gr.Close() }, nil
	case strings.HasSuffix(lower, ".zst") || strings.HasSuffix(lower, ".zstd"):
		zr, err := zstd.NewReader(bytes.NewReader(raw))
		if err != nil {
			return nil, func() {}, err
		}
		return zr, func() { zr.Close() }, nil
	case strings.HasSuffix(lower, ".xz"):
		xr, err := xz.NewReader(bytes.NewReader(raw))
		if err != nil {
			return nil, func() {}, err
		}
		return xr, func() {}, nil
	case strings.HasSuffix(lower, ".bz2"):
		return bzip2.NewReader(bytes.NewReader(raw)), func() {}, nil
	default:
		return bytes.NewReader(raw), func() {}, nil
	}
}

// CheckUpstreamGPGPreflight проверяет готовность конфигурации upstream GPG-верификации.
func CheckUpstreamGPGPreflight(cfg *repository.MirroringConfig, format, repoName string, logger *slog.Logger) error {
	if cfg == nil {
		return nil
	}
	if cfg.VerifyUpstreamGPG && strings.TrimSpace(cfg.UpstreamGPGKey) == "" {
		return fmt.Errorf("%w: включена проверка подписи upstream (verify_upstream_gpg), но не задан публичный GPG-ключ", mirror.ErrUpstreamGPGVerifyFailed)
	}
	if !cfg.VerifyUpstreamGPG && logger != nil {
		logger.Warn(format+" mirror sync running without upstream GPG verification", "repo", repoName, "remote_url", cfg.RemoteURL)
	}
	return nil
}

// FetchAndVerifyDetachedGPG загружает отсоединённую OpenPGP-подпись и (при verify=true) проверяет её по cfg.UpstreamGPGKey.
func FetchAndVerifyDetachedGPG(
	ctx context.Context,
	cfg *repository.MirroringConfig,
	fetcher *mirror.Fetcher,
	sigURL, sigLabel string,
	payload []byte,
) ([]byte, error) {
	if cfg != nil && cfg.VerifyUpstreamGPG && strings.TrimSpace(cfg.UpstreamGPGKey) != "" {
		sigRaw, _, err := fetcher.FetchBytes(ctx, sigURL)
		if err != nil {
			return nil, fmt.Errorf("%w: не удалось загрузить %s: %v", mirror.ErrUpstreamGPGVerifyFailed, sigLabel, err)
		}
		if verr := gpg.VerifyDetachedArmored(cfg.UpstreamGPGKey, payload, sigRaw); verr != nil {
			return nil, fmt.Errorf("%w: проверка %s: %v", mirror.ErrUpstreamGPGVerifyFailed, sigLabel, verr)
		}
		return sigRaw, nil
	}
	if cfg != nil && cfg.SigningMode == repository.MirrorSignUpstreamVerbatim {
		if sigRaw, _, err := fetcher.FetchBytes(ctx, sigURL); err == nil {
			return sigRaw, nil
		}
	}
	return nil, nil
}

// VerifyMetadataDigest сверяет контрольную сумму метаданных репозитория (sha256, sha512, sha1).
func VerifyMetadataDigest(algo, relPath string, data []byte, expectedHex string, requireChecksum bool) error {
	expectedHex = strings.ToLower(strings.TrimSpace(expectedHex))
	csType := strings.ToLower(strings.TrimSpace(algo))
	if expectedHex == "" {
		if requireChecksum {
			return fmt.Errorf("%w: отсутствует контрольная сумма (%s) для %s", mirror.ErrChecksumMismatch, csType, relPath)
		}
		return nil
	}
	var got string
	switch csType {
	case "sha256", "":
		sum := sha256.Sum256(data)
		got = hex.EncodeToString(sum[:])
	case "sha512":
		sum := sha512.Sum512(data)
		got = hex.EncodeToString(sum[:])
	case "sha", "sha1":
		sum := sha1.Sum(data) //nolint:gosec // legacy compatibility
		got = hex.EncodeToString(sum[:])
	default:
		return fmt.Errorf("%w: неподдерживаемый тип контрольной суммы %q для %s", mirror.ErrChecksumMismatch, csType, relPath)
	}
	if !strings.EqualFold(got, expectedHex) {
		return fmt.Errorf("%w: контрольная сумма %s (%s) не совпадает (ожидалось %s, получено %s)", mirror.ErrChecksumMismatch, relPath, csType, expectedHex, got)
	}
	return nil
}

// LoadOrBackfillProxyKV загружает значения proxy-подпутей из KV-кэша или восстанавливает их скан-функцией.
func LoadOrBackfillProxyKV(
	ctx context.Context,
	rt *repository.PluginRuntime,
	repoID uuid.UUID,
	category string,
	backfillFn func() map[string]string,
) []string {
	if rt == nil || rt.Manager == nil {
		return nil
	}
	if entries, err := rt.Manager.ListKV(ctx, repoID, category); err == nil && len(entries) > 0 {
		out := make([]string, 0, len(entries))
		for _, e := range entries {
			out = append(out, e.Value)
		}
		return out
	}
	if backfillFn == nil {
		return nil
	}
	discovered := backfillFn()
	if len(discovered) == 0 {
		return nil
	}
	keys := make([]string, 0, len(discovered))
	for k := range discovered {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		val := discovered[k]
		_ = rt.Manager.SetKV(ctx, repoID, category, k, val)
		out = append(out, val)
	}
	return out
}
