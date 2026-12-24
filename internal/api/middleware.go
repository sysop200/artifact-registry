package api

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"artifact-registry/internal/config"
	"artifact-registry/internal/database"
	"artifact-registry/internal/security"

	"github.com/go-chi/chi/v5/middleware"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

type dbPoolCollector struct {
	db              *database.DB
	acquiredDesc    *prometheus.Desc
	idleDesc        *prometheus.Desc
	totalDesc       *prometheus.Desc
	maxDesc         *prometheus.Desc
	acquireCount    *prometheus.Desc
	emptyAcquire    *prometheus.Desc
	acquireDuration *prometheus.Desc
}

func (c *dbPoolCollector) Describe(ch chan<- *prometheus.Desc) {
	ch <- c.acquiredDesc
	ch <- c.idleDesc
	ch <- c.totalDesc
	ch <- c.maxDesc
	ch <- c.acquireCount
	ch <- c.emptyAcquire
	ch <- c.acquireDuration
}

func (c *dbPoolCollector) Collect(ch chan<- prometheus.Metric) {
	if c.db == nil || c.db.Pool == nil {
		return
	}
	st := c.db.Pool.Stat()
	ch <- prometheus.MustNewConstMetric(c.acquiredDesc, prometheus.GaugeValue, float64(st.AcquiredConns()))
	ch <- prometheus.MustNewConstMetric(c.idleDesc, prometheus.GaugeValue, float64(st.IdleConns()))
	ch <- prometheus.MustNewConstMetric(c.totalDesc, prometheus.GaugeValue, float64(st.TotalConns()))
	ch <- prometheus.MustNewConstMetric(c.maxDesc, prometheus.GaugeValue, float64(st.MaxConns()))
	ch <- prometheus.MustNewConstMetric(c.acquireCount, prometheus.CounterValue, float64(st.AcquireCount()))
	ch <- prometheus.MustNewConstMetric(c.emptyAcquire, prometheus.CounterValue, float64(st.EmptyAcquireCount()))
	ch <- prometheus.MustNewConstMetric(c.acquireDuration, prometheus.CounterValue, st.AcquireDuration().Seconds())
}

func registerDBPoolMetrics(db *database.DB) {
	if db == nil || db.Pool == nil {
		return
	}
	col := &dbPoolCollector{
		db:              db,
		acquiredDesc:    prometheus.NewDesc("artifact_registry_db_pool_acquired_conns", "Число занятых соединений пула PostgreSQL", nil, nil),
		idleDesc:        prometheus.NewDesc("artifact_registry_db_pool_idle_conns", "Число свободных соединений пула PostgreSQL", nil, nil),
		totalDesc:       prometheus.NewDesc("artifact_registry_db_pool_total_conns", "Общее число открытых соединений пула PostgreSQL", nil, nil),
		maxDesc:         prometheus.NewDesc("artifact_registry_db_pool_max_conns", "Максимальный размер пула PostgreSQL", nil, nil),
		acquireCount:    prometheus.NewDesc("artifact_registry_db_pool_acquire_total", "Общее число захватов соединения из пула PostgreSQL", nil, nil),
		emptyAcquire:    prometheus.NewDesc("artifact_registry_db_pool_empty_acquire_total", "Число захватов с ожиданием свободного соединения PostgreSQL", nil, nil),
		acquireDuration: prometheus.NewDesc("artifact_registry_db_pool_acquire_duration_seconds_total", "Суммарное время ожидания соединения из пула PostgreSQL", nil, nil),
	}
	_ = prometheus.Register(col)
}

type ctxKey string

const (
	ctxPrincipalKey    ctxKey = "ar_principal"
	ctxAuthTypeKey     ctxKey = "ar_auth_type"
	ctxTrustedProxyKey ctxKey = "ar_trusted_proxy"
	ctxPeerAddrKey     ctxKey = "ar_peer_addr"
	csrfCookieName            = "AR_CSRF"
	csrfHeaderName            = "X-CSRF-Token"
)

var (
	httpRequestsTotal = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "artifact_registry_http_requests_total",
		Help: "Общее количество HTTP-запросов",
	}, []string{"method", "status"})

	httpRequestDuration = promauto.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "artifact_registry_http_request_duration_seconds",
		Help:    "Длительность HTTP-запросов в секундах",
		Buckets: prometheus.DefBuckets,
	}, []string{"method"})
)

