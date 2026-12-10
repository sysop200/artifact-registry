package security

import (
	"context"
	"errors"
	"net/http"
	"runtime"
	"strings"
	"sync"
	"time"
)

var ErrRateLimited = errors.New("слишком много попыток аутентификации, повторите позже")

const (
	loginWindow        = time.Minute
	maxLoginPerWindow  = 20
	failureWindow      = 15 * time.Minute
	maxFailuresPerAcct = 5
	maxFailuresPerIP   = 20
	maxTrackerEntries  = 10000
)

type windowCounter struct {
	timestamps []time.Time
	lastSeen   time.Time
}

// AuthProtector ограничивает частоту попыток входа (brute-force), блокирует серии ошибок
// и ограничивает число одновременных вычислений Argon2id для защиты от CPU/RAM DoS.
type AuthProtector struct {
	mu           sync.Mutex
	loginReqs    map[string]*windowCounter // key: clientIP
	acctFailures map[string]*windowCounter // key: clientIP + "|" + username
	ipFailures   map[string]*windowCounter // key: clientIP
	lastSweep    time.Time
	argonSem     chan struct{}
}

func NewAuthProtector() *AuthProtector {
	maxConc := runtime.NumCPU() * 2
	if maxConc < 8 {
		maxConc = 8
	}
	if maxConc > 32 {
		maxConc = 32
	}
	return &AuthProtector{
		loginReqs:    make(map[string]*windowCounter),
		acctFailures: make(map[string]*windowCounter),
		ipFailures:   make(map[string]*windowCounter),
		lastSweep:    time.Now(),
		argonSem:     make(chan struct{}, maxConc),
	}
}

func (a *AuthProtector) acquireArgon2(ctx context.Context) error {
	select {
	case a.argonSem <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (a *AuthProtector) releaseArgon2() {
	select {
	case <-a.argonSem:
	default:
	}
}

// CheckLoginAllowed проверяет rate limit на login-эндпоинтах и блокировку после серии ошибок.
func (a *AuthProtector) CheckLoginAllowed(ip, username string) error {
	ip = normalizeLimiterKey(ip, "unknown")
	acctKey := ip + "|" + strings.ToLower(strings.TrimSpace(username))
	now := time.Now()

	a.mu.Lock()
	defer a.mu.Unlock()
	a.maybeSweepLocked(now)

	if isLocked(a.acctFailures[acctKey], now, failureWindow, maxFailuresPerAcct) ||
		isLocked(a.ipFailures[ip], now, failureWindow, maxFailuresPerIP) {
		return ErrRateLimited
	}

	c := a.loginReqs[ip]
	if c == nil {
		if len(a.loginReqs) >= maxTrackerEntries {
			evictWindowTrackerLocked(a.loginReqs, now, loginWindow)
		}
		c = &windowCounter{}
		a.loginReqs[ip] = c
	}
	pruneWindow(c, now, loginWindow)
	if len(c.timestamps) >= maxLoginPerWindow {
		return ErrRateLimited
	}
	c.timestamps = append(c.timestamps, now)
	c.lastSeen = now
	return nil
}

// CheckFailureLockout проверяет блокировку после серии неверных паролей (для Basic Auth и др.).
func (a *AuthProtector) CheckFailureLockout(ip, username string) error {
	ip = normalizeLimiterKey(ip, "unknown")
	acctKey := ip + "|" + strings.ToLower(strings.TrimSpace(username))
	now := time.Now()

	a.mu.Lock()
	defer a.mu.Unlock()
	a.maybeSweepLocked(now)

	if isLocked(a.acctFailures[acctKey], now, failureWindow, maxFailuresPerAcct) ||
		isLocked(a.ipFailures[ip], now, failureWindow, maxFailuresPerIP) {
		return ErrRateLimited
	}
	return nil
}

// RecordAuthResult фиксирует успех (сбрасывает счётчик аккаунта) или ошибку (увеличивает счётчики).
func (a *AuthProtector) RecordAuthResult(ip, username string, success bool) {
	ip = normalizeLimiterKey(ip, "unknown")
	acctKey := ip + "|" + strings.ToLower(strings.TrimSpace(username))
	now := time.Now()

	a.mu.Lock()
	defer a.mu.Unlock()

	if success {
		delete(a.acctFailures, acctKey)
		return
	}

	addWindowEvent(a.acctFailures, acctKey, now, failureWindow)
	addWindowEvent(a.ipFailures, ip, now, failureWindow)
}

func normalizeLimiterKey(raw, fallback string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return fallback
	}
	return s
}

func pruneWindow(c *windowCounter, now time.Time, window time.Duration) {
	cutoff := now.Add(-window)
	keep := 0
	for _, ts := range c.timestamps {
		if ts.After(cutoff) {
			c.timestamps[keep] = ts
			keep++
		}
	}
	c.timestamps = c.timestamps[:keep]
}

func isLocked(c *windowCounter, now time.Time, window time.Duration, limit int) bool {
	if c == nil {
		return false
	}
	pruneWindow(c, now, window)
	return len(c.timestamps) >= limit
}

func addWindowEvent(m map[string]*windowCounter, key string, now time.Time, window time.Duration) {
	c := m[key]
	if c == nil {
		if len(m) >= maxTrackerEntries {
			evictWindowTrackerLocked(m, now, window)
		}
		c = &windowCounter{}
		m[key] = c
	}
	pruneWindow(c, now, window)
	c.timestamps = append(c.timestamps, now)
	c.lastSeen = now
}

func evictWindowTrackerLocked(m map[string]*windowCounter, now time.Time, window time.Duration) {
	sweepMap(m, now, window)
	if len(m) < maxTrackerEntries {
		return
	}
	var oldestKey string
	var oldestTime time.Time
	first := true
	for k, c := range m {
		if first || c.lastSeen.Before(oldestTime) {
			oldestKey = k
			oldestTime = c.lastSeen
			first = false
		}
	}
	if !first {
		delete(m, oldestKey)
	}
}

func (a *AuthProtector) maybeSweepLocked(now time.Time) {
	if now.Sub(a.lastSweep) < 5*time.Minute {
		return
	}
	a.lastSweep = now
	sweepMap(a.loginReqs, now, loginWindow)
	sweepMap(a.acctFailures, now, failureWindow)
	sweepMap(a.ipFailures, now, failureWindow)
}

func sweepMap(m map[string]*windowCounter, now time.Time, window time.Duration) {
	for k, c := range m {
		pruneWindow(c, now, window)
		if len(c.timestamps) == 0 && now.Sub(c.lastSeen) > window {
			delete(m, k)
		}
	}
}

// WriteRateLimitedHTTP отвечает стандартным 429 Too Many Requests для протокольных обработчиков.
func WriteRateLimitedHTTP(w http.ResponseWriter, msg string) {
	if msg == "" {
		msg = ErrRateLimited.Error()
	}
	w.Header().Set("Retry-After", "60")
	http.Error(w, msg, http.StatusTooManyRequests)
}
