package apt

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
		Name: "apt-mirror-test",
		Type: repository.TypeMirroring,
		Config: repository.RepositoryConfig{
			Mirroring: &repository.MirroringConfig{
				RemoteURL:         "https://mirror.example.org/debian",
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

func TestMirrorDiscoverIndexChecksumMismatch(t *testing.T) {
	kp, err := gpg.GenerateKey("APT Test Upstream", "apt@upstream.local")
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}

	var validGz bytes.Buffer
	gw := gzip.NewWriter(&validGz)
	_, _ = gw.Write([]byte("Package: demo\nVersion: 1.0\nArchitecture: amd64\nFilename: pool/main/d/demo/demo_1.0_amd64.deb\nSize: 4\nSHA256: " + stringsRepeat0() + "\n\n"))
	_ = gw.Close()
	validSum := sha256.Sum256(validGz.Bytes())
	validHex := hex.EncodeToString(validSum[:])

	tamperedGz := []byte("not-the-signed-packages-index")

	releaseBody := fmt.Sprintf("Origin: Test\nSuite: stable\nCodename: stable\nArchitectures: amd64\nComponents: main\nSHA256:\n %s %d main/binary-amd64/Packages.gz\n", validHex, validGz.Len())
	inReleaseSigned, err := gpg.SignCleartext(kp.PrivateArmored, []byte(releaseBody))
	if err != nil {
		t.Fatalf("SignCleartext: %v", err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/dists/stable/InRelease":
			_, _ = w.Write(inReleaseSigned)
		case "/dists/stable/main/binary-amd64/Packages.gz":
			_, _ = w.Write(tamperedGz)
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
		Name: "apt-mirror-mitm",
		Type: repository.TypeMirroring,
		Config: repository.RepositoryConfig{
			APT: &repository.APTConfig{Distribution: "stable", Component: "main"},
			Mirroring: &repository.MirroringConfig{
				RemoteURL:         srv.URL,
				SigningMode:       repository.MirrorSignReSign,
				VerifyUpstreamGPG: true,
				UpstreamGPGKey:    kp.PublicArmored,
				Architectures:     []string{"amd64"},
				Components:        []string{"main"},
			},
		},
	}

	_, err = drv.Discover(context.Background(), repo, fetcher)
	if !errors.Is(err, mirror.ErrChecksumMismatch) {
		t.Fatalf("expected ErrChecksumMismatch on tampered Packages.gz, got %v", err)
	}
}

func stringsRepeat0() string {
	b := make([]byte, 64)
	for i := range b {
		b[i] = '0'
	}
	return string(b)
}
