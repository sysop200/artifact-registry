package mirror

import (
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"artifact-registry/internal/httpclient"
)

const maxIndexSizeBytes = 256 << 20 // 256 MiB для индексных файлов

// BandwidthLimiter реализует потокобезопасный token-bucket ограничитель скорости (байт/сек).
type BandwidthLimiter struct {
	mu           sync.Mutex
	bytesPerSec  int64
	tokens       float64
	maxBurst     float64
	lastRefillAt time.Time
}

func NewBandwidthLimiter(maxMBps int) *BandwidthLimiter {
	if maxMBps <= 0 {
		return nil
	}
	bps := int64(maxMBps) * 1024 * 1024
	return &BandwidthLimiter{
		bytesPerSec:  bps,
		tokens:       float64(bps),
		maxBurst:     float64(bps),
		lastRefillAt: time.Now(),
	}
}

func (l *BandwidthLimiter) Wait(ctx context.Context, n int) error {
	if l == nil || n <= 0 {
		return nil
	}
	for {
		l.mu.Lock()
		now := time.Now()
		elapsed := now.Sub(l.lastRefillAt).Seconds()
		if elapsed > 0 {
			l.tokens += elapsed * float64(l.bytesPerSec)
			if l.tokens > l.maxBurst {
				l.tokens = l.maxBurst
			}
			l.lastRefillAt = now
		}
		if l.tokens >= float64(n) {
			l.tokens -= float64(n)
			l.mu.Unlock()
			return nil
		}
		deficit := float64(n) - l.tokens
		l.tokens = 0
		waitDur := time.Duration(deficit/float64(l.bytesPerSec)*float64(time.Second)) + time.Millisecond
		l.mu.Unlock()

		timer := time.NewTimer(waitDur)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
			return nil
		}
	}
}

// Fetcher выполняет HTTP-запросы к upstream через защищённый httpclient (Anti-SSRF, TrustStore, HTTP Proxy).
type Fetcher struct {
	httpClient *httpclient.Client
	authType   string
	username   string
	password   string
	limiter    *BandwidthLimiter
}

func NewFetcher(client *httpclient.Client, authType, username, password string, maxMBps int) *Fetcher {
	return &Fetcher{
		httpClient: client,
		authType:   strings.ToLower(strings.TrimSpace(authType)),
		username:   username,
		password:   password,
		limiter:    NewBandwidthLimiter(maxMBps),
	}
}

func (f *Fetcher) applyAuth(req *http.Request) {
	switch f.authType {
	case "basic":
		if f.username != "" || f.password != "" {
			req.SetBasicAuth(f.username, f.password)
		}
	case "bearer":
		if f.password != "" {
			req.Header.Set("Authorization", "Bearer "+f.password)
		}
	}
}

// FetchBytes загружает индексный файл целиком в память (с ретраями до 3 попыток).
func (f *Fetcher) FetchBytes(ctx context.Context, rawURL string) ([]byte, string, error) {
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return nil, "", ctx.Err()
			case <-time.After(time.Duration(attempt) * 500 * time.Millisecond):
			}
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
		if err != nil {
			return nil, "", err
		}
		f.applyAuth(req)
		resp, err := f.httpClient.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusUnauthorized {
			_ = resp.Body.Close()
			return nil, "", fmt.Errorf("upstream HTTP %d for %s", resp.StatusCode, rawURL)
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			_ = resp.Body.Close()
			lastErr = fmt.Errorf("upstream HTTP %d for %s", resp.StatusCode, rawURL)
			continue
		}
		ct := resp.Header.Get("Content-Type")
		data, readErr := io.ReadAll(io.LimitReader(resp.Body, maxIndexSizeBytes+1))
		_ = resp.Body.Close()
		if readErr != nil {
			lastErr = readErr
			continue
		}
		if int64(len(data)) > maxIndexSizeBytes {
			return nil, "", fmt.Errorf("index file %s exceeds %d bytes limit", rawURL, maxIndexSizeBytes)
		}
		return data, ct, nil
	}
	return nil, "", lastErr
}

