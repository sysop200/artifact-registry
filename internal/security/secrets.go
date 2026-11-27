package security

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

var ErrSecretNotFound = errors.New("секрет не найден")

// StoreSecret шифрует plaintext с помощью AES-256-GCM и сохраняет его в таблице secrets.
func (s *Service) StoreSecret(ctx context.Context, purpose string, plaintext []byte) (uuid.UUID, error) {
	if err := s.db.Freeze.CheckWritable(); err != nil {
		return uuid.Nil, err
	}
	if purpose == "" {
		purpose = "generic"
	}
	ct, nonce, err := s.secretBox.Encrypt(plaintext)
	if err != nil {
		return uuid.Nil, fmt.Errorf("encrypt secret: %w", err)
	}
	var id uuid.UUID
	err = s.db.Pool.QueryRow(ctx, `
		INSERT INTO secrets (purpose, key_id, ciphertext, nonce, created_at, updated_at)
		VALUES ($1, $2, $3, $4, NOW(), NOW())
		RETURNING id
	`, purpose, s.secretBox.KeyID(), ct, nonce).Scan(&id)
	if err != nil {
		return uuid.Nil, fmt.Errorf("insert secret: %w", err)
	}
	return id, nil
}

// UpdateSecret обновляет зашифрованное значение существующего секрета.
func (s *Service) UpdateSecret(ctx context.Context, id uuid.UUID, plaintext []byte) error {
	if err := s.db.Freeze.CheckWritable(); err != nil {
		return err
	}
	ct, nonce, err := s.secretBox.Encrypt(plaintext)
	if err != nil {
		return fmt.Errorf("encrypt secret: %w", err)
	}
	tag, err := s.db.Pool.Exec(ctx, `
		UPDATE secrets
		SET key_id = $2, ciphertext = $3, nonce = $4, updated_at = NOW()
		WHERE id = $1
	`, id, s.secretBox.KeyID(), ct, nonce)
	if err != nil {
		return fmt.Errorf("update secret: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrSecretNotFound
	}
	return nil
}

// GetSecret извлекает и расшифровывает секрет по его UUID.
func (s *Service) GetSecret(ctx context.Context, id uuid.UUID) ([]byte, error) {
	var (
		keyID string
		ct    []byte
		nonce []byte
	)
	err := s.db.Pool.QueryRow(ctx, `
		SELECT key_id, ciphertext, nonce FROM secrets WHERE id = $1
	`, id).Scan(&keyID, &ct, &nonce)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrSecretNotFound
		}
		return nil, fmt.Errorf("select secret: %w", err)
	}
	plain, err := s.secretBox.Decrypt(ct, nonce, keyID)
	if err != nil {
		return nil, err
	}
	return plain, nil
}

// DeleteSecret удаляет зашифрованный секрет.
func (s *Service) DeleteSecret(ctx context.Context, id uuid.UUID) error {
	if err := s.db.Freeze.CheckWritable(); err != nil {
		return err
	}
	_, err := s.db.Pool.Exec(ctx, `DELETE FROM secrets WHERE id = $1`, id)
	return err
}