func PrincipalFromContext(ctx context.Context) *security.Principal {
	p, _ := ctx.Value(ctxPrincipalKey).(*security.Principal)
	return p
}

func authTypeFromContext(ctx context.Context) string {
	v, _ := ctx.Value(ctxAuthTypeKey).(string)
	return v
}

func parseTrustedProxies(raw []string) []netip.Prefix {
	var out []netip.Prefix
	for _, item := range raw {
		s := strings.TrimSpace(item)
		if s == "" {
			continue
		}
		if p, err := netip.ParsePrefix(s); err == nil {
			out = append(out, p)
			continue
		}
		if addr, err := netip.ParseAddr(s); err == nil {
			out = append(out, netip.PrefixFrom(addr.Unmap(), addr.Unmap().BitLen()))
		}
	}
	return out
}

func isTrustedProxyAddr(remoteAddr string, trusted []netip.Prefix) bool {
	if len(trusted) == 0 {
		return false
	}
	host := remoteAddr
	if h, _, err := net.SplitHostPort(remoteAddr); err == nil {
		host = h
	}
	addr, err := netip.ParseAddr(strings.Trim(strings.TrimSpace(host), "[]"))
	if err != nil {
		return false
	}
	addr = addr.Unmap()
	for _, p := range trusted {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

func trustedRealIPMiddleware(trusted []netip.Prefix) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx := context.WithValue(r.Context(), ctxPeerAddrKey, r.RemoteAddr)
			if !isTrustedProxyAddr(r.RemoteAddr, trusted) {
				next.ServeHTTP(w, r.WithContext(ctx))
				return
			}
			resolved := ""
			xffHeader := r.Header.Get("X-Forwarded-For")
			if xffHeader != "" {
				parts := strings.Split(xffHeader, ",")
				// Идём справа налево, пропуская доверенные прокси; если вся цепочка состоит из доверенных прокси,
				// не переписываем RemoteAddr, чтобы клиент не смог подменить адрес крайним левым элементом.
				for i := len(parts) - 1; i >= 0; i-- {
					ip := cleanIPString(parts[i])
					if ip == "" {
						continue
					}
					if addr, err := netip.ParseAddr(ip); err == nil {
						isProxy := false
						for _, p := range trusted {
							if p.Contains(addr.Unmap()) {
								isProxy = true
								break
							}
						}
						if isProxy {
							continue
						}
					}
					resolved = ip
					break
				}
			} else {
				resolved = cleanIPString(r.Header.Get("X-Real-IP"))
			}
			if resolved != "" {
				if _, port, err := net.SplitHostPort(r.RemoteAddr); err == nil && port != "" {
					r.RemoteAddr = net.JoinHostPort(resolved, port)
				} else {
					r.RemoteAddr = resolved
				}
			}
			ctx = context.WithValue(ctx, ctxTrustedProxyKey, true)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

func securityHeadersMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "strict-origin-when-cross-origin")
		trustedProxy, _ := r.Context().Value(ctxTrustedProxyKey).(bool)
		if r.TLS != nil || (trustedProxy && strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")) {
			w.Header().Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
		}
		w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data: blob:; style-src 'self' 'unsafe-inline'; script-src 'self'; connect-src 'self'; frame-ancestors 'none'")
		next.ServeHTTP(w, r)
	})
}

func corsMiddleware(cfg config.CORSConfig) func(http.Handler) http.Handler {
	allowedOrigins := make(map[string]bool, len(cfg.AllowedOrigins))
	allowAll := false
	for _, o := range cfg.AllowedOrigins {
		if o == "*" {
			allowAll = true
		}
		allowedOrigins[o] = true
	}
	methods := strings.Join(cfg.AllowedMethods, ", ")
	headers := strings.Join(cfg.AllowedHeaders, ", ")

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !cfg.Enabled {
				next.ServeHTTP(w, r)
				return
			}
			origin := r.Header.Get("Origin")
			if origin != "" {
				if allowedOrigins[origin] && origin != "*" {
					w.Header().Set("Access-Control-Allow-Origin", origin)
					w.Header().Set("Vary", "Origin")
					if cfg.AllowCredentials {
						w.Header().Set("Access-Control-Allow-Credentials", "true")
					}
				} else if allowAll && !cfg.AllowCredentials {
					w.Header().Set("Access-Control-Allow-Origin", "*")
				}
				if w.Header().Get("Access-Control-Allow-Origin") != "" {
					if methods != "" {
						w.Header().Set("Access-Control-Allow-Methods", methods)
					}
					if headers != "" {
						w.Header().Set("Access-Control-Allow-Headers", headers)
					}
				}
			}
			if r.Method == http.MethodOptions {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func metricsMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		ww := middleware.NewWrapResponseWriter(w, r.ProtoMajor)
		next.ServeHTTP(ww, r)
		status := ww.Status()
		if status == 0 {
			status = http.StatusOK
		}
		httpRequestsTotal.WithLabelValues(r.Method, strconv.Itoa(status)).Inc()
		httpRequestDuration.WithLabelValues(r.Method).Observe(time.Since(start).Seconds())
	})
}

