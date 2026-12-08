package httpclient

import (
	"bufio"
	"context"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestAntiSSRFValidateIP(t *testing.T) {
	strict, err := New(Options{})
	if err != nil {
		t.Fatalf("New strict client: %v", err)
	}

	blockedCases := []struct {
		ip      string
		wantErr error
	}{
		{"169.254.169.254", ErrMetadataAccess},
		{"169.254.170.2", ErrMetadataAccess},
		{"fd00:ec2::254", ErrMetadataAccess},
		{"127.0.0.1", ErrSSRFBlocked},
		{"::1", ErrSSRFBlocked},
		{"10.0.0.5", ErrSSRFBlocked},
		{"172.16.10.20", ErrSSRFBlocked},
		{"192.168.1.100", ErrSSRFBlocked},
		{"100.64.0.1", ErrSSRFBlocked},
		{"0.0.0.0", ErrSSRFBlocked},
	}
	for _, tc := range blockedCases {
		err := strict.ValidateIP(net.ParseIP(tc.ip))
		if !errors.Is(err, tc.wantErr) {
			t.Errorf("ValidateIP(%s) = %v, want %v", tc.ip, err, tc.wantErr)
		}
	}

	// Публичный адрес разрешён
	if err := strict.ValidateIP(net.ParseIP("93.184.216.34")); err != nil {
		t.Errorf("public IP should be allowed, got: %v", err)
	}

	// Whitelist разрешает корпоративную сеть, но НИКОГДА не разрешает cloud metadata
	withAllow, err := New(Options{
		AllowPrivateCIDRs: []string{"10.10.0.0/16", "169.254.169.254/32"},
		AllowLoopback:     true,
	})
	if err != nil {
		t.Fatalf("New whitelisted client: %v", err)
	}
	if err := withAllow.ValidateIP(net.ParseIP("10.10.5.7")); err != nil {
		t.Errorf("whitelisted private IP should be allowed, got: %v", err)
	}
	if err := withAllow.ValidateIP(net.ParseIP("127.0.0.1")); err != nil {
		t.Errorf("loopback should be allowed when AllowLoopback=true, got: %v", err)
	}
	if err := withAllow.ValidateIP(net.ParseIP("169.254.169.254")); !errors.Is(err, ErrMetadataAccess) {
		t.Errorf("cloud metadata MUST remain blocked even if whitelisted, got: %v", err)
	}
}

func TestDynamicAntiSSRFWhitelist(t *testing.T) {
	c, err := New(Options{
		AllowPrivateCIDRs: []string{"192.168.10.0/24"},
	})
	if err != nil {
		t.Fatalf("New client: %v", err)
	}

	// До обновления 10.227.5.52 заблокирован, а статическая подсеть разрешена
	if err := c.ValidateIP(net.ParseIP("10.227.5.52")); !errors.Is(err, ErrSSRFBlocked) {
		t.Fatalf("expected 10.227.5.52 blocked before update, got: %v", err)
	}
	if err := c.ValidateIP(net.ParseIP("192.168.10.5")); err != nil {
		t.Fatalf("expected static CIDR allowed, got: %v", err)
	}

	// Некорректный CIDR должен возвращать ошибку и не ломать текущую конфигурацию
	if err := c.SetProxyConfig(ProxySettings{AllowPrivateCIDRs: []string{"not-a-cidr"}}); err == nil {
		t.Fatal("expected error for invalid CIDR")
	}

	// Горячее добавление динамического белого списка
	if err := c.SetProxyConfig(ProxySettings{
		AllowPrivateCIDRs: []string{"10.227.5.52", "172.20.0.0/16", "169.254.169.254/32"},
	}); err != nil {
		t.Fatalf("SetProxyConfig valid: %v", err)
	}

	if err := c.ValidateIP(net.ParseIP("10.227.5.52")); err != nil {
		t.Errorf("dynamically whitelisted IP should be allowed, got: %v", err)
	}
	if err := c.ValidateIP(net.ParseIP("172.20.1.2")); err != nil {
		t.Errorf("dynamically whitelisted CIDR should be allowed, got: %v", err)
	}
	if err := c.ValidateIP(net.ParseIP("192.168.10.5")); err != nil {
		t.Errorf("static CIDR must remain allowed after dynamic update, got: %v", err)
	}
	if err := c.ValidateIP(net.ParseIP("10.227.5.53")); !errors.Is(err, ErrSSRFBlocked) {
		t.Errorf("non-whitelisted IP 10.227.5.53 should remain blocked, got: %v", err)
	}
	if err := c.ValidateIP(net.ParseIP("169.254.169.254")); !errors.Is(err, ErrMetadataAccess) {
		t.Errorf("cloud metadata MUST remain blocked even in dynamic whitelist, got: %v", err)
	}
}

func TestDialValidatedIPsStaggeredFallback(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer func() { _ = ln.Close() }()

	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()

	_, portStr, _ := net.SplitHostPort(ln.Addr().String())
	portNum, _ := strconv.Atoi(portStr)
	if portNum <= 0 {
		t.Fatalf("unexpected port %s", portStr)
	}

	// Первый IP — TEST-NET-1 (недоступен / таймаут), второй — рабочий loopback.
	// С staggered Happy Eyeballs подключение должно пройти за < 2s вместо 5s таймаута.
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	start := time.Now()
	conn, err := dialValidatedIPs(context.Background(), dialer, "tcp", portStr, []net.IP{
		net.ParseIP("192.0.2.1"),
		net.ParseIP("127.0.0.1"),
	})
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("dialValidatedIPs failed: %v", err)
	}
	_ = conn.Close()
	if elapsed > 2*time.Second {
		t.Fatalf("expected staggered fallback in < 2s, took %v", elapsed)
	}
}

