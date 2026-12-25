package repository

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"artifact-registry/internal/httpclient"

	"github.com/google/uuid"
)

func newTestHTTPClient(t *testing.T) *httpclient.Client {
	t.Helper()
	hc, err := httpclient.New(httpclient.Options{
		Timeout:       10 * time.Second,
		DialTimeout:   5 * time.Second,
		AllowLoopback: true,
	})
	if err != nil {
		t.Fatalf("httpclient.New: %v", err)
	}
	return hc
}

func TestProxyFetchRedirect403ReturnsBadGatewayAndLogsFinalURL(t *testing.T) {
	cdnSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "blocked by cdn", http.StatusForbidden)
	}))
	defer cdnSrv.Close()

	upstreamSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, cdnSrv.URL+"/cdn/filelists.xml.zst", http.StatusFound)
	}))
	defer upstreamSrv.Close()

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, nil))
	pe := &ProxyEngine{
		client: newTestHTTPClient(t),
		logger: logger,
		blocks: make(map[uuid.UUID]*autoBlockState),
	}

	repo := &Repository{
		ID:     uuid.New(),
		Name:   "redos-proxy",
		Format: "rpm",
		Type:   TypeProxy,
		Config: RepositoryConfig{
			Proxy: &ProxyConfig{RemoteURL: upstreamSrv.URL},
		},
	}

	_, err := pe.fetchFromUpstream(context.Background(), repo, "8.0/x86_64/os/repodata/filelists.xml.zst", "", nil, ProxyFetchOptions{}, "k")
	if !errors.Is(err, ErrUpstreamUnavailable) {
		t.Fatalf("expected ErrUpstreamUnavailable (502), got: %v", err)
	}
	if !strings.Contains(err.Error(), "HTTP 403") {
		t.Fatalf("expected HTTP 403 in error, got: %v", err)
	}
	rec := httptest.NewRecorder()
	WriteDomainHTTPError(rec, err)
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("expected HTTP 502 Bad Gateway, got %d (%s)", rec.Code, rec.Body.String())
	}
	if !strings.Contains(logBuf.String(), cdnSrv.URL+"/cdn/filelists.xml.zst") {
		t.Fatalf("expected final_url %s in logs, got: %s", cdnSrv.URL, logBuf.String())
	}
}

func TestCheckUpstreamHostedRejected(t *testing.T) {
	rt := &PluginRuntime{HTTPClient: newTestHTTPClient(t)}
	repo := &Repository{Name: "raw-hosted", Format: "raw", Type: TypeHosted}
	_, err := CheckUpstream(context.Background(), rt, repo)
	if !errors.Is(err, ErrInvalidConfiguration) {
		t.Fatalf("expected ErrInvalidConfiguration for hosted repo, got: %v", err)
	}
}

func TestCheckUpstreamRPMDetectsRedirect403OnFilelists(t *testing.T) {
	cdnSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "forbidden", http.StatusForbidden)
	}))
	defer cdnSrv.Close()

	upstreamSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/8.0/x86_64/os/repodata/repomd.xml":
			w.Header().Set("Content-Type", "application/xml")
			_, _ = fmt.Fprint(w, `<?xml version="1.0"?><repomd>
				<data type="primary"><size>1024</size><location href="repodata/primary.xml.zst"/></data>
				<data type="filelists"><size>49884152</size><location href="repodata/filelists.xml.zst"/></data>
			</repomd>`)
		case "/8.0/x86_64/os/repodata/filelists.xml.zst":
			http.Redirect(w, r, cdnSrv.URL+"/redos/filelists.xml.zst", http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstreamSrv.Close()

	rt := &PluginRuntime{HTTPClient: newTestHTTPClient(t)}
	repo := &Repository{
		ID:     uuid.New(),
		Name:   "redos-proxy",
		Format: "rpm",
		Type:   TypeProxy,
		Config: RepositoryConfig{
			Proxy: &ProxyConfig{RemoteURL: upstreamSrv.URL},
			RPM:   &RPMConfig{Subpaths: []string{"8.0/x86_64/os"}},
		},
	}

	res, err := CheckUpstream(context.Background(), rt, repo)
	if err != nil {
		t.Fatalf("CheckUpstream error: %v", err)
	}
	if res.OK {
		t.Fatalf("expected CheckUpstream to fail when redirected filelists returns 403, got OK: %+v", res)
	}
	if len(res.Steps) != 2 {
		t.Fatalf("expected 2 steps (repomd + filelists), got %d: %+v", len(res.Steps), res.Steps)
	}
	if !res.Steps[0].OK {
		t.Fatalf("expected repomd step OK, got %+v", res.Steps[0])
	}
	if res.Steps[1].OK || res.Steps[1].StatusCode != http.StatusForbidden {
		t.Fatalf("expected filelists step 403 failure, got %+v", res.Steps[1])
	}
	if len(res.Steps[1].Redirects) == 0 || !strings.Contains(res.Steps[1].FinalURL, cdnSrv.URL) {
		t.Fatalf("expected redirect trace to CDN host, got %+v", res.Steps[1])
	}
}

