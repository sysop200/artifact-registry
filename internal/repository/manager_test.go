package repository

import (
	"errors"
	"testing"
)

func TestNormalizeBaseConfigMirrorGPGFailClosed(t *testing.T) {
	cfg := RepositoryConfig{
		Mirroring: &MirroringConfig{
			RemoteURL:         "https://mirror.example.org/repo",
			SigningMode:       MirrorSignUpstreamVerbatim,
			VerifyUpstreamGPG: true,
			UpstreamGPGKey:    "   ",
		},
	}
	err := normalizeBaseConfig(TypeMirroring, &cfg)
	if !errors.Is(err, ErrInvalidConfiguration) {
		t.Fatalf("expected ErrInvalidConfiguration when verify_upstream_gpg=true and upstream_gpg_key is empty, got %v", err)
	}
}

func TestNormalizeBaseConfigRejectsRemoteURLUserinfo(t *testing.T) {
	proxyCfg := RepositoryConfig{
		Proxy: &ProxyConfig{
			RemoteURL: "https://user:secret@mirror.example.org/repo",
		},
	}
	if err := normalizeBaseConfig(TypeProxy, &proxyCfg); !errors.Is(err, ErrInvalidConfiguration) {
		t.Fatalf("expected proxy remote_url with userinfo to fail, got %v", err)
	}

	mirrorCfg := RepositoryConfig{
		Mirroring: &MirroringConfig{
			RemoteURL:   "https://user:secret@mirror.example.org/repo",
			SigningMode: MirrorSignReSign,
		},
	}
	if err := normalizeBaseConfig(TypeMirroring, &mirrorCfg); !errors.Is(err, ErrInvalidConfiguration) {
		t.Fatalf("expected mirroring remote_url with userinfo to fail, got %v", err)
	}
}
