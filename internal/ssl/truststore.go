package ssl

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"

	"artifact-registry/internal/database"
	"artifact-registry/internal/httpclient"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
)

var (
	ErrCertNotFound = errors.New("сертификат не найден в TrustStore")
	ErrCertExists   = errors.New("сертификат с таким отпечатком уже существует")
	ErrInvalidPEM   = errors.New("некорректный PEM-сертификат X.509")
)

// Certificate — модель таблицы ssl_certificates.
type Certificate struct {
	ID                uuid.UUID  `json:"id"`
	FingerprintSHA256 string     `json:"fingerprint_sha256"`
	Subject           string     `json:"subject"`
	Issuer            string     `json:"issuer"`
	NotBefore         *time.Time `json:"not_before,omitempty"`
	NotAfter          *time.Time `json:"not_after,omitempty"`
	PEM               string     `json:"pem"`
	CreatedAt         time.Time  `json:"created_at"`
}

// Service управляет пользовательским SSL TrustStore и горячим обновлением RootCAs в httpclient.
type Service struct {
	db         *database.DB
	httpClient *httpclient.Client
}

func NewService(db *database.DB, hc *httpclient.Client) *Service {
	return &Service{db: db, httpClient: hc}
}

func (s *Service) List(ctx context.Context) ([]Certificate, error) {
	rows, err := s.db.Pool.Query(ctx, `
		SELECT id, fingerprint_sha256, subject, issuer, not_before, not_after, pem, created_at
		FROM ssl_certificates
		ORDER BY created_at DESC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Certificate
	for rows.Next() {
		var c Certificate
		if err := rows.Scan(&c.ID, &c.FingerprintSHA256, &c.Subject, &c.Issuer, &c.NotBefore, &c.NotAfter, &c.PEM, &c.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	if out == nil {
		out = []Certificate{}
	}
	return out, rows.Err()
}

func (s *Service) AddPEM(ctx context.Context, pemStr string) (*Certificate, error) {
	if err := s.db.Freeze.CheckWritable(); err != nil {
		return nil, err
	}
	pemStr = strings.TrimSpace(pemStr)
	block, _ := pem.Decode([]byte(pemStr))
	if block == nil || block.Type != "CERTIFICATE" {
		return nil, ErrInvalidPEM
	}
	parsed, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidPEM, err)
	}

	sum := sha256.Sum256(parsed.Raw)
	fp := strings.ToUpper(hex.EncodeToString(sum[:]))

	var c Certificate
	err = s.db.Pool.QueryRow(ctx, `
		INSERT INTO ssl_certificates (fingerprint_sha256, subject, issuer, not_before, not_after, pem, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, NOW())
		RETURNING id, fingerprint_sha256, subject, issuer, not_before, not_after, pem, created_at
	`, fp, parsed.Subject.String(), parsed.Issuer.String(), parsed.NotBefore.UTC(), parsed.NotAfter.UTC(), pemStr).Scan(
		&c.ID, &c.FingerprintSHA256, &c.Subject, &c.Issuer, &c.NotBefore, &c.NotAfter, &c.PEM, &c.CreatedAt,
	)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return nil, ErrCertExists
		}
		return nil, err
	}
	_ = s.ReloadTrustStore(ctx)
	return &c, nil
}

// ImportFromHost получает X.509 сертификат с удалённого host:port (TLS handshake) и сохраняет его в TrustStore.
func (s *Service) ImportFromHost(ctx context.Context, hostPort string) (*Certificate, error) {
	hostPort = strings.TrimSpace(hostPort)
	if !strings.Contains(hostPort, ":") {
		hostPort += ":443"
	}
	dialer := &net.Dialer{Timeout: 10 * time.Second}
	conn, err := tls.DialWithDialer(dialer, "tcp", hostPort, &tls.Config{InsecureSkipVerify: true})
	if err != nil {
		return nil, fmt.Errorf("TLS подключение к %s: %w", hostPort, err)
	}
	defer func() { _ = conn.Close() }()

	certs := conn.ConnectionState().PeerCertificates
	if len(certs) == 0 {
		return nil, fmt.Errorf("сервер %s не предоставил сертификаты", hostPort)
	}
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certs[0].Raw})
	return s.AddPEM(ctx, string(pemBytes))
}

func (s *Service) Delete(ctx context.Context, id uuid.UUID) error {
	if err := s.db.Freeze.CheckWritable(); err != nil {
		return err
	}
	tag, err := s.db.Pool.Exec(ctx, `DELETE FROM ssl_certificates WHERE id = $1`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrCertNotFound
	}
	_ = s.ReloadTrustStore(ctx)
	return nil
}

// BuildCertPool собирает системный CertPool + все пользовательские сертификаты из БД.
func (s *Service) BuildCertPool(ctx context.Context) (*x509.CertPool, error) {
	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}
	certs, err := s.List(ctx)
	if err != nil {
		return pool, err
	}
	for _, c := range certs {
		pool.AppendCertsFromPEM([]byte(c.PEM))
	}
	return pool, nil
}

// ReloadTrustStore обновляет пул доверенных сертификатов в централизованном httpclient.Client.
func (s *Service) ReloadTrustStore(ctx context.Context) error {
	if s.httpClient == nil {
		return nil
	}
	pool, err := s.BuildCertPool(ctx)
	if err != nil {
		return err
	}
	s.httpClient.SetRootCAs(pool)
	return nil
}
