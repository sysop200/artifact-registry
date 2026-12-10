package gpg

import (
	"bytes"
	"strings"
	"testing"

	"github.com/ProtonMail/gopenpgp/v3/crypto"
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

func TestGPGPassphrasePreservedAndSignWithPassphrase(t *testing.T) {
	pass := "gpg-passphrase-2026"
	pgp := pgpHandle()
	rawKey, err := pgp.KeyGeneration().AddUserId("Enc Key", "enc@localhost").New().GenerateKey()
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	lockedKey, err := pgp.LockKey(rawKey, []byte(pass))
	if err != nil {
		t.Fatalf("lock key: %v", err)
	}
	encArmored, err := lockedKey.Armor()
	if err != nil {
		t.Fatalf("armor locked key: %v", err)
	}
	lockedKey.ClearPrivateParams()
	rawKey.ClearPrivateParams()

	// Без passphrase зашифрованный ключ не принимается
	if _, err := ParsePrivateKey(encArmored, ""); err == nil {
		t.Fatal("expected ParsePrivateKey to fail on encrypted key without passphrase")
	}

	// С правильной passphrase ключ принимается и остаётся зашифрованным
	kp, err := ParsePrivateKey(encArmored, pass)
	if err != nil {
		t.Fatalf("ParsePrivateKey with passphrase: %v", err)
	}
	parsedStored, err := crypto.NewKeyFromArmored(kp.PrivateArmored)
	if err != nil {
		t.Fatalf("NewKeyFromArmored: %v", err)
	}
	if isLocked, _ := parsedStored.IsLocked(); !isLocked {
		t.Fatal("expected ParsePrivateKey to keep private key encrypted rather than stripping passphrase")
	}

	payload := []byte("Origin: Test\nCodename: test\n")
	sig, err := SignDetachedArmoredWithPassphrase(kp.PrivateArmored, pass, payload)
	if err != nil {
		t.Fatalf("SignDetachedArmoredWithPassphrase: %v", err)
	}
	if err := VerifyDetachedArmored(kp.PublicArmored, payload, sig); err != nil {
		t.Fatalf("VerifyDetachedArmored: %v", err)
	}
}
