package gpg

import (
	"fmt"
	"strings"

	"github.com/ProtonMail/gopenpgp/v3/crypto"
	"github.com/ProtonMail/gopenpgp/v3/profile"
)

// KeyPair содержит сгенерированный или загруженный ключ OpenPGP (v4 / RFC 4880 для совместимости с APT/RPM/GPG).
type KeyPair struct {
	PrivateArmored string
	PublicArmored  string
	Fingerprint    string
}

func pgpHandle() *crypto.PGPHandle {
	return crypto.PGPWithProfile(profile.RFC4880())
}

// GenerateKey генерирует OpenPGP v4 ключ (RFC 4880) без парольной фразы для автоматической подписи APT/RPM.
func GenerateKey(name, email string) (*KeyPair, error) {
	// OpenPGP RFC 4880 запрещает символы '(', ')', '<', '>' в поле имени UserID
	replacer := strings.NewReplacer("(", "", ")", "", "<", "", ">", "", "\x00", "")
	name = strings.TrimSpace(replacer.Replace(name))
	if name == "" {
		name = "Artifact Registry Signing Key"
	}
	email = strings.TrimSpace(replacer.Replace(email))
	if email == "" {
		email = "registry@localhost"
	}

	pgp := pgpHandle()
	key, err := pgp.KeyGeneration().
		AddUserId(name, email).
		New().
		GenerateKey()
	if err != nil {
		return nil, fmt.Errorf("generate pgp key: %w", err)
	}
	defer key.ClearPrivateParams()

	privArmored, err := key.Armor()
	if err != nil {
		return nil, fmt.Errorf("armor private key: %w", err)
	}
	pubArmored, err := key.GetArmoredPublicKey()
	if err != nil {
		return nil, fmt.Errorf("armor public key: %w", err)
	}
	return &KeyPair{
		PrivateArmored: privArmored,
		PublicArmored:  pubArmored,
		Fingerprint:    strings.ToUpper(key.GetFingerprint()),
	}, nil
}

// ParsePrivateKey проверяет загруженный пользователем ASCII-armored приватный ключ OpenPGP (опционально с passphrase)
// и возвращает исходный приватный ключ (сохраняя защиту passphrase), публичный ключ и отпечаток.
func ParsePrivateKey(armoredPrivate, passphrase string) (*KeyPair, error) {
	armoredPrivate = strings.TrimSpace(armoredPrivate)
	if armoredPrivate == "" {
		return nil, fmt.Errorf("empty PGP private key")
	}

	key, err := loadPrivateSigningKey(armoredPrivate, passphrase)
	if err != nil {
		return nil, fmt.Errorf("parse private PGP key: %w", err)
	}
	defer key.ClearPrivateParams()

	pubArmored, err := key.GetArmoredPublicKey()
	if err != nil {
		return nil, fmt.Errorf("extract public key: %w", err)
	}
	return &KeyPair{
		PrivateArmored: armoredPrivate,
		PublicArmored:  pubArmored,
		Fingerprint:    strings.ToUpper(key.GetFingerprint()),
	}, nil
}

func loadPrivateSigningKey(armoredPrivate, passphrase string) (*crypto.Key, error) {
	var (
		key *crypto.Key
		err error
	)
	if passphrase != "" {
		key, err = crypto.NewPrivateKeyFromArmored(armoredPrivate, []byte(passphrase))
	} else {
		key, err = crypto.NewKeyFromArmored(armoredPrivate)
	}
	if err != nil {
		return nil, err
	}
	if !key.IsPrivate() {
		key.ClearPrivateParams()
		return nil, fmt.Errorf("provided PGP key is not a private key")
	}
	if locked, _ := key.IsLocked(); locked {
		key.ClearPrivateParams()
		return nil, fmt.Errorf("provided PGP private key is encrypted; passphrase required")
	}
	return key, nil
}

// SignDetachedArmored создаёт ASCII-armored отсоединённую подпись (Release.gpg, repomd.xml.asc).
func SignDetachedArmored(armoredPrivate string, data []byte) ([]byte, error) {
	return SignDetachedArmoredWithPassphrase(armoredPrivate, "", data)
}

// SignDetachedArmoredWithPassphrase создаёт отсоединённую подпись, разблокируя приватный ключ переданной парольной фразой на лету.
func SignDetachedArmoredWithPassphrase(armoredPrivate, passphrase string, data []byte) ([]byte, error) {
	key, err := loadPrivateSigningKey(armoredPrivate, passphrase)
	if err != nil {
		return nil, fmt.Errorf("load signing key: %w", err)
	}
	defer key.ClearPrivateParams()

	pgp := pgpHandle()
	signer, err := pgp.Sign().
		SigningKey(key).
		Detached().
		New()
	if err != nil {
		return nil, fmt.Errorf("init detached signer: %w", err)
	}
	defer signer.ClearPrivateParams()

	sig, err := signer.Sign(data, crypto.Armor)
	if err != nil {
		return nil, fmt.Errorf("sign detached: %w", err)
	}
	return sig, nil
}

// SignCleartext создаёт cleartext-подписанное сообщение (APT InRelease).
func SignCleartext(armoredPrivate string, data []byte) ([]byte, error) {
	return SignCleartextWithPassphrase(armoredPrivate, "", data)
}

// SignCleartextWithPassphrase создаёт cleartext-подпись (InRelease), разблокируя ключ переданной парольной фразой на лету.
func SignCleartextWithPassphrase(armoredPrivate, passphrase string, data []byte) ([]byte, error) {
	key, err := loadPrivateSigningKey(armoredPrivate, passphrase)
	if err != nil {
		return nil, fmt.Errorf("load signing key: %w", err)
	}
	defer key.ClearPrivateParams()

	pgp := pgpHandle()
	signer, err := pgp.Sign().
		SigningKey(key).
		Utf8().
		New()
	if err != nil {
		return nil, fmt.Errorf("init cleartext signer: %w", err)
	}
	defer signer.ClearPrivateParams()

	signed, err := signer.SignCleartext(data)
	if err != nil {
		return nil, fmt.Errorf("cleartext sign: %w", err)
	}
	return signed, nil
}

// VerifyDetachedArmored проверяет отсоединённую ASCII-armored подпись.
func VerifyDetachedArmored(armoredPublic string, data, sig []byte) error {
	pubKey, err := crypto.NewKeyFromArmored(armoredPublic)
	if err != nil {
		return fmt.Errorf("load public key: %w", err)
	}
	pgp := pgpHandle()
	verifier, err := pgp.Verify().VerificationKey(pubKey).New()
	if err != nil {
		return fmt.Errorf("init verifier: %w", err)
	}
	res, err := verifier.VerifyDetached(data, sig, crypto.Armor)
	if err != nil {
		return fmt.Errorf("verify detached: %w", err)
	}
	return res.SignatureError()
}

// VerifyCleartext проверяет cleartext-подписанное сообщение (InRelease).
func VerifyCleartext(armoredPublic string, signed []byte) ([]byte, error) {
	pubKey, err := crypto.NewKeyFromArmored(armoredPublic)
	if err != nil {
		return nil, fmt.Errorf("load public key: %w", err)
	}
	pgp := pgpHandle()
	verifier, err := pgp.Verify().VerificationKey(pubKey).New()
	if err != nil {
		return nil, fmt.Errorf("init verifier: %w", err)
	}
	res, err := verifier.VerifyCleartext(signed)
	if err != nil {
		return nil, fmt.Errorf("verify cleartext: %w", err)
	}
	if err := res.SignatureError(); err != nil {
		return nil, err
	}
	return res.Cleartext(), nil
}
