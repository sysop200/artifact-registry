package mirror_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"artifact-registry/internal/httpclient"
	"artifact-registry/internal/mirror"
	"artifact-registry/internal/repository"
)

func TestFilterPackages(t *testing.T) {
	entries := []mirror.PackageEntry{
		{Name: "nginx", Version: "1.24.0-1", Arch: "x86_64", Path: "Packages/nginx-1.24.0-1.x86_64.rpm"},
		{Name: "nginx", Version: "1.26.2-1", Arch: "x86_64", Path: "Packages/nginx-1.26.2-1.x86_64.rpm"},
		{Name: "nginx", Version: "1.25.1-1", Arch: "x86_64", Path: "Packages/nginx-1.25.1-1.x86_64.rpm"},
		{Name: "nginx-debuginfo", Version: "1.26.2-1", Arch: "x86_64", Path: "Packages/nginx-debuginfo-1.26.2-1.x86_64.rpm"},
		{Name: "nginx", Version: "1.26.2-1", Arch: "src", Path: "SRPMS/nginx-1.26.2-1.src.rpm"},
		{Name: "nginx", Version: "1.26.2-1", Arch: "aarch64", Path: "Packages/nginx-1.26.2-1.aarch64.rpm"},
		{Name: "curl", Version: "8.5.0-1", Arch: "x86_64", Path: "Packages/curl-8.5.0-1.x86_64.rpm"},
		{Name: "ca-certificates", Version: "2024.1", Arch: "noarch", Path: "Packages/ca-certificates-2024.1.noarch.rpm"},
	}

	cfg := &repository.MirroringConfig{
		Architectures:     []string{"x86_64", "noarch"},
		ExcludeDebugInfo:  true,
		ExcludeSource:     true,
		ExcludeRegex:      "^curl$",
		KeepLastNVersions: 2,
	}

	kept, filteredOut := mirror.FilterPackages(entries, cfg)
	if len(kept) != 3 {
		t.Fatalf("expected 3 kept packages, got %d: %+v", len(kept), kept)
	}
	if filteredOut != 5 {
		t.Fatalf("expected 5 filtered out, got %d", filteredOut)
	}
	// Должны остаться nginx 1.26.2-1, nginx 1.25.1-1 и ca-certificates 2024.1
	want := map[string]bool{
		"Packages/nginx-1.26.2-1.x86_64.rpm":      true,
		"Packages/nginx-1.25.1-1.x86_64.rpm":      true,
		"Packages/ca-certificates-2024.1.noarch.rpm": true,
	}
	for _, k := range kept {
		if !want[k.Path] {
			t.Errorf("unexpected package kept: %s (%s)", k.Path, k.Version)
		}
	}
}

func TestFetcherDownloadAndChecksumVerification(t *testing.T) {
	payload := []byte("mock-rpm-binary-payload-for-mirror-test")
	sum := sha256.Sum256(payload)
	goodSHA := hex.EncodeToString(sum[:])

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer secret-tok" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/x-rpm")
		_, _ = w.Write(payload)
	}))
	defer srv.Close()

	hc, err := httpclient.New(httpclient.Options{
		Timeout:       10 * time.Second,
		DialTimeout:   5 * time.Second,
		AllowLoopback: true,
	})
	if err != nil {
		t.Fatalf("new httpclient: %v", err)
	}

	fetcher := mirror.NewFetcher(hc, "bearer", "", "secret-tok", 0)
	dl, err := fetcher.DownloadToTempFile(context.Background(), srv.URL+"/pkg.rpm", goodSHA, "", nil)
	if err != nil {
		t.Fatalf("expected valid download, got error: %v", err)
	}
	defer dl.Cleanup()
	if dl.SHA256 != goodSHA || dl.Size != int64(len(payload)) {
		t.Fatalf("unexpected download stats: sha=%s size=%d", dl.SHA256, dl.Size)
	}

	// Проверка отклонения несовпадающего SHA-256
	_, err = fetcher.DownloadToTempFile(context.Background(), srv.URL+"/pkg.rpm", "0000000000000000000000000000000000000000000000000000000000000000", "", nil)
	if !errors.Is(err, mirror.ErrChecksumMismatch) {
		t.Fatalf("expected ErrChecksumMismatch, got %v", err)
	}
}

func TestValidateFilters(t *testing.T) {
	if err := mirror.ValidateFilters(&repository.MirroringConfig{
		IncludeRegex: "^nginx-[0-9]+",
		ExcludeRegex: `\.src\.rpm$`,
	}); err != nil {
		t.Fatalf("expected valid filters to pass, got %v", err)
	}

	if err := mirror.ValidateFilters(&repository.MirroringConfig{
		IncludeRegex: "[unclosed",
	}); !errors.Is(err, repository.ErrInvalidConfiguration) {
		t.Fatalf("expected ErrInvalidConfiguration for bad include_regex, got %v", err)
	}
}