func TestCheckUpstreamRPMHealthyWithRange206(t *testing.T) {
	cdnSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Range") != "" {
			w.Header().Set("Content-Range", "bytes 0-63/1000")
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(bytes.Repeat([]byte("z"), 64))
			return
		}
		_, _ = w.Write(bytes.Repeat([]byte("z"), 100))
	}))
	defer cdnSrv.Close()

	upstreamSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repodata/repomd.xml":
			w.Header().Set("Content-Type", "application/xml")
			_, _ = fmt.Fprint(w, `<?xml version="1.0"?><repomd>
				<data type="filelists"><size>49884152</size><location href="repodata/filelists.xml.zst"/></data>
			</repomd>`)
		case "/repodata/filelists.xml.zst":
			http.Redirect(w, r, cdnSrv.URL+"/filelists.xml.zst", http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstreamSrv.Close()

	rt := &PluginRuntime{HTTPClient: newTestHTTPClient(t)}
	repo := &Repository{
		ID:     uuid.New(),
		Name:   "redos-mirror",
		Format: "rpm",
		Type:   TypeMirroring,
		Config: RepositoryConfig{
			Mirroring: &MirroringConfig{RemoteURL: upstreamSrv.URL},
		},
	}

	res, err := CheckUpstream(context.Background(), rt, repo)
	if err != nil {
		t.Fatalf("CheckUpstream error: %v", err)
	}
	if !res.OK || len(res.Steps) != 2 || res.Steps[1].BytesRead != 64 || res.Steps[1].StatusCode != http.StatusPartialContent {
		t.Fatalf("unexpected healthy RPM result: %+v", res)
	}
}

