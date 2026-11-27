package routing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	"artifact-registry/internal/database"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const (
	ModeAllow = "ALLOW"
	ModeBlock = "BLOCK"
)

var (
	ErrRuleNotFound = errors.New("правило маршрутизации не найдено")
	ErrRuleExists   = errors.New("правило маршрутизации с таким именем уже существует")
	ErrInvalidRule  = errors.New("некорректное правило маршрутизации")
)

// Rule описывает правило маршрутизации (ALLOW / BLOCK с RE2 regex-паттернами) для proxy-репозиториев.
type Rule struct {
	ID          uuid.UUID `json:"id"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	Mode        string    `json:"mode"` // ALLOW | BLOCK
	Matchers    []string  `json:"matchers"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

type compiledRule struct {
	mode     string
	patterns []string
	regexps  []*regexp.Regexp
}

// Service управляет таблицей routing_rules и кэширует скомпилированные RE2 регулярные выражения.
type Service struct {
	db *database.DB

	mu    sync.RWMutex
	cache map[uuid.UUID]*compiledRule
}

func NewService(db *database.DB) *Service {
	return &Service{
		db:    db,
		cache: make(map[uuid.UUID]*compiledRule),
	}
}

func compile(mode string, matchers []string) (*compiledRule, error) {
	mode = strings.ToUpper(strings.TrimSpace(mode))
	if mode != ModeAllow && mode != ModeBlock {
		return nil, fmt.Errorf("%w: mode должен быть ALLOW или BLOCK", ErrInvalidRule)
	}
	cr := &compiledRule{mode: mode}
	for _, m := range matchers {
		m = strings.TrimSpace(m)
		if m == "" {
			continue
		}
		re, err := regexp.Compile(m)
		if err != nil {
			return nil, fmt.Errorf("%w: некорректное регулярное выражение %q: %v", ErrInvalidRule, m, err)
		}
		cr.patterns = append(cr.patterns, m)
		cr.regexps = append(cr.regexps, re)
	}
	return cr, nil
}

// LoadAll загружает все правила из БД в память.
func (s *Service) LoadAll(ctx context.Context) error {
	rules, err := s.List(ctx)
	if err != nil {
		return err
	}
	next := make(map[uuid.UUID]*compiledRule, len(rules))
	for _, r := range rules {
		if cr, err := compile(r.Mode, r.Matchers); err == nil {
			next[r.ID] = cr
		}
	}
	s.mu.Lock()
	s.cache = next
	s.mu.Unlock()
	return nil
}

// Check проверяет, разрешён ли путь pathWithQuery указанным правилом маршрутизации.
// Если ruleID == nil, возвращается true (разрешено).
func (s *Service) Check(ruleID *uuid.UUID, pathWithQuery string) bool {
	if ruleID == nil {
		return true
	}
	s.mu.RLock()
	cr, ok := s.cache[*ruleID]
	s.mu.RUnlock()
	if !ok || cr == nil {
		return true
	}
	allowed, _ := evaluateCompiled(cr, pathWithQuery)
	return allowed
}

func evaluateCompiled(cr *compiledRule, pathWithQuery string) (allowed bool, matched string) {
	// Приводим к ведущему '/' для единообразия с Nexus Routing Rules
	target := pathWithQuery
	if !strings.HasPrefix(target, "/") {
		target = "/" + target
	}
	for i, re := range cr.regexps {
		if re.MatchString(target) || re.MatchString(strings.TrimPrefix(target, "/")) {
			if cr.mode == ModeAllow {
				return true, cr.patterns[i]
			}
			return false, cr.patterns[i]
		}
	}
	// Если ни один паттерн не совпал: ALLOW -> запретить, BLOCK -> разрешить
	return cr.mode == ModeBlock, ""
}

// Preview проверяет тестовый путь против переданного режима и списка regex-матчеров.
func (s *Service) Preview(mode string, matchers []string, testPath string) (allowed bool, matchedPattern string, err error) {
	cr, err := compile(mode, matchers)
	if err != nil {
		return false, "", err
	}
	allowed, matchedPattern = evaluateCompiled(cr, testPath)
	return allowed, matchedPattern, nil
}

func (s *Service) List(ctx context.Context) ([]Rule, error) {
	rows, err := s.db.Pool.Query(ctx, `
		SELECT id, name, description, mode, matchers, created_at, updated_at
		FROM routing_rules
		ORDER BY name ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Rule
	for rows.Next() {
		var (
			r   Rule
			raw []byte
		)
		if err := rows.Scan(&r.ID, &r.Name, &r.Description, &r.Mode, &raw, &r.CreatedAt, &r.UpdatedAt); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(raw, &r.Matchers)
		if r.Matchers == nil {
			r.Matchers = []string{}
		}
		out = append(out, r)
	}
	if out == nil {
		out = []Rule{}
	}
	return out, rows.Err()
}

func (s *Service) Create(ctx context.Context, name, description, mode string, matchers []string) (*Rule, error) {
	if err := s.db.Freeze.CheckWritable(); err != nil {
		return nil, err
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, fmt.Errorf("%w: имя правила обязательно", ErrInvalidRule)
	}
	cr, err := compile(mode, matchers)
	if err != nil {
		return nil, err
	}
	if cr.patterns == nil {
		cr.patterns = []string{}
	}
	mJSON, _ := json.Marshal(cr.patterns)

	var r Rule
	var outRaw []byte
	err = s.db.Pool.QueryRow(ctx, `
		INSERT INTO routing_rules (name, description, mode, matchers, created_at, updated_at)
		VALUES ($1, $2, $3, $4, NOW(), NOW())
		RETURNING id, name, description, mode, matchers, created_at, updated_at
	`, name, description, cr.mode, mJSON).Scan(&r.ID, &r.Name, &r.Description, &r.Mode, &outRaw, &r.CreatedAt, &r.UpdatedAt)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return nil, ErrRuleExists
		}
		return nil, err
	}
	_ = json.Unmarshal(outRaw, &r.Matchers)

	s.mu.Lock()
	s.cache[r.ID] = cr
	s.mu.Unlock()
	return &r, nil
}

func (s *Service) Update(ctx context.Context, name, description, mode string, matchers []string) (*Rule, error) {
	if err := s.db.Freeze.CheckWritable(); err != nil {
		return nil, err
	}
	cr, err := compile(mode, matchers)
	if err != nil {
		return nil, err
	}
	if cr.patterns == nil {
		cr.patterns = []string{}
	}
	mJSON, _ := json.Marshal(cr.patterns)

	var r Rule
	var outRaw []byte
	err = s.db.Pool.QueryRow(ctx, `
		UPDATE routing_rules
		SET description = $2, mode = $3, matchers = $4, updated_at = NOW()
		WHERE name = $1
		RETURNING id, name, description, mode, matchers, created_at, updated_at
	`, name, description, cr.mode, mJSON).Scan(&r.ID, &r.Name, &r.Description, &r.Mode, &outRaw, &r.CreatedAt, &r.UpdatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrRuleNotFound
		}
		return nil, err
	}
	_ = json.Unmarshal(outRaw, &r.Matchers)

	s.mu.Lock()
	s.cache[r.ID] = cr
	s.mu.Unlock()
	return &r, nil
}

func (s *Service) Delete(ctx context.Context, name string) error {
	if err := s.db.Freeze.CheckWritable(); err != nil {
		return err
	}
	var id uuid.UUID
	err := s.db.Pool.QueryRow(ctx, `DELETE FROM routing_rules WHERE name = $1 RETURNING id`, name).Scan(&id)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrRuleNotFound
		}
		return err
	}
	s.mu.Lock()
	delete(s.cache, id)
	s.mu.Unlock()
	return nil
}
