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
