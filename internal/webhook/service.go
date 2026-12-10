package webhook

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"artifact-registry/internal/database"
	"artifact-registry/internal/events"
	"artifact-registry/internal/httpclient"
	"artifact-registry/internal/security"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const SignatureHeader = "X-ArtifactRegistry-Signature-256"

var (
	ErrWebhookNotFound = errors.New("вебхук не найден")
	ErrWebhookExists   = errors.New("вебхук с таким именем уже существует")
	ErrInvalidWebhook  = errors.New("некорректные параметры вебхука")
)

// Webhook — модель таблицы webhooks.
type Webhook struct {
	ID        uuid.UUID  `json:"id"`
	Name      string     `json:"name"`
	URL       string     `json:"url"`
	SecretID  *uuid.UUID `json:"secret_id,omitempty"`
	HasSecret bool       `json:"has_secret"`
	Events    []string   `json:"events"`
	Enabled   bool       `json:"enabled"`
	CreatedAt time.Time  `json:"created_at"`
	UpdatedAt time.Time  `json:"updated_at"`
}

type deliveryJob struct {
	hook    Webhook
	payload []byte
	event   string
}

// Service управляет вебхуками и доставляет события асинхронно с HMAC-SHA256 подписью и ретраями.
type Service struct {
	db     *database.DB
	sec    *security.Service
	client *httpclient.Client
	logger *slog.Logger

	mu     sync.RWMutex
	hooks  []Webhook
	queue  chan deliveryJob
	stopCh chan struct{}
	doneCh chan struct{}
	closed bool
}

func NewService(db *database.DB, sec *security.Service, bus *events.Bus, client *httpclient.Client, logger *slog.Logger) *Service {
	s := &Service{
		db:     db,
		sec:    sec,
		client: client,
		logger: logger,
		queue:  make(chan deliveryJob, 512),
		stopCh: make(chan struct{}),
		doneCh: make(chan struct{}),
	}
	if bus != nil {
		bus.Subscribe("*", func(ev events.Event) {
			// Не ретранслируем высокочастотные task.log в вебхуки
			if ev.Type == "task.log" || ev.Type == "log.entry" {
				return
			}
			s.dispatch(ev)
		})
	}
	go s.workerLoop()
	return s
}

func (s *Service) Close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	close(s.stopCh)
	s.mu.Unlock()
	<-s.doneCh
}

func (s *Service) LoadAll(ctx context.Context) error {
	list, err := s.List(ctx)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.hooks = list
	s.mu.Unlock()
	return nil
}

