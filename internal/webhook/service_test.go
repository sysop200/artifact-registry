package webhook

import "testing"

func TestComputeSignatureAndMatchesEvent(t *testing.T) {
	sig := ComputeSignature([]byte("super-secret"), []byte(`{"type":"asset.stored"}`))
	if len(sig) != len("sha256=")+64 {
		t.Fatalf("unexpected signature length: %q", sig)
	}
	if sig != ComputeSignature([]byte("super-secret"), []byte(`{"type":"asset.stored"}`)) {
		t.Fatal("signature must be deterministic")
	}
	if !matchesEvent([]string{"repository.*"}, "repository.created") {
		t.Fatal("wildcard prefix match failed")
	}
	if matchesEvent([]string{"repository.*"}, "asset.stored") {
		t.Fatal("unexpected match for unrelated event")
	}
	if !matchesEvent([]string{"*"}, "anything") {
		t.Fatal("star match failed")
	}
}
