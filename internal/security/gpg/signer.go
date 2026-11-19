package gpg

import (
	"bytes"
	"crypto"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/ProtonMail/go-crypto/openpgp"
	"github.com/ProtonMail/go-crypto/openpgp/armor"
	"github.com/ProtonMail/go-crypto/openpgp/clearsign"
	"github.com/ProtonMail/go-crypto/openpgp/packet"
)

// Signer управляет OpenPGP-ключом реестра и криптографическим подписанием метаданных APT и RPM.
type Signer struct {
	mu        sync.RWMutex
	entity    *openpgp.Entity
	publicARM string
}

// NewOrLoadSigner загружает приватный PGP-ключ из файла или генерирует новый ключ Ed25519, сохраняя его с правами 0600.
func NewOrLoadSigner(keyPath, name, comment, email string) (*Signer, error) {
	if err := os.MkdirAll(filepath.Dir(keyPath), 0750); err != nil {
		return nil, fmt.Errorf("create gpg key directory: %w", err)
	}

	var entity *openpgp.Entity

	if data, err := os.ReadFile(keyPath); err == nil && len(data) > 0 { // #nosec G304 -- Путь задается администратором в конфигурации сервера
		el, readErr := openpgp.ReadArmoredKeyRing(bytes.NewReader(data))
		if readErr != nil {
			return nil, fmt.Errorf("parse armored private pgp key: %w", readErr)
		}
		if len(el) == 0 {
			return nil, fmt.Errorf("no pgp entities found in %s", keyPath)
		}
		entity = el[0]
	} else {
		cfg := &packet.Config{
			Algorithm:   packet.PubKeyAlgoEdDSA,
			DefaultHash: crypto.SHA256,
		}
		genEntity, genErr := openpgp.NewEntity(name, comment, email, cfg)
		if genErr != nil {
			return nil, fmt.Errorf("generate ed25519 pgp entity: %w", genErr)
		}
		entity = genEntity

		var privBuf bytes.Buffer
		w, armErr := armor.Encode(&privBuf, openpgp.PrivateKeyType, nil)
		if armErr != nil {
			return nil, fmt.Errorf("armor encode private key: %w", armErr)
		}
		if serErr := entity.SerializePrivate(w, nil); serErr != nil {
			_ = w.Close()
			return nil, fmt.Errorf("serialize private pgp key: %w", serErr)
		}
		if closeErr := w.Close(); closeErr != nil {
			return nil, fmt.Errorf("close private key armor writer: %w", closeErr)
		}

		if writeErr := os.WriteFile(keyPath, privBuf.Bytes(), 0600); writeErr != nil {
			return nil, fmt.Errorf("write private pgp key to %s: %w", keyPath, writeErr)
		}
	}

	var pubBuf bytes.Buffer
	pubWriter, err := armor.Encode(&pubBuf, openpgp.PublicKeyType, nil)
	if err != nil {
		return nil, fmt.Errorf("armor encode public key: %w", err)
	}
	if err := entity.Serialize(pubWriter); err != nil {
		_ = pubWriter.Close()
		return nil, fmt.Errorf("serialize public pgp key: %w", err)
	}
	if err := pubWriter.Close(); err != nil {
		return nil, fmt.Errorf("close public key armor writer: %w", err)
	}

	return &Signer{
		entity:    entity,
		publicARM: pubBuf.String(),
	}, nil
}

// PublicKeyArmored возвращает ASCII-armored публичный ключ для клиентов (`apt` / `rpm --import`).
func (s *Signer) PublicKeyArmored() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.publicARM
}

// DetachSignArmored формирует ASCII-armored отсоединенную подпись (для `Release.gpg` и `repomd.xml.asc`).
func (s *Signer) DetachSignArmored(data []byte) ([]byte, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var sigBuf bytes.Buffer
	cfg := &packet.Config{
		DefaultHash: crypto.SHA256,
	}
	if err := openpgp.ArmoredDetachSign(&sigBuf, s.entity, bytes.NewReader(data), cfg); err != nil {
		return nil, fmt.Errorf("armored detach sign: %w", err)
	}
	return sigBuf.Bytes(), nil
}

// ClearSign формирует текстовый документ с встроенной подписью OpenPGP (для APT `InRelease`).
func (s *Signer) ClearSign(data []byte) ([]byte, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var out bytes.Buffer
	cfg := &packet.Config{
		DefaultHash: crypto.SHA256,
	}
	plainWriter, err := clearsign.Encode(&out, s.entity.PrivateKey, cfg)
	if err != nil {
		return nil, fmt.Errorf("clearsign encode header: %w", err)
	}
	if _, err := plainWriter.Write(data); err != nil {
		_ = plainWriter.Close()
		return nil, fmt.Errorf("clearsign write payload: %w", err)
	}
	if err := plainWriter.Close(); err != nil {
		return nil, fmt.Errorf("clearsign close signature: %w", err)
	}

	// Гарантируем завершающий перевод строки по стандарту APT
	res := out.Bytes()
	if !strings.HasSuffix(string(res), "\n") {
		res = append(res, '\n')
	}
	return res, nil
}