// ComputeSignature вычисляет HMAC-SHA256 подпись вида "sha256=<hex>".
func ComputeSignature(secret, body []byte) string {
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func (s *Service) dispatch(ev events.Event) {
	s.mu.RLock()
	if s.closed || len(s.hooks) == 0 {
		s.mu.RUnlock()
		return
	}
	hooks := append([]Webhook(nil), s.hooks...)
	s.mu.RUnlock()

	raw, err := json.Marshal(ev)
	if err != nil {
		return
	}
	for _, h := range hooks {
		if !h.Enabled || !matchesEvent(h.Events, ev.Type) {
			continue
		}
		select {
		case s.queue <- deliveryJob{hook: h, payload: raw, event: ev.Type}:
		default:
			s.logger.Warn("webhook queue full, dropping event", "webhook", h.Name, "event", ev.Type)
		}
	}
}

func matchesEvent(subs []string, evType string) bool {
	for _, s := range subs {
		if s == "*" || s == evType || (strings.HasSuffix(s, ".*") && strings.HasPrefix(evType, strings.TrimSuffix(s, "*"))) {
			return true
		}
	}
	return false
}

func (s *Service) workerLoop() {
	defer close(s.doneCh)
	for {
		select {
		case <-s.stopCh:
			return
		case job := <-s.queue:
			s.deliverWithRetry(job)
		}
	}
}

func (s *Service) deliverWithRetry(job deliveryJob) {
	var secretBytes []byte
	if job.hook.SecretID != nil {
		if plain, err := s.sec.GetSecret(context.Background(), *job.hook.SecretID); err == nil {
			secretBytes = plain
		}
	}
	backoffs := []time.Duration{0, 2 * time.Second, 5 * time.Second}
	for attempt, wait := range backoffs {
		if wait > 0 {
			select {
			case <-s.stopCh:
				return
			case <-time.After(wait):
			}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, job.hook.URL, bytes.NewReader(job.payload))
		if err != nil {
			cancel()
			return
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-ArtifactRegistry-Event", job.event)
		if len(secretBytes) > 0 {
			req.Header.Set(SignatureHeader, ComputeSignature(secretBytes, job.payload))
		}
		resp, err := s.client.Do(req)
		cancel()
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode >= 200 && resp.StatusCode < 300 {
				return
			}
		}
		if attempt == len(backoffs)-1 {
			s.logger.Warn("webhook delivery failed after retries", "webhook", job.hook.Name, "event", job.event)
		}
	}
}

func (s *Service) List(ctx context.Context) ([]Webhook, error) {
	rows, err := s.db.Pool.Query(ctx, `
		SELECT id, name, url, secret_id, events, enabled, created_at, updated_at
		FROM webhooks
		ORDER BY name ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Webhook
	for rows.Next() {
		var (
			w   Webhook
			raw []byte
		)
		if err := rows.Scan(&w.ID, &w.Name, &w.URL, &w.SecretID, &raw, &w.Enabled, &w.CreatedAt, &w.UpdatedAt); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(raw, &w.Events)
		if w.Events == nil {
			w.Events = []string{}
		}
		w.HasSecret = w.SecretID != nil
		out = append(out, w)
	}
	if out == nil {
		out = []Webhook{}
	}
	return out, rows.Err()
}

func (s *Service) Create(ctx context.Context, name, targetURL, secret string, evTypes []string, enabled bool) (*Webhook, error) {
	if err := s.db.Freeze.CheckWritable(); err != nil {
		return nil, err
	}
	name = strings.TrimSpace(name)
	u, err := url.Parse(strings.TrimSpace(targetURL))
	if name == "" || err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, ErrInvalidWebhook
	}
	if len(evTypes) == 0 {
		evTypes = []string{"*"}
	}
	var secretID *uuid.UUID
	if secret != "" {
		sid, err := s.sec.StoreSecret(ctx, "webhook:"+name, []byte(secret))
		if err != nil {
			return nil, err
		}
		secretID = &sid
	}
	evJSON, _ := json.Marshal(evTypes)

	var w Webhook
	var outRaw []byte
	err = s.db.Pool.QueryRow(ctx, `
		INSERT INTO webhooks (name, url, secret_id, events, enabled, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, NOW(), NOW())
		RETURNING id, name, url, secret_id, events, enabled, created_at, updated_at
	`, name, strings.TrimSpace(targetURL), secretID, evJSON, enabled).Scan(
		&w.ID, &w.Name, &w.URL, &w.SecretID, &outRaw, &w.Enabled, &w.CreatedAt, &w.UpdatedAt,
	)
	if err != nil {
		if secretID != nil {
			_ = s.sec.DeleteSecret(ctx, *secretID)
		}
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return nil, ErrWebhookExists
		}
		return nil, err
	}
	_ = json.Unmarshal(outRaw, &w.Events)
	w.HasSecret = w.SecretID != nil
	_ = s.LoadAll(ctx)
	return &w, nil
}

func (s *Service) Delete(ctx context.Context, id uuid.UUID) error {
	if err := s.db.Freeze.CheckWritable(); err != nil {
		return err
	}
	var secID *uuid.UUID
	err := s.db.Pool.QueryRow(ctx, `DELETE FROM webhooks WHERE id = $1 RETURNING secret_id`, id).Scan(&secID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrWebhookNotFound
		}
		return err
	}
	if secID != nil {
		_ = s.sec.DeleteSecret(ctx, *secID)
	}
	_ = s.LoadAll(ctx)
	return nil
}
