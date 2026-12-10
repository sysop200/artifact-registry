package shared

import (
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"strings"
	"testing"

	"artifact-registry/internal/mirror"
	"artifact-registry/internal/repository"

	"github.com/google/uuid"
)

func TestRepoLockMapDeterministic(t *testing.T) {
	m := NewRepoLockMap()
	id1 := uuid.New()
	id2 := uuid.New()
	if m.Mutex(id1) != m.Mutex(id1) {
		t.Fatal("same repoID should return same mutex instance")
	}
	if m.Mutex(id1) == m.Mutex(id2) {
		t.Fatal("different repoIDs must get distinct mutex instances")
	}
}

func TestOpenCompressedReaderGzipAndRaw(t *testing.T) {
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	_, _ = gw.Write([]byte("hello-shared-compression"))
	_ = gw.Close()

	r, cleanup, err := OpenCompressedReader("primary.xml.gz", buf.Bytes())
	if err != nil {
		t.Fatalf("OpenCompressedReader gz error: %v", err)
	}
	got, err := io.ReadAll(r)
	cleanup()
	if err != nil || string(got) != "hello-shared-compression" {
		t.Fatalf("decompressed mismatch: got=%q err=%v", got, err)
	}

	rawR, rawCleanup, err := OpenCompressedReader("Packages", []byte("plain"))
	if err != nil {
		t.Fatalf("OpenCompressedReader raw error: %v", err)
	}
	gotRaw, _ := io.ReadAll(rawR)
	rawCleanup()
	if string(gotRaw) != "plain" {
		t.Fatalf("raw mismatch: %q", gotRaw)
	}
}

func TestVerifyMetadataDigestAndGPGPreflight(t *testing.T) {
	data := []byte("sample-metadata")
	if err := VerifyMetadataDigest("sha256", "Release", data, "", true); !errors.Is(err, mirror.ErrChecksumMismatch) {
		t.Fatalf("expected ErrChecksumMismatch for missing required checksum, got %v", err)
	}
	if err := VerifyMetadataDigest("sha256", "Release", data, "0000", true); !errors.Is(err, mirror.ErrChecksumMismatch) {
		t.Fatalf("expected ErrChecksumMismatch for mismatched checksum, got %v", err)
	}
	cfg := &repository.MirroringConfig{VerifyUpstreamGPG: true}
	if err := CheckUpstreamGPGPreflight(cfg, "rpm", "test-repo", nil); !errors.Is(err, mirror.ErrUpstreamGPGVerifyFailed) || !strings.Contains(err.Error(), "GPG") {
		t.Fatalf("expected ErrUpstreamGPGVerifyFailed, got %v", err)
	}
}
