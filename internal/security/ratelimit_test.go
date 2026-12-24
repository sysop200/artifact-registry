package security

import (
	"context"
	"errors"
	"testing"
)

func TestAuthProtectorLockoutAndRecovery(t *testing.T) {
	p := NewAuthProtector()

	// 5 ошибочных попыток для одного аккаунта разрешены до проверки на 6-й
	for i := 0; i < maxFailuresPerAcct; i++ {
		if err := p.CheckLoginAllowed("198.51.100.10", "alice"); err != nil {
			t.Fatalf("attempt %d unexpectedly blocked: %v", i+1, err)
		}
		p.RecordAuthResult("198.51.100.10", "alice", false)
	}

	// Следующая попытка должна вернуть ErrRateLimited
	if err := p.CheckLoginAllowed("198.51.100.10", "alice"); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("expected ErrRateLimited after %d failures, got %v", maxFailuresPerAcct, err)
	}
	if err := p.CheckFailureLockout("198.51.100.10", "alice"); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("expected Basic Auth lockout to return ErrRateLimited, got %v", err)
	}

	// Успешный вход сбрасывает блокировку аккаунта
	p.RecordAuthResult("198.51.100.10", "alice", true)
	if err := p.CheckLoginAllowed("198.51.100.10", "alice"); err != nil {
		t.Fatalf("expected account lockout to clear after success, got %v", err)
	}

	// Превышение per-IP burst лимита (20 запросов/мин)
	for i := 0; i < maxLoginPerWindow; i++ {
		if err := p.CheckLoginAllowed("203.0.113.55", "bob"); err != nil {
			t.Fatalf("burst attempt %d failed prematurely: %v", i+1, err)
		}
	}
	if err := p.CheckLoginAllowed("203.0.113.55", "bob"); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("expected ErrRateLimited on burst limit exceeded, got %v", err)
	}
}

func TestAuthProtectorArgon2SemaphoreCancelled(t *testing.T) {
	p := NewAuthProtector()
	capSem := cap(p.argonSem)
	for i := 0; i < capSem; i++ {
		ip := "198.51.100." + string(rune('1'+i))
		if err := p.acquireArgon2(context.Background(), ip); err != nil {
			t.Fatalf("acquire slot %d failed: %v", i, err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := p.acquireArgon2(ctx, "203.0.113.9"); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled when argon2 semaphore full, got %v", err)
	}
	for i := 0; i < capSem; i++ {
		ip := "198.51.100." + string(rune('1'+i))
		p.releaseArgon2(ip)
	}
}

func TestAuthProtectorArgon2PerIPLimitAndActionRateLimit(t *testing.T) {
	p := NewAuthProtector()
	for i := 0; i < maxArgonPerIP; i++ {
		if err := p.acquireArgon2(context.Background(), "192.0.2.10"); err != nil {
			t.Fatalf("per-IP acquire %d failed: %v", i, err)
		}
	}
	if err := p.acquireArgon2(context.Background(), "192.0.2.10"); !errors.Is(err, ErrArgonBusy) {
		t.Fatalf("expected ErrArgonBusy on %dth concurrent login from same IP, got %v", maxArgonPerIP+1, err)
	}
	// Другой IP не должен быть заблокирован
	if err := p.acquireArgon2(context.Background(), "192.0.2.11"); err != nil {
		t.Fatalf("different IP should succeed: %v", err)
	}
	p.releaseArgon2("192.0.2.11")
	for i := 0; i < maxArgonPerIP; i++ {
		p.releaseArgon2("192.0.2.10")
	}

	for i := 0; i < 3; i++ {
		if err := p.CheckActionRateLimit("tasks-run", "admin|127.0.0.1", 3, maxArgonWait); err != nil {
			t.Fatalf("action rate limit attempt %d failed: %v", i+1, err)
		}
	}
	if err := p.CheckActionRateLimit("tasks-run", "admin|127.0.0.1", 3, maxArgonWait); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("expected ErrRateLimited on 4th action, got %v", err)
	}
}

func TestAuthProtectorEvictsWhenFull(t *testing.T) {
	p := NewAuthProtector()
	for i := 0; i < maxTrackerEntries; i++ {
		ip := "10.0." + string(rune('a'+(i/1000)%26)) + "." + string(rune('0'+i%10))
		p.RecordAuthResult(ip+"-"+string(rune(i)), "flood", false)
	}

	newIP := "198.51.100.250"
	for i := 0; i < maxFailuresPerAcct; i++ {
		p.RecordAuthResult(newIP, "victim", false)
	}
	if err := p.CheckFailureLockout(newIP, "victim"); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("expected new IP/account to be tracked and locked out even after %d entries, got %v", maxTrackerEntries, err)
	}
}
