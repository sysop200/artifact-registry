package api

import (
	"bufio"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"artifact-registry/internal/config"
	"artifact-registry/internal/database"
	"artifact-registry/internal/events"
	"artifact-registry/internal/security"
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

func TestTrustedRealIPAndSecurityHeaders(t *testing.T) {
	trusted := parseTrustedProxies([]string{"127.0.0.1/32"})
	var seenIP string
	handler := trustedRealIPMiddleware(trusted)(securityHeadersMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenIP = clientIP(r)
		w.WriteHeader(http.StatusOK)
	})))

	// 1. Недоверенный клиент не может подделать X-Forwarded-For или X-Forwarded-Proto
	reqUntrusted := httptest.NewRequest(http.MethodGet, "/api/docs", nil)
	reqUntrusted.RemoteAddr = "203.0.113.5:12345"
	reqUntrusted.Header.Set("X-Forwarded-For", "127.0.0.1")
	reqUntrusted.Header.Set("X-Forwarded-Proto", "https")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, reqUntrusted)
	if seenIP != "203.0.113.5" {
		t.Fatalf("untrusted X-Forwarded-For spoofed IP: got %q, want 203.0.113.5", seenIP)
	}
	if rec.Header().Get("Strict-Transport-Security") != "" {
		t.Fatalf("untrusted proxy should not trigger HSTS header")
	}
	if rec.Header().Get("Content-Security-Policy") == "" {
		t.Fatalf("/api/docs must include Content-Security-Policy header")
	}

	// 2. Доверенный прокси (Nginx на 127.0.0.1) передаёт реальный IP клиента
	reqTrusted := httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil)
	reqTrusted.RemoteAddr = "127.0.0.1:45678"
	reqTrusted.Header.Set("X-Forwarded-For", "198.51.100.77, 127.0.0.1")
	reqTrusted.Header.Set("X-Forwarded-Proto", "https")
	rec2 := httptest.NewRecorder()
	handler.ServeHTTP(rec2, reqTrusted)
	if seenIP != "198.51.100.77" {
		t.Fatalf("expected real client IP 198.51.100.77, got %q", seenIP)
	}
	if rec2.Header().Get("Strict-Transport-Security") == "" {
		t.Fatalf("trusted HTTPS proxy should set Strict-Transport-Security")
	}
}

func TestCORSWildcardNeverReflectsCredentials(t *testing.T) {
	mw := corsMiddleware(config.CORSConfig{
		Enabled:          true,
		AllowedOrigins:   []string{"*"},
		AllowedMethods:   []string{"GET", "POST"},
		AllowCredentials: true,
	})(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest(http.MethodGet, "/api/v1/system/info", nil)
	req.Header.Set("Origin", "https://evil.example")
	rec := httptest.NewRecorder()
	mw.ServeHTTP(rec, req)
	if rec.Header().Get("Access-Control-Allow-Credentials") != "" {
		t.Fatalf("wildcard CORS must never set Access-Control-Allow-Credentials")
	}
	if rec.Header().Get("Access-Control-Allow-Origin") == "https://evil.example" {
		t.Fatalf("wildcard CORS must never reflect arbitrary Origin with credentials")
	}
}

func TestMetricsAccessMiddleware(t *testing.T) {
	s := &Server{cfg: &config.Config{}}
	mw := s.metricsAccessMiddleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	// 1. Внешний анонимный запрос -> 401
	reqExt := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	reqExt.RemoteAddr = "203.0.113.99:4000"
	recExt := httptest.NewRecorder()
	mw.ServeHTTP(recExt, reqExt)
	if recExt.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated external /metrics, got %d", recExt.Code)
	}

	// 2. Авторизованный пользователь без прав ar:settings:read -> 403
	reqUser := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	reqUser.RemoteAddr = "203.0.113.99:4000"
	reqUser = reqUser.WithContext(context.WithValue(reqUser.Context(), ctxPrincipalKey, &security.Principal{
		Username:    "dev",
		Permissions: []string{"ar:search:read"},
	}))
	recUser := httptest.NewRecorder()
	mw.ServeHTTP(recUser, reqUser)
	if recUser.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for user without ar:settings:read, got %d", recUser.Code)
	}

	// 3. Loopback запрос (локальный Prometheus) -> 200
	reqLocal := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	reqLocal.RemoteAddr = "127.0.0.1:4000"
	recLocal := httptest.NewRecorder()
	mw.ServeHTTP(recLocal, reqLocal)
	if recLocal.Code != http.StatusOK {
		t.Fatalf("expected 200 for loopback /metrics, got %d", recLocal.Code)
	}

	// 4. Подмена X-Forwarded-For: 127.0.0.1 через доверенный прокси не даёт доступ к /metrics
	trusted := parseTrustedProxies([]string{"10.0.0.0/8", "127.0.0.1/32"})
	fullMW := trustedRealIPMiddleware(trusted)(mw)
	reqSpoof := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	reqSpoof.RemoteAddr = "10.0.0.5:4000"
	reqSpoof.Header.Set("X-Forwarded-For", "127.0.0.1")
	recSpoof := httptest.NewRecorder()
	fullMW.ServeHTTP(recSpoof, reqSpoof)
	if recSpoof.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 when XFF is spoofed to 127.0.0.1 through non-loopback proxy, got %d", recSpoof.Code)
	}

	// 5. Запрос с 127.0.0.1, но с proxy-заголовком X-Forwarded-For -> 401
	reqProxiedLocal := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	reqProxiedLocal.RemoteAddr = "127.0.0.1:4000"
	reqProxiedLocal.Header.Set("X-Forwarded-For", "127.0.0.1")
	recProxiedLocal := httptest.NewRecorder()
	fullMW.ServeHTTP(recProxiedLocal, reqProxiedLocal)
	if recProxiedLocal.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 when /metrics arrives with XFF even from loopback, got %d", recProxiedLocal.Code)
	}
}

