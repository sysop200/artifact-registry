package gpg

import (
	"bytes"
	"strings"
	"testing"
)

func TestGPGKeygenAndSignVerify(t *testing.T) {
	kp, err := GenerateKey("Test Repo", "test@localhost")
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	if !strings.Contains(kp.PublicArmored, "BEGIN PGP PUBLIC KEY BLOCK") {
		t.Fatalf("unexpected public key armor")
	}
	if len(kp.Fingerprint) != 40 {
		t.Fatalf("expected 40-hex v4 fingerprint, got %q", kp.Fingerprint)
	}

	// Повторный парсинг приватного ключа
	parsed, err := ParsePrivateKey(kp.PrivateArmored, "")
	if err != nil {
		t.Fatalf("ParsePrivateKey: %v", err)
	}
	if parsed.Fingerprint != kp.Fingerprint {
		t.Fatalf("fingerprint mismatch: %s != %s", parsed.Fingerprint, kp.Fingerprint)
	}

	// Detached signature (Release.gpg / repomd.xml.asc)
	payload := []byte("Origin: Artifact Registry\nSuite: stable\n")
	sig, err := SignDetachedArmored(kp.PrivateArmored, payload)
	if err != nil {
		t.Fatalf("SignDetachedArmored: %v", err)
	}
	if err := VerifyDetachedArmored(kp.PublicArmored, payload, sig); err != nil {
		t.Fatalf("VerifyDetachedArmored failed: %v", err)
	}
	if err := VerifyDetachedArmored(kp.PublicArmored, []byte("tampered"), sig); err == nil {
		t.Fatalf("expected verification error on tampered data")
	}

	// Cleartext signature (InRelease)
	clearSigned, err := SignCleartext(kp.PrivateArmored, payload)
	if err != nil {
		t.Fatalf("SignCleartext: %v", err)
	}
	if !bytes.Contains(clearSigned, []byte("BEGIN PGP SIGNED MESSAGE")) {
		t.Fatalf("expected PGP SIGNED MESSAGE header")
	}
	verified, err := VerifyCleartext(kp.PublicArmored, clearSigned)
	if err != nil {
		t.Fatalf("VerifyCleartext failed: %v", err)
	}
	if !strings.Contains(string(verified), "Suite: stable") {
		t.Fatalf("unexpected cleartext body: %q", string(verified))
	}
}