func TestCheckUpstreamFormats(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/simple/pip/":
			w.Header().Set("Content-Type", "application/vnd.pypi.simple.v1+json")
			_, _ = fmt.Fprintf(w, `{"files":[{"url":"http://%s/files/pip-25.whl"}]}`, r.Host)
		case "/files/pip-25.whl":
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(bytes.Repeat([]byte("P"), 64))
		case "/abbrev":
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"dist-tags":{"latest":"1.0.0"},"versions":{"1.0.0":{"dist":{"tarball":"http://%s/tgz/abbrev.tgz"}}}}`, r.Host)
		case "/tgz/abbrev.tgz":
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(bytes.Repeat([]byte("T"), 64))
		case "/index.yaml":
			w.Header().Set("Content-Type", "application/yaml")
			_, _ = fmt.Fprintf(w, "apiVersion: v1\nentries:\n  demo:\n    - urls:\n      - http://%s/charts/demo-0.1.0.tgz\n", r.Host)
		case "/charts/demo-0.1.0.tgz":
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(bytes.Repeat([]byte("H"), 64))
		case "/v3/index.json":
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"resources":[{"@id":"http://%s/pkgbase/","@type":"PackageBaseAddress/3.0.0"}]}`, r.Host)
		case "/pkgbase/newtonsoft.json/index.json":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"versions":["13.0.3"]}`))
		case "/golang.org/x/text/@latest":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"Version":"v0.20.0"}`))
		case "/config.json":
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"dl":"http://%s/dl"}`, r.Host)
		case "/org/slf4j/slf4j-api/maven-metadata.xml":
			w.Header().Set("Content-Type", "application/xml")
			_, _ = w.Write([]byte(`<metadata><groupId>org.slf4j</groupId></metadata>`))
		case "/v2/":
			w.Header().Set("Docker-Distribution-Api-Version", "registry/2.0")
			_, _ = w.Write([]byte(`{}`))
		case "/dists/stable/InRelease":
			_, _ = w.Write([]byte("Suite: stable\nSHA256:\n deadbeef 123 main/binary-amd64/Packages.xz\n"))
		case "/dists/stable/main/binary-amd64/Packages.xz":
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(bytes.Repeat([]byte("A"), 64))
		default:
			_, _ = w.Write([]byte("ok"))
		}
	}))
	defer srv.Close()

	rt := &PluginRuntime{HTTPClient: newTestHTTPClient(t)}
	cases := []struct {
		format    string
		apt       *APTConfig
		wantSteps int
	}{
		{"apt", &APTConfig{Distribution: "stable"}, 2},
		{"pypi", nil, 2},
		{"npm", nil, 2},
		{"helm", nil, 2},
		{"nuget", nil, 2},
		{"go", nil, 1},
		{"cargo", nil, 1},
		{"maven2", nil, 1},
		{"oci", nil, 1},
		{"raw", nil, 1},
	}

	for _, tc := range cases {
		t.Run(tc.format, func(t *testing.T) {
			repo := &Repository{
				ID:     uuid.New(),
				Name:   tc.format + "-proxy",
				Format: tc.format,
				Type:   TypeProxy,
				Config: RepositoryConfig{
					Proxy: &ProxyConfig{RemoteURL: srv.URL},
					APT:   tc.apt,
				},
			}
			res, err := CheckUpstream(context.Background(), rt, repo)
			if err != nil {
				t.Fatalf("CheckUpstream(%s) error: %v", tc.format, err)
			}
			if !res.OK {
				t.Fatalf("CheckUpstream(%s) failed: %+v", tc.format, res)
			}
			if len(res.Steps) != tc.wantSteps {
				t.Fatalf("CheckUpstream(%s): expected %d steps, got %d (%+v)", tc.format, tc.wantSteps, len(res.Steps), res.Steps)
			}
		})
	}
}

func TestProxyFetchRejectsHTMLDirectoryListing(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/8.0":
			http.Redirect(w, r, "/8.0/", http.StatusMovedPermanently)
		case "/8.0/":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte("<html><body><h1>Index of /8.0/</h1></body></html>"))
		case "/portal-error.rpm":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte("<html><body>Access Portal</body></html>"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, nil))
	pe, err := NewProxyEngine(&Manager{}, nil, newTestHTTPClient(t), logger)
	if err != nil {
		t.Fatalf("NewProxyEngine: %v", err)
	}
	defer pe.Close()

	repo := &Repository{
		ID:     uuid.New(),
		Name:   "redos-proxy",
		Format: "rpm",
		Type:   TypeProxy,
		Config: RepositoryConfig{
			Proxy: &ProxyConfig{
				RemoteURL:               srv.URL,
				NegativeCacheEnabled:    true,
				NegativeCacheTTLMinutes: 5,
			},
		},
	}

	// 1. RejectHTML отклоняет 301 -> /8.0/ (text/html) без обращения к content.PutAsset
	_, err = pe.fetchFromUpstream(context.Background(), repo, "8.0", "", nil, ProxyFetchOptions{
		Kind:       "rpm",
		RejectHTML: true,
	}, "neg:8.0")
	if !errors.Is(err, ErrAssetNotFound) {
		t.Fatalf("expected ErrAssetNotFound for /8.0 directory listing, got %v", err)
	}

	// 2. RejectHTML отклоняет 200 text/html даже без завершающего '/' в finalURL
	_, err = pe.fetchFromUpstream(context.Background(), repo, "portal-error.rpm", "", nil, ProxyFetchOptions{
		Kind:       "rpm",
		RejectHTML: true,
	}, "neg:portal-error.rpm")
	if !errors.Is(err, ErrAssetNotFound) {
		t.Fatalf("expected ErrAssetNotFound for text/html response, got %v", err)
	}

	// 3. RejectDirRedirect (режим raw) отклоняет редирект /8.0 -> /8.0/ (text/html)
	_, err = pe.fetchFromUpstream(context.Background(), repo, "8.0", "", nil, ProxyFetchOptions{
		Kind:              "raw",
		RejectDirRedirect: true,
	}, "neg:raw:8.0")
	if !errors.Is(err, ErrAssetNotFound) {
		t.Fatalf("expected ErrAssetNotFound for raw dir redirect, got %v", err)
	}

	if pe.isAutoBlocked(repo.ID) {
		t.Fatalf("upstream should not be auto-blocked on rejected HTML responses")
	}
	if !strings.Contains(logBuf.String(), "proxy rejected HTML directory/unexpected response") {
		t.Fatalf("expected warning log about rejected HTML response, got: %s", logBuf.String())
	}
}
