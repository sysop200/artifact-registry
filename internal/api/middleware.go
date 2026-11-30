package api

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"artifact-registry/internal/config"
	"artifact-registry/internal/security"

	"github.com/go-chi/chi/v5/middleware"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

type ctxKey string

const (
	ctxPrincipalKey ctxKey = "ar_principal"
	ctxAuthTypeKey  ctxKey = "ar_auth_type"
	csrfCookieName         = "AR_CSRF"
	csrfHeaderName         = "X-CSRF-Token"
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

func securityHeadersMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "strict-origin-when-cross-origin")
		if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
			w.Header().Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
		}
		if !strings.HasPrefix(r.URL.Path, "/api/docs") {
			w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data: blob:; style-src 'self' 'unsafe-inline'; script-src 'self'; connect-src 'self'; frame-ancestors 'none'")
		}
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
			if origin != "" && (allowAll || allowedOrigins[origin]) {
				w.Header().Set("Access-Control-Allow-Origin", origin)
				w.Header().Set("Vary", "Origin")
				if cfg.AllowCredentials {
					w.Header().Set("Access-Control-Allow-Credentials", "true")
				}
				if methods != "" {
					w.Header().Set("Access-Control-Allow-Methods", methods)
				}
				if headers != "" {
					w.Header().Set("Access-Control-Allow-Headers", headers)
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

func authMiddleware(sec *security.Service, cfg config.SecurityConfig) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx := security.WithClientIP(r.Context(), clientIP(r))
			var (
				principal *security.Principal
				authType  string
			)

			// 1. Authorization header (Bearer PAT или Basic Auth)
			if authHeader := r.Header.Get("Authorization"); authHeader != "" {
				if strings.HasPrefix(authHeader, "Bearer ") {
					tok := strings.TrimSpace(strings.TrimPrefix(authHeader, "Bearer "))
					if p, err := sec.AuthenticatePAT(ctx, tok); err == nil {
						principal = p
						authType = "bearer"
					}
				} else if strings.HasPrefix(authHeader, "Basic ") {
					raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(strings.TrimPrefix(authHeader, "Basic ")))
					if err == nil {
						if user, pass, ok := strings.Cut(string(raw), ":"); ok {
							if p, err := sec.Authenticate(ctx, user, pass); err == nil {
								principal = p
								authType = "basic"
							}
						}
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

func clientIP(r *http.Request) string {
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		first, _, _ := strings.Cut(xff, ",")
		if ip := cleanIPString(first); ip != "" {
			return ip
		}
	}
	if xri := r.Header.Get("X-Real-IP"); xri != "" {
		if ip := cleanIPString(xri); ip != "" {
			return ip
		}
	}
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