func TestTrustedRealIPAllTrustedChainPreservesPeer(t *testing.T) {
	trusted := parseTrustedProxies([]string{"10.0.0.0/8", "127.0.0.1/32"})
	var seenClientIP, seenPeerIP string
	handler := trustedRealIPMiddleware(trusted)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenClientIP = clientIP(r)
		seenPeerIP = peerIP(r)
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "10.0.0.5:1234"
	req.Header.Set("X-Forwarded-For", "127.0.0.1, 10.0.0.8")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if seenClientIP != "10.0.0.5" || seenPeerIP != "10.0.0.5" {
		t.Fatalf("expected all-trusted XFF chain not to overwrite peer addr; got client=%q peer=%q", seenClientIP, seenPeerIP)
	}
}

func TestRequestLoggingAndBodyReadTimeoutMiddleware(t *testing.T) {
	hub := support.NewLogHub(slog.LevelDebug, 20)
	base := slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: hub.LevelVar()})
	logger := slog.New(support.NewTeeHandler(base, hub))

	h := bodyReadTimeoutMiddleware(5*time.Second, 30*time.Second)(
		requestLoggingMiddleware(logger)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/plain")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte("bad request detail"))
		})),
	)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/test", strings.NewReader(`{}`))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
	entries := hub.Recent(5)
	if len(entries) == 0 || entries[len(entries)-1].Message != "http request error" {
		t.Fatalf("expected logged http request error, got %+v", entries)
	}
	if entries[len(entries)-1].Attrs["error"] != "bad request detail" {
		t.Fatalf("expected error body snippet in log attrs, got %+v", entries[len(entries)-1].Attrs)
	}
}

