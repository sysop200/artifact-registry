package httpclient

import (
	"context"
	"errors"
	"net"
	"strconv"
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
