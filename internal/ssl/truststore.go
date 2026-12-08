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
	"net/url"
	"strings"
	"time"

	"artifact-registry/internal/database"
	"artifact-registry/internal/httpclient"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

var (
	ErrCertNotFound = errors.New("сертификат не найден в TrustStore")
	ErrCertExists   = errors.New("сертификат с таким отпечатком уже существует")
	ErrInvalidPEM   = errors.New("некорректный PEM-сертификат X.509")
)

const (
	SourceManualPEM       = "manual_pem"
	SourceNetworkImport   = "network_import"
	SourceRepositoryCheck = "repository_check"
)

// ImportMeta хранит происхождение и примечание для добавляемого сертификата.
type ImportMeta struct {
	SourceType   string
	SourceTarget string
	Note         string
	CreatedBy    string
}

// Certificate — модель таблицы ssl_certificates с вычисляемыми X.509-атрибутами.
type Certificate struct {
	ID                uuid.UUID  `json:"id"`
	FingerprintSHA256 string     `json:"fingerprint_sha256"`
	Subject           string     `json:"subject"`
	Issuer            string     `json:"issuer"`
	NotBefore         *time.Time `json:"not_before,omitempty"`
	NotAfter          *time.Time `json:"not_after,omitempty"`
	PEM               string     `json:"pem"`
	SourceType        string     `json:"source_type"`
	SourceTarget      string     `json:"source_target,omitempty"`
	Note              string     `json:"note,omitempty"`
	CreatedBy         string     `json:"created_by,omitempty"`
	IsCA              bool       `json:"is_ca"`
	Role              string     `json:"role"`
	DNSNames          []string   `json:"dns_names,omitempty"`
	CreatedAt         time.Time  `json:"created_at"`
}

// TLSCheckChainCert описывает один сертификат в проверенной цепочке upstream.
type TLSCheckChainCert struct {
	FingerprintSHA256 string     `json:"fingerprint_sha256"`
	Subject           string     `json:"subject"`
	Issuer            string     `json:"issuer"`
	NotBefore         *time.Time `json:"not_before,omitempty"`
	NotAfter          *time.Time `json:"not_after,omitempty"`
	IsCA              bool       `json:"is_ca"`
	Role              string     `json:"role"`
	DNSNames          []string   `json:"dns_names,omitempty"`
	InTrustStore      bool       `json:"in_truststore"`
	PEM               string     `json:"pem"`
}

// TLSCheckResult — результат проверки доверия TLS при создании/редактировании репозитория или в TrustStore.
type TLSCheckResult struct {
	URL      string              `json:"url"`
	HostPort string              `json:"host_port"`
	Scheme   string              `json:"scheme"`
	Trusted  bool                `json:"trusted"`
	ViaProxy string              `json:"via_proxy,omitempty"`
	Error    string              `json:"error,omitempty"`
	Chain    []TLSCheckChainCert `json:"chain"`
}

// Service управляет пользовательским SSL TrustStore и горячим обновлением RootCAs в httpclient.
type Service struct {
	db         *database.DB
	httpClient *httpclient.Client
}

func NewService(db *database.DB, hc *httpclient.Client) *Service {
	return &Service{db: db, httpClient: hc}
}

func classifyX509(cert *x509.Certificate) (isCA bool, role string, sans []string) {
	isCA = cert.IsCA
	switch {
	case cert.IsCA && cert.Subject.String() == cert.Issuer.String():
		role = "Root CA"
	case cert.IsCA:
		role = "Intermediate CA"
	default:
		role = "Leaf"
	}
	seen := make(map[string]struct{})
	for _, d := range cert.DNSNames {
		if _, ok := seen[d]; !ok {
			seen[d] = struct{}{}
			sans = append(sans, d)
		}
	}
	for _, ip := range cert.IPAddresses {
		s := ip.String()
		if _, ok := seen[s]; !ok {
			seen[s] = struct{}{}
			sans = append(sans, s)
		}
	}
	return isCA, role, sans
}

func enrichCertFromPEM(c *Certificate) {
	block, _ := pem.Decode([]byte(c.PEM))
	if block == nil {
		if c.Role == "" {
			c.Role = "Leaf"
		}
		return
	}
	parsed, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		if c.Role == "" {
			c.Role = "Leaf"
		}
		return
	}
	c.IsCA, c.Role, c.DNSNames = classifyX509(parsed)
}

func normalizeMeta(defaultType string, metas []ImportMeta) ImportMeta {
	var m ImportMeta
	if len(metas) > 0 {
		m = metas[0]
	}
	m.SourceType = strings.TrimSpace(m.SourceType)
	if m.SourceType == "" {
		m.SourceType = defaultType
	}
	m.SourceTarget = strings.TrimSpace(m.SourceTarget)
	m.Note = strings.TrimSpace(m.Note)
	m.CreatedBy = strings.TrimSpace(m.CreatedBy)
	return m
}