func TestNormalizeHostPort(t *testing.T) {
	cases := []struct {
		in       string
		wantHost string
		wantHP   string
		wantErr  bool
	}{
		{"registry.npmjs.org", "registry.npmjs.org", "registry.npmjs.org:443", false},
		{"registry.npmjs.org:8443", "registry.npmjs.org", "registry.npmjs.org:8443", false},
		{"https://registry.npmjs.org", "registry.npmjs.org", "registry.npmjs.org:443", false},
		{"https://registry.npmjs.org:8443/package", "registry.npmjs.org", "registry.npmjs.org:8443", false},
		{"[::1]:8443", "::1", "[::1]:8443", false},
		{"", "", "", true},
		{"https://", "", "", true},
	}
	for _, tc := range cases {
		host, hp, err := NormalizeHostPort(tc.in, "443")
		if (err != nil) != tc.wantErr {
			t.Errorf("NormalizeHostPort(%q) err=%v, wantErr=%v", tc.in, err, tc.wantErr)
			continue
		}
		if host != tc.wantHost || hp != tc.wantHP {
			t.Errorf("NormalizeHostPort(%q) = (%q, %q), want (%q, %q)", tc.in, host, hp, tc.wantHost, tc.wantHP)
		}
	}
}

func TestReadEnvProxy(t *testing.T) {
	t.Setenv("HTTP_PROXY", "")
	t.Setenv("http_proxy", "http://lower-proxy:3128")
	t.Setenv("HTTPS_PROXY", "http://upper-https:8080")
	t.Setenv("https_proxy", "")
	t.Setenv("NO_PROXY", "localhost,127.0.0.1")

	h, hs, np := ReadEnvProxy()
	if h != "http://lower-proxy:3128" || hs != "http://upper-https:8080" || np != "localhost,127.0.0.1" {
		t.Fatalf("unexpected ReadEnvProxy: (%q, %q, %q)", h, hs, np)
	}
}