const maxLoggedErrorBodyBytes = 512

type errorCaptureWriter struct {
	middleware.WrapResponseWriter
	errBuf bytes.Buffer
}

func (rw *errorCaptureWriter) Write(p []byte) (int, error) {
	n, err := rw.WrapResponseWriter.Write(p)
	status := rw.Status()
	if status == 0 {
		status = http.StatusOK
	}
	if status >= 400 && rw.errBuf.Len() < maxLoggedErrorBodyBytes && n > 0 {
		rem := maxLoggedErrorBodyBytes - rw.errBuf.Len()
		chunk := p[:n]
		if len(chunk) > rem {
			chunk = chunk[:rem]
		}
		_, _ = rw.errBuf.Write(chunk)
	}
	return n, err
}

func (rw *errorCaptureWriter) Flush() {
	if f, ok := rw.WrapResponseWriter.(http.Flusher); ok {
		f.Flush()
		return
	}
	_ = http.NewResponseController(rw.WrapResponseWriter).Flush()
}

// bodyReadTimeoutMiddleware ограничивает время чтения тела запроса для защиты от slowloris-атак:
// control-plane API получает apiTimeout (30s), а потоковые загрузки артефактов — uploadTimeout (15m).
// Потоки скачивания и SSE не ограничиваются WriteTimeout, чтобы не обрывать длительные передачи.
func bodyReadTimeoutMiddleware(apiTimeout, uploadTimeout time.Duration) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/v1/events/stream" {
				next.ServeHTTP(w, r)
				return
			}
			var timeout time.Duration
			switch r.Method {
			case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
				if strings.HasPrefix(r.URL.Path, "/repository/") ||
					strings.HasPrefix(r.URL.Path, "/v2") ||
					r.URL.Path == "/api/v1/components" {
					timeout = uploadTimeout
				} else {
					timeout = apiTimeout
				}
			}
			if timeout > 0 {
				rc := http.NewResponseController(w)
				if err := rc.SetReadDeadline(time.Now().Add(timeout)); err == nil {
					defer func() { _ = rc.SetReadDeadline(time.Time{}) }()
				}
			}
			next.ServeHTTP(w, r)
		})
	}
}

func slogRecovererMiddleware(logger *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer func() {
				if rec := recover(); rec != nil {
					if rec == http.ErrAbortHandler {
						panic(rec)
					}
					if logger != nil {
						logger.Error("http handler panic recovered",
							"method", r.Method,
							"path", r.URL.Path,
							"client_ip", clientIP(r),
							"request_id", middleware.GetReqID(r.Context()),
							"panic", fmt.Sprint(rec),
							"stack", string(debug.Stack()),
						)
					}
					http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
				}
			}()
			next.ServeHTTP(w, r)
		})
	}
}