func (s *Service) List(ctx context.Context) ([]Certificate, error) {
	rows, err := s.db.Pool.Query(ctx, `
		SELECT id, fingerprint_sha256, subject, issuer, not_before, not_after, pem,
		       source_type, source_target, note, created_by, created_at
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
		if err := rows.Scan(
			&c.ID, &c.FingerprintSHA256, &c.Subject, &c.Issuer,
			&c.NotBefore, &c.NotAfter, &c.PEM,
			&c.SourceType, &c.SourceTarget, &c.Note, &c.CreatedBy, &c.CreatedAt,
		); err != nil {
			return nil, err
		}
		enrichCertFromPEM(&c)
		out = append(out, c)
	}
	if out == nil {
		out = []Certificate{}
	}
	return out, rows.Err()
}

func (s *Service) AddPEM(ctx context.Context, pemStr string, metas ...ImportMeta) (*Certificate, error) {
	if err := s.db.Freeze.CheckWritable(); err != nil {
		return nil, err
	}
	rest := []byte(strings.TrimSpace(pemStr))
	var parsedCerts []*x509.Certificate
	for len(rest) > 0 {
		var block *pem.Block
		block, rest = pem.Decode(rest)
		if block == nil {
			break
		}
		if block.Type != "CERTIFICATE" {
			continue
		}
		parsed, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidPEM, err)
		}
		parsedCerts = append(parsedCerts, parsed)
	}
	if len(parsedCerts) == 0 {
		return nil, ErrInvalidPEM
	}
	meta := normalizeMeta(SourceManualPEM, metas)
	return s.insertCertificates(ctx, parsedCerts, meta)
}

// ImportFromHost получает X.509 сертификат(ы) с удалённого host:port или URL (через httpclient и прокси при наличии)
// и сохраняет их в TrustStore.
func (s *Service) ImportFromHost(ctx context.Context, hostPort string, metas ...ImportMeta) (*Certificate, error) {
	if err := s.db.Freeze.CheckWritable(); err != nil {
		return nil, err
	}

	var (
		certs      []*x509.Certificate
		normalized string
		err        error
	)
	if s.httpClient != nil {
		certs, normalized, err = s.httpClient.FetchPeerCertificates(ctx, hostPort)
		if err != nil {
			target := normalized
			if target == "" {
				target = strings.TrimSpace(hostPort)
			}
			return nil, fmt.Errorf("TLS подключение к %s: %w", target, err)
		}
	} else {
		host, hp, normErr := httpclient.NormalizeHostPort(hostPort, "443")
		if normErr != nil {
			return nil, fmt.Errorf("TLS подключение к %s: %w", strings.TrimSpace(hostPort), normErr)
		}
		normalized = hp
		dialer := &net.Dialer{Timeout: 10 * time.Second}
		conn, dialErr := tls.DialWithDialer(dialer, "tcp", normalized, &tls.Config{
			ServerName:         host,
			InsecureSkipVerify: true,
		})
		if dialErr != nil {
			return nil, fmt.Errorf("TLS подключение к %s: %w", normalized, dialErr)
		}
		certs = conn.ConnectionState().PeerCertificates
		_ = conn.Close()
		if len(certs) == 0 {
			return nil, fmt.Errorf("сервер %s не предоставил сертификаты", normalized)
		}
	}

	meta := normalizeMeta(SourceNetworkImport, metas)
	if meta.SourceTarget == "" {
		meta.SourceTarget = normalized
	}

	// Предпочитаем CA-сертификаты из цепочки (например, корпоративный Sub-CA при SSL-инспекции прокси),
	// чтобы доверие работало для всех доменов; если CA нет (обычный самоподписной leaf) — берём certs[0].
	var selected []*x509.Certificate
	for _, cert := range certs {
		if cert.IsCA {
			selected = append(selected, cert)
		}
	}
	if len(selected) == 0 {
		selected = []*x509.Certificate{certs[0]}
	}
	return s.insertCertificates(ctx, selected, meta)
}

func (s *Service) insertCertificates(ctx context.Context, certs []*x509.Certificate, meta ImportMeta) (*Certificate, error) {
	var (
		firstAdded *Certificate
		allExist   = true
	)
	for _, parsed := range certs {
		pemBlock := strings.TrimSpace(string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: parsed.Raw})))
		sum := sha256.Sum256(parsed.Raw)
		fp := strings.ToUpper(hex.EncodeToString(sum[:]))

		var c Certificate
		err := s.db.Pool.QueryRow(ctx, `
			INSERT INTO ssl_certificates (fingerprint_sha256, subject, issuer, not_before, not_after, pem, source_type, source_target, note, created_by, created_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, NOW())
			RETURNING id, fingerprint_sha256, subject, issuer, not_before, not_after, pem, source_type, source_target, note, created_by, created_at
		`, fp, parsed.Subject.String(), parsed.Issuer.String(), parsed.NotBefore.UTC(), parsed.NotAfter.UTC(), pemBlock,
			meta.SourceType, meta.SourceTarget, meta.Note, meta.CreatedBy).Scan(
			&c.ID, &c.FingerprintSHA256, &c.Subject, &c.Issuer, &c.NotBefore, &c.NotAfter, &c.PEM,
			&c.SourceType, &c.SourceTarget, &c.Note, &c.CreatedBy, &c.CreatedAt,
		)
		if err != nil {
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && pgErr.Code == "23505" {
				continue
			}
			return nil, err
		}
		allExist = false
		enrichCertFromPEM(&c)
		if firstAdded == nil {
			added := c
			firstAdded = &added
		}
	}
	if allExist {
		return nil, ErrCertExists
	}
	_ = s.ReloadTrustStore(ctx)
	return firstAdded, nil
}

// UpdateNote обновляет примечание (назначение) у сертификата в TrustStore.
func (s *Service) UpdateNote(ctx context.Context, id uuid.UUID, note string) (*Certificate, error) {
	if err := s.db.Freeze.CheckWritable(); err != nil {
		return nil, err
	}
	var c Certificate
	err := s.db.Pool.QueryRow(ctx, `
		UPDATE ssl_certificates
		SET note = $2
		WHERE id = $1
		RETURNING id, fingerprint_sha256, subject, issuer, not_before, not_after, pem,
		          source_type, source_target, note, created_by, created_at
	`, id, strings.TrimSpace(note)).Scan(
		&c.ID, &c.FingerprintSHA256, &c.Subject, &c.Issuer,
		&c.NotBefore, &c.NotAfter, &c.PEM,
		&c.SourceType, &c.SourceTarget, &c.Note, &c.CreatedBy, &c.CreatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrCertNotFound
		}
		return nil, err
	}
	enrichCertFromPEM(&c)
	return &c, nil
}

// CheckURL проверяет доверие к TLS-цепочке указанного URL/хоста и сопоставляет сертификаты цепочки с TrustStore.
func (s *Service) CheckURL(ctx context.Context, rawURL string) (*TLSCheckResult, error) {
	raw := strings.TrimSpace(rawURL)
	if raw == "" {
		return nil, errors.New("не указан URL или host:port")
	}

	scheme := "https"
	if strings.Contains(raw, "://") {
		if u, err := url.Parse(raw); err == nil && u.Scheme != "" {
			scheme = strings.ToLower(u.Scheme)
		}
	}
	if scheme == "http" {
		_, hp, err := httpclient.NormalizeHostPort(raw, "80")
		if err != nil {
			return nil, err
		}
		return &TLSCheckResult{
			URL:      raw,
			HostPort: hp,
			Scheme:   "http",
			Trusted:  true,
			Chain:    []TLSCheckChainCert{},
		}, nil
	}
	if scheme != "https" {
		return nil, fmt.Errorf("неподдерживаемая схема %q (ожидается https:// или host:port)", scheme)
	}

	if s.httpClient == nil {
		return nil, errors.New("httpClient не инициализирован")
	}

	// Гарантируем актуальный RootCAs перед проверкой
	_ = s.ReloadTrustStore(ctx)

	res, err := s.httpClient.VerifyHostTLS(ctx, raw)
	if err != nil {
		return nil, err
	}

	known := make(map[string]struct{})
	if existing, err := s.List(ctx); err == nil {
		for _, c := range existing {
			known[strings.ToUpper(c.FingerprintSHA256)] = struct{}{}
		}
	}

	chain := make([]TLSCheckChainCert, 0, len(res.Certificates))
	for _, cert := range res.Certificates {
		sum := sha256.Sum256(cert.Raw)
		fp := strings.ToUpper(hex.EncodeToString(sum[:]))
		_, inStore := known[fp]
		isCA, role, sans := classifyX509(cert)
		nb := cert.NotBefore.UTC()
		na := cert.NotAfter.UTC()
		pemText := strings.TrimSpace(string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw})))
		chain = append(chain, TLSCheckChainCert{
			FingerprintSHA256: fp,
			Subject:           cert.Subject.String(),
			Issuer:            cert.Issuer.String(),
			NotBefore:         &nb,
			NotAfter:          &na,
			IsCA:              isCA,
			Role:              role,
			DNSNames:          sans,
			InTrustStore:      inStore,
			PEM:               pemText,
		})
	}

	return &TLSCheckResult{
		URL:      raw,
		HostPort: res.HostPort,
		Scheme:   "https",
		Trusted:  res.Trusted,
		ViaProxy: res.ViaProxy,
		Error:    res.VerifyError,
		Chain:    chain,
	}, nil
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
