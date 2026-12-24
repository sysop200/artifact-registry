package security

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/crypto/argon2"
)

const (
	argonTime    uint32 = 3
	argonMemory  uint32 = 32 * 1024 // 32 MiB (OWASP-safe; старые PHC-хэши m=64MiB,p=4 проверяются штатно)
	argonThreads uint8  = 1
	argonKeyLen  uint32 = 32
	saltLen             = 16
)

var (
	ErrInvalidHashFormat = errors.New("invalid password hash format")
	ErrDecryptionFailed  = errors.New("secret decryption failed")
)

// HashPassword вычисляет криптостойкий PHC-хэш Argon2id.
func HashPassword(password string) (string, error) {
	salt := make([]byte, saltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("generate salt: %w", err)
	}
	hash := argon2.IDKey([]byte(password), salt, argonTime, argonMemory, argonThreads, argonKeyLen)
	return fmt.Sprintf(
		"$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version,
		argonMemory,
		argonTime,
		argonThreads,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(hash),
	), nil
}

// VerifyPassword сравнивает пароль с PHC-хэшем Argon2id за константное время.
func VerifyPassword(password, encoded string) (bool, error) {
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[1] != "argon2id" {
		return false, ErrInvalidHashFormat
	}
	var mem, iters uint32
	var threads uint8
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &mem, &iters, &threads); err != nil {
		return false, fmt.Errorf("parse argon2 params: %w", err)
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil {
		return false, fmt.Errorf("decode salt: %w", err)
	}
	expected, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil {
		return false, fmt.Errorf("decode hash: %w", err)
	}
	actual := argon2.IDKey([]byte(password), salt, iters, mem, threads, uint32(len(expected)))
	return subtle.ConstantTimeCompare(expected, actual) == 1, nil
}

// GeneratePAT создаёт новый Personal Access Token (plain, prefix, sha256Hash).
func GeneratePAT() (plain, prefix, hash string, err error) {
	raw := make([]byte, 32)
	if _, err = rand.Read(raw); err != nil {
		return "", "", "", fmt.Errorf("generate pat bytes: %w", err)
	}
	plain = "ar_pat_" + base64.RawURLEncoding.EncodeToString(raw)
	prefix = plain[:15]
	hash = HashToken(plain)
	return plain, prefix, hash, nil
}

// GenerateRandomPassword генерирует случайный пароль заданной длины (для первичного admin.password).
func GenerateRandomPassword(byteLen int) (string, error) {
	buf := make([]byte, byteLen)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

// HashToken возвращает SHA-256 hex-хэш токена.
func HashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// SecretBox шифрует и расшифровывает секреты алгоритмом AES-256-GCM с поддержкой key_id.
type SecretBox struct {
	keyID string
	aead  cipher.AEAD
	raw   []byte
}

// NewSecretBox инициализирует AES-256-GCM из 32-байтного ключа.
func NewSecretBox(keyID string, key []byte) (*SecretBox, error) {
	if len(key) != 32 {
		return nil, fmt.Errorf("master key must be exactly 32 bytes, got %d", len(key))
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	cp := make([]byte, 32)
	copy(cp, key)
	return &SecretBox{keyID: keyID, aead: aead, raw: cp}, nil
}

// LoadOrCreateMasterKey загружает ключ из строки конфига (hex/base64) либо из файла <dataDir>/master.key (создавая его при отсутствии).
func LoadOrCreateMasterKey(configured, dataDir string) (*SecretBox, error) {
	var key []byte
	if strings.TrimSpace(configured) != "" {
		k, err := decodeKeyMaterial(configured)
		if err != nil {
			return nil, fmt.Errorf("decode configured master key: %w", err)
		}
		key = k
	} else {
		if err := os.MkdirAll(dataDir, 0o750); err != nil {
			return nil, fmt.Errorf("mkdir data dir: %w", err)
		}
		keyPath := filepath.Join(dataDir, "master.key")
		raw, err := os.ReadFile(keyPath)
		if err == nil {
			k, dErr := decodeKeyMaterial(strings.TrimSpace(string(raw)))
			if dErr != nil {
				return nil, fmt.Errorf("decode %s: %w", keyPath, dErr)
			}
			key = k
		} else if errors.Is(err, os.ErrNotExist) {
			key = make([]byte, 32)
			if _, rErr := rand.Read(key); rErr != nil {
				return nil, fmt.Errorf("generate master key: %w", rErr)
			}
			if wErr := os.WriteFile(keyPath, []byte(hex.EncodeToString(key)+"\n"), 0o600); wErr != nil {
				return nil, fmt.Errorf("write %s: %w", keyPath, wErr)
			}
		} else {
			return nil, err
		}
	}
	sum := sha256.Sum256(key)
	keyID := "k1-" + hex.EncodeToString(sum[:4])
	return NewSecretBox(keyID, key)
}

func decodeKeyMaterial(s string) ([]byte, error) {
	s = strings.TrimSpace(s)
	if len(s) == 64 {
		if b, err := hex.DecodeString(s); err == nil && len(b) == 32 {
			return b, nil
		}
	}
	if b, err := base64.StdEncoding.DecodeString(s); err == nil && len(b) == 32 {
		return b, nil
	}
	if b, err := base64.RawStdEncoding.DecodeString(s); err == nil && len(b) == 32 {
		return b, nil
	}
	return nil, fmt.Errorf("expected 32-byte key in hex (64 chars) or base64")
}

func (b *SecretBox) KeyID() string { return b.keyID }

// DeriveJWTSecret возвращает детерминированный ключ подписи JWT из мастер-ключа (если отдельный jwt_secret не задан).
func (b *SecretBox) DeriveJWTSecret(explicit string) []byte {
	if strings.TrimSpace(explicit) != "" {
		return []byte(explicit)
	}
	h := sha256.Sum256(append([]byte("artifact-registry-jwt-v1:"), b.raw...))
	return h[:]
}

func (b *SecretBox) Encrypt(plaintext []byte) (ciphertext, nonce []byte, err error) {
	nonce = make([]byte, b.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, nil, err
	}
	ciphertext = b.aead.Seal(nil, nonce, plaintext, []byte(b.keyID))
	return ciphertext, nonce, nil
}

func (b *SecretBox) Decrypt(ciphertext, nonce []byte, keyID string) ([]byte, error) {
	plain, err := b.aead.Open(nil, nonce, ciphertext, []byte(keyID))
	if err != nil {
		return nil, ErrDecryptionFailed
	}
	return plain, nil
}
