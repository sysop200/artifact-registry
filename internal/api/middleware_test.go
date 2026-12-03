package api

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"artifact-registry/internal/support"
)

func TestRequestLoggingAndRecovererMiddleware(t *testing.T) {
	hub := support.NewLogHub(slog.LevelInfo, 100)
	base := slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: hub.LevelVar()})
	logger := slog.New(support.NewTeeHandler(base, hub))

	mux := http.NewServeMux()
	mux.HandleFunc("/ok", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
	mux.HandleFunc("/ssrf", func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "outbound request blocked by Anti-SSRF policy: restricted IP 10.227.5.52", http.StatusForbidden)
	})
	mux.HandleFunc("/boom", func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "upstream unavailable: dial tcp timeout", http.StatusBadGateway)
	})
	mux.HandleFunc("/panic", func(http.ResponseWriter, *http.Request) {
		panic("unexpected nil deref")
	})

	handler := slogRecovererMiddleware(logger)(requestLoggingMiddleware(logger)(mux))

	// 200 OK на уровне INFO не логируется (только на DEBUG)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/ok", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	if len(hub.Recent(10)) != 0 {
		t.Fatalf("expected 0 log entries at INFO for 200 OK, got %d", len(hub.Recent(10)))
	}

	// 403 Anti-SSRF логируется на уровне WARN с текстом ошибки
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/ssrf", nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403, got %d", rec.Code)
	}

	// 502 Bad Gateway логируется на уровне ERROR
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/boom", nil))
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("expected 502, got %d", rec.Code)
	}

	// Panic перехватывается, возвращает 500 и логируется как ERROR
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/panic", nil))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500 on panic, got %d", rec.Code)
	}

	entries := hub.Recent(10)
	if len(entries) != 3 {
		t.Fatalf("expected 3 log entries (403, 502, panic), got %d: %+v", len(entries), entries)
	}

	if entries[0].Level != "WARN" || !strings.Contains(entries[0].Attrs["error"].(string), "10.227.5.52") {
		t.Errorf("expected WARN entry with SSRF error text, got: %+v", entries[0])
	}
	if entries[1].Level != "ERROR" || !strings.Contains(entries[1].Attrs["error"].(string), "dial tcp timeout") {
		t.Errorf("expected ERROR entry with upstream error text, got: %+v", entries[1])
	}
	if entries[2].Level != "ERROR" || !strings.Contains(entries[2].Attrs["panic"].(string), "unexpected nil deref") {
		t.Errorf("expected ERROR entry for panic, got: %+v", entries[2])
	}
}