func TestFetchPeerCertificatesViaProxyAndDirect(t *testing.T) {
	tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer tlsSrv.Close()

	tlsAddr := strings.TrimPrefix(tlsSrv.URL, "https://")

	// Mock HTTP CONNECT прокси на loopback
	proxyLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("proxy listen: %v", err)
	}
	defer func() { _ = proxyLn.Close() }()

	type connectInfo struct {
		target string
		auth   string
	}
	connectCh := make(chan connectInfo, 2)
	go func() {
		for {
			cliConn, err := proxyLn.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer func() { _ = c.Close() }()
				br := bufio.NewReader(c)
				req, err := http.ReadRequest(br)
				if err != nil {
					return
				}
				connectCh <- connectInfo{
					target: req.RequestURI,
					auth:   req.Header.Get("Proxy-Authorization"),
				}
				if req.Method != http.MethodConnect {
					_, _ = io.WriteString(c, "HTTP/1.1 405 Method Not Allowed\r\n\r\n")
					return
				}
				upConn, err := net.Dial("tcp", tlsAddr)
				if err != nil {
					_, _ = io.WriteString(c, "HTTP/1.1 502 Bad Gateway\r\n\r\n")
					return
				}
				defer func() { _ = upConn.Close() }()
				_, _ = io.WriteString(c, "HTTP/1.1 200 Connection Established\r\n\r\n")
				done := make(chan struct{}, 2)
				go func() { _, _ = io.Copy(upConn, br); done <- struct{}{} }()
				go func() { _, _ = io.Copy(c, upConn); done <- struct{}{} }()
				<-done
			}(cliConn)
		}
	}()

	// 1. Тест через прокси (даже с AllowLoopback: false и URL со схемой https://)
	c, err := New(Options{})
	if err != nil {
		t.Fatalf("New client: %v", err)
	}
	if err := c.SetProxyConfig(ProxySettings{
		Enabled:       true,
		HTTPSProxyURL: "http://alice:secret@" + proxyLn.Addr().String(),
	}); err != nil {
		t.Fatalf("SetProxyConfig: %v", err)
	}

	certs, normalized, err := c.FetchPeerCertificates(context.Background(), "https://registry.npmjs.org")
	if err != nil {
		t.Fatalf("FetchPeerCertificates via proxy failed: %v", err)
	}
	if normalized != "registry.npmjs.org:443" {
		t.Fatalf("normalized = %q, want registry.npmjs.org:443", normalized)
	}
	if len(certs) == 0 {
		t.Fatal("expected at least 1 peer certificate")
	}
	ci := <-connectCh
	if ci.target != "registry.npmjs.org:443" {
		t.Errorf("proxy CONNECT target = %q, want registry.npmjs.org:443", ci.target)
	}
	wantAuth := "Basic " + base64.StdEncoding.EncodeToString([]byte("alice:secret"))
	if ci.auth != wantAuth {
		t.Errorf("proxy auth = %q, want %q", ci.auth, wantAuth)
	}

	// 2. Тест прямого подключения с AllowLoopback=true
	directClient, err := New(Options{AllowLoopback: true})
	if err != nil {
		t.Fatalf("New direct client: %v", err)
	}
	certsDirect, _, err := directClient.FetchPeerCertificates(context.Background(), tlsSrv.URL)
	if err != nil {
		t.Fatalf("FetchPeerCertificates direct failed: %v", err)
	}
	if len(certsDirect) == 0 {
		t.Fatal("expected peer certificate in direct mode")
	}
}

func TestVerifyHostTLS(t *testing.T) {
	tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer tlsSrv.Close()

	c, err := New(Options{AllowLoopback: true})
	if err != nil {
		t.Fatalf("New client: %v", err)
	}

	// До добавления сертификата в RootCAs проверка должна вернуть Trusted=false и цепочку
	resUntrusted, err := c.VerifyHostTLS(context.Background(), tlsSrv.URL)
	if err != nil {
		t.Fatalf("VerifyHostTLS untrusted error: %v", err)
	}
	if resUntrusted.Trusted {
		t.Fatalf("expected Trusted=false before RootCAs update")
	}
	if len(resUntrusted.Certificates) == 0 {
		t.Fatalf("expected peer certificates on untrusted handshake")
	}

	// После добавления сертификата в RootCAs проверка должна пройти успешно
	pool := x509.NewCertPool()
	pool.AddCert(tlsSrv.Certificate())
	c.SetRootCAs(pool)

	resTrusted, err := c.VerifyHostTLS(context.Background(), tlsSrv.URL)
	if err != nil {
		t.Fatalf("VerifyHostTLS trusted error: %v", err)
	}
	if !resTrusted.Trusted {
		t.Fatalf("expected Trusted=true after SetRootCAs, got error: %s", resTrusted.VerifyError)
	}
}
