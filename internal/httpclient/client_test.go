package httpclient

import (
	"errors"
	"net"
	"testing"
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
