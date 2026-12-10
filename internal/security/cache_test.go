package security

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"artifact-registry/internal/config"
)

func TestPrincipalCacheLifecycleAndAuditSpool(t *testing.T) {
	tmpDir := t.TempDir()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	box, err := NewSecretBox("test", make([]byte, 32))
	if err != nil {
		t.Fatalf("NewSecretBox failed: %v", err)
	}
	svc := NewService(nil, config.SecurityConfig{}, tmpDir, box, logger)

	p := &Principal{
		UserID:      "u-1",
		Username:    "alice",
		Roles:       []string{"developer"},
		Permissions: []string{"ar:repository-view:*:read"},
		SessionJTI:  "jti-123",
	}
	svc.setCachedPrincipal("jti-123", p)

	got, hit := svc.getCachedPrincipal("jti-123")
	if !hit || got == nil || got.Username != "alice" {
		t.Fatalf("expected cache hit for jti-123, got hit=%v principal=%+v", hit, got)
	}
	// Мутация возвращённой копии не должна портить кэш
	got.Permissions[0] = "tampered"
	got2, _ := svc.getCachedPrincipal("jti-123")
	if got2.Permissions[0] != "ar:repository-view:*:read" {
		t.Fatalf("cache entry was mutated via returned principal clone: %v", got2.Permissions)
	}

	svc.InvalidatePrincipalCache("jti-123")
	if _, hit := svc.getCachedPrincipal("jti-123"); hit {
		t.Fatal("expected cache miss after InvalidatePrincipalCache")
	}

	// Запись аудита при недоступной БД должна сохраняться в локальный audit-spool.jsonl
	svc.RecordAudit(context.Background(), "alice", "127.0.0.1", "security", "login", "alice", "success", map[string]any{"k": "v"})
	spoolFile := filepath.Join(tmpDir, "audit-spool.jsonl")
	raw, readErr := os.ReadFile(spoolFile)
	if readErr != nil {
		t.Fatalf("expected audit spool file %s: %v", spoolFile, readErr)
	}
	if !strings.Contains(string(raw), `"actor":"alice"`) || !strings.Contains(string(raw), `"action":"login"`) {
		t.Fatalf("unexpected spool content: %s", string(raw))
	}
}
