package email

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"net"
	"net/smtp"
	"strings"
	"time"

	"artifact-registry/internal/database"
	"artifact-registry/internal/httpclient"
	"artifact-registry/internal/security"
	"artifact-registry/internal/ssl"

	"github.com/google/uuid"
)

const settingsKey = "smtp"

// Settings — настройки SMTP-сервера (пароль шифруется в таблице secrets).
type Settings struct {
	Enabled          bool   `json:"enabled"`
	Host             string `json:"host"`
	Port             int    `json:"port"`
	Username         string `json:"username,omitempty"`
	PasswordSecretID string `json:"password_secret_id,omitempty"`
	HasPassword      bool   `json:"has_password,omitempty"`
	FromAddress      string `json:"from_address"`
	SubjectPrefix    string `json:"subject_prefix,omitempty"`
	TLSMode          string `json:"tls_mode"` // none | starttls | tls
}

type Service struct {
	db    *database.DB
	sec   *security.Service
	trust *ssl.Service
	hc    *httpclient.Client
}

func NewService(db *database.DB, sec *security.Service, trust *ssl.Service, hc *httpclient.Client) *Service {
	return &Service{db: db, sec: sec, trust: trust, hc: hc}
}

func (s *Service) GetSettings(ctx context.Context) (*Settings, error) {
	var raw []byte
	err := s.db.Pool.QueryRow(ctx, `SELECT value FROM system_settings WHERE key = $1`, settingsKey).Scan(&raw)
	if err != nil {
		return &Settings{Port: 587, TLSMode: "starttls", FromAddress: "artifact-registry@localhost"}, nil
	}
	var st Settings
	_ = json.Unmarshal(raw, &st)
	if st.Port == 0 {
		st.Port = 587
	}
	if st.TLSMode == "" {
		st.TLSMode = "starttls"
	}
	st.HasPassword = st.PasswordSecretID != ""
	return &st, nil
}

func (s *Service) SaveSettings(ctx context.Context, st Settings, newPassword string) (*Settings, error) {
	if err := s.db.Freeze.CheckWritable(); err != nil {
		return nil, err
	}
	existing, _ := s.GetSettings(ctx)
	if st.PasswordSecretID == "" && existing != nil {
		st.PasswordSecretID = existing.PasswordSecretID
	}
	if newPassword != "" {
		if st.PasswordSecretID != "" {
			sid, err := uuid.Parse(st.PasswordSecretID)
			if err != nil {
				return nil, fmt.Errorf("invalid smtp password_secret_id: %w", err)
			}
			if err := s.sec.UpdateSecret(ctx, sid, []byte(newPassword)); err != nil {
				return nil, fmt.Errorf("update smtp password: %w", err)
			}
		} else {
			sid, err := s.sec.StoreSecret(ctx, "smtp-password", []byte(newPassword))
			if err != nil {
				return nil, err
			}
			st.PasswordSecretID = sid.String()
		}
	}
	st.HasPassword = st.PasswordSecretID != ""
	raw, _ := json.Marshal(st)
	_, err := s.db.Pool.Exec(ctx, `
		INSERT INTO system_settings (key, value, updated_at) VALUES ($1, $2, NOW())
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = NOW()
	`, settingsKey, raw)
	return &st, err
}

// Send отправляет письмо через настроенный SMTP-сервер (поддержка none, STARTTLS, implicit TLS и Custom TrustStore).
func (s *Service) Send(ctx context.Context, to, subject, body string) error {
	st, err := s.GetSettings(ctx)
	if err != nil {
		return err
	}
	return s.sendWithSettings(ctx, st, to, subject, body)
}