func requestLoggingMiddleware(logger *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if logger == nil {
				next.ServeHTTP(w, r)
				return
			}
			start := time.Now()
			rw := &errorCaptureWriter{WrapResponseWriter: middleware.NewWrapResponseWriter(w, r.ProtoMajor)}
			next.ServeHTTP(rw, r)

			status := rw.Status()
			if status == 0 {
				status = http.StatusOK
			}

			// Избегаем рекурсивного логирования самого опроса системных логов и шума от проб при 2xx/3xx
			if status < 400 {
				switch r.URL.Path {
				case "/api/v1/system/logs", "/api/v1/events/stream", "/healthz", "/readyz", "/metrics":
					return
				}
			}

			user := "anonymous"
			if p := PrincipalFromContext(r.Context()); p != nil && p.Username != "" {
				user = p.Username
			}

			attrs := []any{
				"method", r.Method,
				"path", r.URL.Path,
				"status", status,
				"duration_ms", time.Since(start).Milliseconds(),
				"bytes", rw.BytesWritten(),
				"client_ip", clientIP(r),
				"user", user,
			}
			if reqID := middleware.GetReqID(r.Context()); reqID != "" {
				attrs = append(attrs, "request_id", reqID)
			}
			if r.URL.RawQuery != "" {
				attrs = append(attrs, "query", r.URL.RawQuery)
			}
			if status >= 400 {
				ct := strings.ToLower(rw.Header().Get("Content-Type"))
				if ct == "" || strings.Contains(ct, "text/") || strings.Contains(ct, "json") || strings.Contains(ct, "xml") {
					snippet := strings.TrimSpace(rw.errBuf.String())
					snippet = strings.Join(strings.Fields(snippet), " ")
					if snippet != "" {
						attrs = append(attrs, "error", snippet)
					}
				}
			}

			switch {
			case status >= 500:
				logger.Error("http request failed", attrs...)
			case status == http.StatusNotFound &&
				(r.Method == http.MethodGet || r.Method == http.MethodHead) &&
				strings.HasPrefix(r.URL.Path, "/repository/"):
				// Штатные 404 от протокольных клиентов (поиск родительских модулей go get, preflight cargo publish и т.п.)
				logger.Debug("http request not found", attrs...)
			case status >= 400:
				logger.Warn("http request error", attrs...)
			default:
				logger.Debug("http request", attrs...)
			}
		})
	}
}

func authMiddleware(sec *security.Service, cfg config.SecurityConfig) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx := security.WithClientIP(r.Context(), clientIP(r))
			var (
				principal *security.Principal
				authType  string
			)

			// 1. Authorization header (Bearer PAT, Basic Auth или прямой PAT токен для Cargo)
			if authHeader := r.Header.Get("Authorization"); authHeader != "" {
				reqIP := clientIP(r)
				if strings.HasPrefix(authHeader, "ar_pat_") {
					tok := strings.TrimSpace(authHeader)
					if rlErr := sec.CheckFailureLockout(reqIP, "pat:raw"); rlErr != nil {
						security.WriteRateLimitedHTTP(w, rlErr.Error())
						return
					}
					if p, err := sec.AuthenticatePAT(ctx, tok); err == nil {
						sec.RecordAuthResult(reqIP, "pat:raw", true)
						principal = p
						authType = "bearer"
					} else {
						sec.RecordAuthResult(reqIP, "pat:raw", false)
						sec.RecordAudit(ctx, "", reqIP, "security", "auth.pat.failed", "raw", "failure", map[string]any{"reason": err.Error()})
					}
				} else if strings.HasPrefix(authHeader, "Bearer ") {
					tok := strings.TrimSpace(strings.TrimPrefix(authHeader, "Bearer "))
					if tok != "" {
						if rlErr := sec.CheckFailureLockout(reqIP, "pat:bearer"); rlErr != nil {
							security.WriteRateLimitedHTTP(w, rlErr.Error())
							return
						}
						if p, err := sec.AuthenticatePAT(ctx, tok); err == nil {
							sec.RecordAuthResult(reqIP, "pat:bearer", true)
							principal = p
							authType = "bearer"
						} else {
							sec.RecordAuthResult(reqIP, "pat:bearer", false)
							sec.RecordAudit(ctx, "", reqIP, "security", "auth.pat.failed", "bearer", "failure", map[string]any{"reason": err.Error()})
						}
					}
				} else if strings.HasPrefix(authHeader, "Basic ") {
					raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(strings.TrimPrefix(authHeader, "Basic ")))
					if err == nil {
						if user, pass, ok := strings.Cut(string(raw), ":"); ok {
							if strings.HasPrefix(pass, "ar_pat_") {
								patKey := "pat:" + user
								if rlErr := sec.CheckFailureLockout(reqIP, patKey); rlErr != nil {
									security.WriteRateLimitedHTTP(w, rlErr.Error())
									return
								}
								if p, err := sec.AuthenticatePAT(ctx, pass); err == nil {
									sec.RecordAuthResult(reqIP, patKey, true)
									principal = p
									authType = "basic"
								} else {
									sec.RecordAuthResult(reqIP, patKey, false)
									sec.RecordAudit(ctx, user, reqIP, "security", "auth.pat.failed", "basic", "failure", map[string]any{"reason": err.Error()})
								}
							} else {
								if rlErr := sec.CheckFailureLockout(reqIP, user); rlErr != nil {
									security.WriteRateLimitedHTTP(w, rlErr.Error())
									return
								}
								if p, err := sec.Authenticate(ctx, user, pass); err == nil {
									sec.RecordAuthResult(reqIP, user, true)
									principal = p
									authType = "basic"
								} else {
									sec.RecordAuthResult(reqIP, user, false)
								}
							}
						}
					}
				}
			}

			// 1.5. NuGet API Key (X-NuGet-ApiKey -> PAT/User Token)
			if principal == nil {
				if apiKey := strings.TrimSpace(r.Header.Get("X-NuGet-ApiKey")); apiKey != "" {
					reqIP := clientIP(r)
					if rlErr := sec.CheckFailureLockout(reqIP, "pat:nuget"); rlErr != nil {
						security.WriteRateLimitedHTTP(w, rlErr.Error())
						return
					}
					if p, err := sec.AuthenticatePAT(ctx, apiKey); err == nil {
						sec.RecordAuthResult(reqIP, "pat:nuget", true)
						principal = p
						authType = "nuget_apikey"
					} else {
						sec.RecordAuthResult(reqIP, "pat:nuget", false)
						sec.RecordAudit(ctx, "", reqIP, "security", "auth.pat.failed", "nuget_apikey", "failure", map[string]any{"reason": err.Error()})
					}
				}
			}

			// 2. JWT Session Cookie
			if principal == nil {
				if cookie, err := r.Cookie(cfg.CookieName); err == nil && cookie.Value != "" {
					if p, err := sec.VerifySessionJWT(ctx, cookie.Value); err == nil {
						principal = p
						authType = "cookie"
					}
				}
			}

			// 3. Anonymous fallback (если включён в настройках)
			if principal == nil {
				if anon, err := sec.AnonymousPrincipal(ctx); err == nil && anon != nil {
					principal = anon
					authType = "anonymous"
				}
			}

			if principal != nil {
				ctx = context.WithValue(ctx, ctxPrincipalKey, principal)
				ctx = context.WithValue(ctx, ctxAuthTypeKey, authType)
			}
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

