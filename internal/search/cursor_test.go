package search

import (
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestKeysetCursorsAndLegacyOffsetFallback(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Nanosecond)
	id := uuid.New()

	ctok := encodeComponentCursor(now, "my-pkg", id)
	gotT, gotN, gotID, ok := decodeComponentCursor(ctok)
	if !ok {
		t.Fatalf("expected valid component cursor for %q", ctok)
	}
	if !gotT.Equal(now) || gotN != "my-pkg" || gotID != id {
		t.Fatalf("component cursor mismatch: got (%v, %q, %v), want (%v, %q, %v)", gotT, gotN, gotID, now, "my-pkg", id)
	}

	atok := encodeAssetCursor(now, "pool/main/p/pkg.deb", id)
	gotAT, gotP, gotAID, ok := decodeAssetCursor(atok)
	if !ok {
		t.Fatalf("expected valid asset cursor for %q", atok)
	}
	if !gotAT.Equal(now) || gotP != "pool/main/p/pkg.deb" || gotAID != id {
		t.Fatalf("asset cursor mismatch: got (%v, %q, %v), want (%v, %q, %v)", gotAT, gotP, gotAID, now, "pool/main/p/pkg.deb", id)
	}

	// Старый offset-токен не должен ошибочно распознаваться как keyset-курсор.
	legacy := encodeOffsetToken(60)
	if _, _, _, ok := decodeComponentCursor(legacy); ok {
		t.Fatalf("legacy offset token must not decode as component keyset cursor")
	}
	if _, _, _, ok := decodeAssetCursor(legacy); ok {
		t.Fatalf("legacy offset token must not decode as asset keyset cursor")
	}
	if off := decodeOffsetToken(legacy); off != 60 {
		t.Fatalf("legacy offset decode mismatch: got %d, want 60", off)
	}

	// Повреждённый keyset-токен безопасно отвергается.
	if _, _, _, ok := decodeComponentCursor("k:not-valid-base64!!!"); ok {
		t.Fatalf("corrupted cursor must fail decode")
	}
}