func TestSSEStreamingThroughMiddleware(t *testing.T) {
	hub := support.NewLogHub(slog.LevelInfo, 20)
	base := slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: hub.LevelVar()})
	logger := slog.New(support.NewTeeHandler(base, hub))

	bus := events.NewBus()
	s := &Server{
		db:  &database.DB{Freeze: &database.FreezeGuard{}},
		bus: bus,
	}

	authInject := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.Header.Get("X-Test-Auth") {
			case "1":
				ctx := context.WithValue(r.Context(), ctxPrincipalKey, &security.Principal{Username: "admin"})
				r = r.WithContext(ctx)
			case "anon":
				ctx := context.WithValue(r.Context(), ctxPrincipalKey, &security.Principal{Username: "anonymous", Anonymous: true})
				r = r.WithContext(ctx)
			}
			next.ServeHTTP(w, r)
		})
	}

	chain := bodyReadTimeoutMiddleware(5*time.Second, 30*time.Second)(
		metricsMiddleware(
			authInject(
				requestLoggingMiddleware(logger)(http.HandlerFunc(s.handleSSE)),
			),
		),
	)

	// 1. Неавторизованный запрос -> 401
	unauthRec := httptest.NewRecorder()
	chain.ServeHTTP(unauthRec, httptest.NewRequest(http.MethodGet, "/api/v1/events/stream", nil))
	if unauthRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated SSE, got %d", unauthRec.Code)
	}

	// 1b. Анонимный принципал (при включённом anonymous) -> 401
	anonReq := httptest.NewRequest(http.MethodGet, "/api/v1/events/stream", nil)
	anonReq.Header.Set("X-Test-Auth", "anon")
	anonRec := httptest.NewRecorder()
	chain.ServeHTTP(anonRec, anonReq)
	if anonRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for anonymous principal on SSE, got %d", anonRec.Code)
	}

	// 2. Авторизованный запрос через ResponseRecorder (где chi оборачивает в basicWriter) -> Flusher доступен
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	recReq := httptest.NewRequest(http.MethodGet, "/api/v1/events/stream", nil).WithContext(ctx)
	recReq.Header.Set("X-Test-Auth", "1")
	rec := httptest.NewRecorder()
	chain.ServeHTTP(rec, recReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on SSE via ResponseRecorder, got %d body=%q", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "event: connected") || !strings.Contains(rec.Body.String(), AppVersion) {
		t.Fatalf("expected connected SSE event with version %s, got %q", AppVersion, rec.Body.String())
	}

	// 3. Реальный HTTP/1.1 поток через httptest.NewServer + доставка живого события
	srv := httptest.NewServer(chain)
	defer srv.Close()

	streamCtx, streamCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer streamCancel()
	req, err := http.NewRequestWithContext(streamCtx, http.MethodGet, srv.URL+"/api/v1/events/stream", nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("X-Test-Auth", "1")

	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatalf("SSE GET failed: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("expected 200 SSE status, got %d body=%q", resp.StatusCode, string(body))
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Fatalf("expected text/event-stream Content-Type, got %q", ct)
	}

	reader := bufio.NewReader(resp.Body)
	line1, err := reader.ReadString('\n')
	if err != nil || !strings.Contains(line1, "event: connected") {
		t.Fatalf("expected 'event: connected', got %q (err=%v)", line1, err)
	}
	line2, err := reader.ReadString('\n')
	if err != nil || !strings.Contains(line2, AppVersion) {
		t.Fatalf("expected connected payload with %q, got %q (err=%v)", AppVersion, line2, err)
	}
	_, _ = reader.ReadString('\n') // blank separator line

	bus.Publish("test.sse.ping", map[string]string{"ok": "true"})

	evLine, err := reader.ReadString('\n')
	if err != nil || !strings.Contains(evLine, "event: system") {
		t.Fatalf("expected 'event: system', got %q (err=%v)", evLine, err)
	}
	dataLine, err := reader.ReadString('\n')
	if err != nil || !strings.Contains(dataLine, "test.sse.ping") {
		t.Fatalf("expected live payload with test.sse.ping, got %q (err=%v)", dataLine, err)
	}
	streamCancel()

	for _, entry := range hub.Recent(20) {
		if entry.Level == "ERROR" {
			t.Fatalf("unexpected ERROR log during SSE streaming: %+v", entry)
		}
	}
}

func TestRepository404LoggedAtDebugAndTokenExists409(t *testing.T) {
	hub := support.NewLogHub(slog.LevelDebug, 50)
	base := slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: hub.LevelVar()})
	logger := slog.New(support.NewTeeHandler(base, hub))

	mux := http.NewServeMux()
	mux.HandleFunc("/repository/go-proxy/github.com/@v/v1.0.0.info", func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "артефакт не найден", http.StatusNotFound)
	})
	mux.HandleFunc("/api/v1/repositories/missing", func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "не найден", http.StatusNotFound)
	})

	h := requestLoggingMiddleware(logger)(mux)

	rec1 := httptest.NewRecorder()
	h.ServeHTTP(rec1, httptest.NewRequest(http.MethodGet, "/repository/go-proxy/github.com/@v/v1.0.0.info", nil))
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, httptest.NewRequest(http.MethodDelete, "/repository/go-proxy/github.com/@v/v1.0.0.info", nil))
	rec3 := httptest.NewRecorder()
	h.ServeHTTP(rec3, httptest.NewRequest(http.MethodGet, "/api/v1/repositories/missing", nil))

	entries := hub.Recent(10)
	if len(entries) != 3 {
		t.Fatalf("expected 3 log entries, got %d: %+v", len(entries), entries)
	}
	if entries[0].Level != "DEBUG" {
		t.Errorf("expected GET /repository/* 404 at DEBUG, got %s", entries[0].Level)
	}
	if entries[1].Level != "WARN" {
		t.Errorf("expected DELETE /repository/* 404 at WARN, got %s", entries[1].Level)
	}
	if entries[2].Level != "WARN" {
		t.Errorf("expected GET /api/v1/* 404 at WARN, got %s", entries[2].Level)
	}

	// Verify mapDomainErr(ErrTokenExists) -> 409 Conflict
	mapped := mapDomainErr(security.ErrTokenExists)
	type statusErr interface{ GetStatus() int }
	se, ok := mapped.(statusErr)
	if !ok || se.GetStatus() != http.StatusConflict {
		t.Fatalf("expected 409 Conflict for ErrTokenExists, got %v", mapped)
	}
}