func csrfMiddleware(cfg config.SecurityConfig) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !cfg.CSRFEnabled {
				next.ServeHTTP(w, r)
				return
			}
			// Безопасные методы не требуют CSRF-токена
			if r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodOptions {
				next.ServeHTTP(w, r)
				return
			}
			// Защита Sec-Fetch-Site от кросс-сайтовых POST/PUT/DELETE из браузера
			if sfs := r.Header.Get("Sec-Fetch-Site"); sfs != "" && sfs != "same-origin" && sfs != "same-site" && sfs != "none" {
				http.Error(w, "CSRF: cross-site request blocked", http.StatusForbidden)
				return
			}
			// Проверяем double-submit CSRF только для cookie-сессий (Basic/PAT клиенты защищены по своей природе)
			if authTypeFromContext(r.Context()) == "cookie" {
				cookie, err := r.Cookie(csrfCookieName)
				header := r.Header.Get(csrfHeaderName)
				if err != nil || cookie.Value == "" || header == "" || cookie.Value != header {
					http.Error(w, "CSRF: invalid or missing X-CSRF-Token", http.StatusForbidden)
					return
				}
			}
			next.ServeHTTP(w, r)
		})
	}
}

func generateCSRFToken() string {
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func peerIP(r *http.Request) string {
	raw, _ := r.Context().Value(ctxPeerAddrKey).(string)
	if raw == "" {
		raw = r.RemoteAddr
	}
	host, _, err := net.SplitHostPort(raw)
	if err != nil {
		return cleanIPString(raw)
	}
	return cleanIPString(host)
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return cleanIPString(r.RemoteAddr)
	}
	return cleanIPString(host)
}

func cleanIPString(raw string) string {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "[")
	s = strings.TrimSuffix(s, "]")
	if parsed := net.ParseIP(s); parsed != nil {
		return parsed.String()
	}
	return ""
}
