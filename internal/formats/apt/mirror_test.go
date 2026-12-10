package apt

import (
	"context"
	"errors"
	"testing"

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