// DownloadedFile содержит путь к временному файлу, его размер и проверенные контрольные суммы.
type DownloadedFile struct {
	TempPath    string
	Size        int64
	ContentType string
	SHA256      string
	SHA1        string
}

func (d *DownloadedFile) Cleanup() {
	if d != nil && d.TempPath != "" {
		_ = os.Remove(d.TempPath)
	}
}

// DownloadToTempFile потоково скачивает пакет во временный файл с ограничением скорости,
// ретраями и проверкой SHA-256 / SHA-1. Вызывающий обязан вызвать Cleanup().
func (f *Fetcher) DownloadToTempFile(
	ctx context.Context,
	rawURL string,
	expectedSHA256 string,
	expectedSHA1 string,
	onProgress func(deltaBytes int64),
) (*DownloadedFile, error) {
	expectedSHA256 = strings.ToLower(strings.TrimSpace(expectedSHA256))
	expectedSHA1 = strings.ToLower(strings.TrimSpace(expectedSHA1))

	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(time.Duration(attempt) * time.Second):
			}
		}

		req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
		if err != nil {
			return nil, err
		}
		f.applyAuth(req)

		resp, err := f.httpClient.DoStream(req)
		if err != nil {
			lastErr = err
			continue
		}
		if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusUnauthorized {
			_ = resp.Body.Close()
			return nil, fmt.Errorf("upstream HTTP %d for %s", resp.StatusCode, rawURL)
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			_ = resp.Body.Close()
			lastErr = fmt.Errorf("upstream HTTP %d for %s", resp.StatusCode, rawURL)
			continue
		}

		tmp, err := os.CreateTemp("", "ar-mirror-*.bin")
		if err != nil {
			_ = resp.Body.Close()
			return nil, err
		}
		tmpPath := tmp.Name()

		h256 := sha256.New()
		h1 := sha1.New()
		mw := io.MultiWriter(tmp, h256, h1)

		buf := make([]byte, 64*1024)
		var written int64
		var copyErr error
		for {
			if ctx.Err() != nil {
				copyErr = ctx.Err()
				break
			}
			nr, rerr := resp.Body.Read(buf)
			if nr > 0 {
				if f.limiter != nil {
					if lerr := f.limiter.Wait(ctx, nr); lerr != nil {
						copyErr = lerr
						break
					}
				}
				nw, werr := mw.Write(buf[:nr])
				written += int64(nw)
				if onProgress != nil && nw > 0 {
					onProgress(int64(nw))
				}
				if werr != nil {
					copyErr = werr
					break
				}
			}
			if rerr == io.EOF {
				break
			}
			if rerr != nil {
				copyErr = rerr
				break
			}
		}
		_ = resp.Body.Close()
		_ = tmp.Close()

		if copyErr != nil {
			_ = os.Remove(tmpPath)
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			lastErr = copyErr
			continue
		}

		got256 := hex.EncodeToString(h256.Sum(nil))
		got1 := hex.EncodeToString(h1.Sum(nil))
		if expectedSHA256 != "" && got256 != expectedSHA256 {
			_ = os.Remove(tmpPath)
			lastErr = fmt.Errorf("%w: expected sha256 %s, got %s (%s)", ErrChecksumMismatch, expectedSHA256, got256, rawURL)
			continue
		}
		if expectedSHA256 == "" && expectedSHA1 != "" && got1 != expectedSHA1 {
			_ = os.Remove(tmpPath)
			lastErr = fmt.Errorf("%w: expected sha1 %s, got %s (%s)", ErrChecksumMismatch, expectedSHA1, got1, rawURL)
			continue
		}

		return &DownloadedFile{
			TempPath:    tmpPath,
			Size:        written,
			ContentType: resp.Header.Get("Content-Type"),
			SHA256:      got256,
			SHA1:        got1,
		}, nil
	}
	return nil, lastErr
}
