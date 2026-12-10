package rpm

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"artifact-registry/internal/gpg"
	"artifact-registry/internal/httpclient"
	"artifact-registry/internal/mirror"
	"artifact-registry/internal/repository"
)

func TestMirrorDiscoverGPGFailClosed(t *testing.T) {
	drv := NewMirrorDriver(nil)
	repo := &repository.Repository{
		Name: "rpm-mirror-test",
		Type: repository.TypeMirroring,
		Config: repository.RepositoryConfig{
			Mirroring: &repository.MirroringConfig{
				RemoteURL:         "https://mirror.example.org/redos",
				VerifyUpstreamGPG: true,
				UpstreamGPGKey:    "",
			},
		},
	}
	_, err := drv.Discover(context.Background(), repo, nil)
	if !errors.Is(err, mirror.ErrUpstreamGPGVerifyFailed) {
		t.Fatalf("expected ErrUpstreamGPGVerifyFailed when verify_upstream_gpg=true without key, got %v", err)
	}
}

func TestMirrorDiscoverRepomdChecksumMismatch(t *testing.T) {
	kp, err := gpg.GenerateKey("RPM Test Upstream", "rpm@upstream.local")
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}

	var validPrimaryGz bytes.Buffer
	gw := gzip.NewWriter(&validPrimaryGz)
	_, _ = gw.Write([]byte(`<?xml version="1.0"?><metadata packages="0"></metadata>`))
	_ = gw.Close()
	sum := sha256.Sum256(validPrimaryGz.Bytes())
	validHex := hex.EncodeToString(sum[:])

	repomd := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<repomd xmlns="http://linux.duke.edu/metadata/repo">
  <data type="primary">
    <checksum type="sha256">%s</checksum>
    <location href="repodata/primary.xml.gz"/>
  </data>
</repomd>`, validHex)
	repomdAsc, err := gpg.SignDetachedArmored(kp.PrivateArmored, []byte(repomd))
	if err != nil {
		t.Fatalf("SignDetachedArmored: %v", err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repodata/repomd.xml":
			_, _ = w.Write([]byte(repomd))
		case "/repodata/repomd.xml.asc":
			_, _ = w.Write(repomdAsc)
		case "/repodata/primary.xml.gz":
			_, _ = w.Write([]byte("tampered-primary-xml"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	hc, err := httpclient.New(httpclient.Options{Timeout: 5 * time.Second, DialTimeout: 2 * time.Second, AllowLoopback: true})
	if err != nil {
		t.Fatalf("httpclient: %v", err)
	}
	fetcher := mirror.NewFetcher(hc, "", "", "", 0)
	drv := NewMirrorDriver(nil)
	repo := &repository.Repository{
		Name: "rpm-mirror-mitm",
		Type: repository.TypeMirroring,
		Config: repository.RepositoryConfig{
			Mirroring: &repository.MirroringConfig{
				RemoteURL:         srv.URL,
				SigningMode:       repository.MirrorSignReSign,
				VerifyUpstreamGPG: true,
				UpstreamGPGKey:    kp.PublicArmored,
			},
		},
	}

	_, err = drv.Discover(context.Background(), repo, fetcher)
	if !errors.Is(err, mirror.ErrChecksumMismatch) {
		t.Fatalf("expected ErrChecksumMismatch on tampered primary.xml.gz, got %v", err)
	}
}

func TestStreamParsePrimaryXMLBombGuard(t *testing.T) {
	oversized := bytes.NewReader([]byte(`<?xml version="1.0"?><metadata>` + string(bytes.Repeat([]byte(" "), 2048)) + `</metadata>`))
	if _, err := streamParsePrimaryXMLWithLimits(oversized, "https://mirror.example.org", 512, 100); !errors.Is(err, repository.ErrPayloadTooLarge) {
		t.Fatalf("expected ErrPayloadTooLarge on oversized decompressed XML, got %v", err)
	}

	manyEntries := bytes.NewReader([]byte(`<?xml version="1.0"?><metadata><package type="rpm"><name>a</name><location href="a.rpm"/></package><package type="rpm"><name>b</name><location href="b.rpm"/></package></metadata>`))
	if _, err := streamParsePrimaryXMLWithLimits(manyEntries, "https://mirror.example.org", 64<<10, 1); err == nil {
		t.Fatal("expected error when entries exceed maxEntries")
	}
}