func (s *Service) sendWithSettings(ctx context.Context, st *Settings, to, subject, body string) error {
	if st == nil || strings.TrimSpace(st.Host) == "" {
		return fmt.Errorf("SMTP-сервер не настроен")
	}
	addr := fmt.Sprintf("%s:%d", st.Host, st.Port)

	tlsCfg := &tls.Config{ServerName: st.Host, MinVersion: tls.VersionTLS12}
	if s.trust != nil {
		if pool, err := s.trust.BuildCertPool(ctx); err == nil {
			tlsCfg.RootCAs = pool
		}
	}

	var client *smtp.Client
	dialTCP := func(c context.Context, network, target string) (net.Conn, error) {
		if s.hc != nil {
			return s.hc.DialContext(c, network, target)
		}
		return (&net.Dialer{Timeout: 10 * time.Second}).DialContext(c, network, target)
	}
	if strings.EqualFold(st.TLSMode, "tls") {
		rawConn, err := dialTCP(ctx, "tcp", addr)
		if err != nil {
			return fmt.Errorf("SMTP TLS dial: %w", err)
		}
		tlsConn := tls.Client(rawConn, tlsCfg)
		if err := tlsConn.HandshakeContext(ctx); err != nil {
			_ = rawConn.Close()
			return fmt.Errorf("SMTP TLS handshake: %w", err)
		}
		client, err = smtp.NewClient(tlsConn, st.Host)
		if err != nil {
			_ = tlsConn.Close()
			return err
		}
	} else {
		conn, err := dialTCP(ctx, "tcp", addr)
		if err != nil {
			return fmt.Errorf("SMTP dial: %w", err)
		}
		client, err = smtp.NewClient(conn, st.Host)
		if err != nil {
			return err
		}
		if strings.EqualFold(st.TLSMode, "starttls") {
			ok, _ := client.Extension("STARTTLS")
			if !ok {
				_ = client.Close()
				return fmt.Errorf("SMTP-сервер не поддерживает STARTTLS при выбранном режиме tls_mode=starttls")
			}
			if err := client.StartTLS(tlsCfg); err != nil {
				_ = client.Close()
				return fmt.Errorf("SMTP STARTTLS: %w", err)
			}
		}
	}
	defer func() { _ = client.Close() }()

	if st.Username != "" && st.PasswordSecretID != "" {
		if sid, err := uuid.Parse(st.PasswordSecretID); err == nil {
			if pass, err := s.sec.GetSecret(ctx, sid); err == nil {
				auth := smtp.PlainAuth("", st.Username, string(pass), st.Host)
				if err := client.Auth(auth); err != nil {
					return fmt.Errorf("SMTP auth: %w", err)
				}
			}
		}
	}

	from := strings.TrimSpace(st.FromAddress)
	if from == "" {
		from = "artifact-registry@localhost"
	}
	to = strings.TrimSpace(to)
	if hasControlChars(from) || hasControlChars(to) {
		return fmt.Errorf("некорректный адрес отправителя или получателя (обнаружены недопустимые управляющие символы)")
	}
	if err := client.Mail(from); err != nil {
		return err
	}
	if err := client.Rcpt(to); err != nil {
		return err
	}
	wc, err := client.Data()
	if err != nil {
		return err
	}
	cleanSubj := sanitizeHeaderValue(subject)
	cleanPrefix := sanitizeHeaderValue(st.SubjectPrefix)
	fullSubj := cleanSubj
	if cleanPrefix != "" {
		fullSubj = cleanPrefix + " " + cleanSubj
	}
	msg := fmt.Sprintf("From: %s\r\nTo: %s\r\nSubject: %s\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=utf-8\r\n\r\n%s\r\n",
		from, to, fullSubj, body)
	if _, err := wc.Write([]byte(msg)); err != nil {
		return err
	}
	if err := wc.Close(); err != nil {
		return err
	}
	return client.Quit()
}

func hasControlChars(s string) bool {
	return strings.ContainsAny(s, "\r\n\x00")
}

func sanitizeHeaderValue(s string) string {
	r := strings.NewReplacer("\r", " ", "\n", " ", "\x00", "")
	return strings.TrimSpace(r.Replace(s))
}
