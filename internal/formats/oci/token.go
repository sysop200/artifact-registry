package oci

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"artifact-registry/internal/repository"
	"artifact-registry/internal/security"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
)

type accessEntry struct {
	Type    string   `json:"type"`
	Name    string   `json:"name"`
	Actions []string `json:"actions"`
}

type ociTokenClaims struct {
	Username  string        `json:"usr"`
	Anonymous bool          `json:"anon,omitempty"`
	Access    []accessEntry `json:"access"`
	jwt.RegisteredClaims
}

func (h *Handler) tokenSecret() []byte {
	return h.rt.Sec.SecretBox().DeriveJWTSecret("artifact-registry-oci-bearer-v1")
}

// HandleToken обслуживает GET/POST /v2/token (обмен Basic Auth / PAT / Anonymous на scoped Bearer JWT).
func (h *Handler) HandleToken(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	principal, err := h.authenticateBasicOrPAT(ctx, r)
	if err != nil {
		if errors.Is(err, security.ErrRateLimited) {
			security.WriteRateLimitedHTTP(w, err.Error())
			return
		}
		writeOCIError(w, http.StatusUnauthorized, "UNAUTHORIZED", "неверные учётные данные")
		return
	}
	if principal == nil {
		// Если анонимный доступ включён — выдаём анонимный токен (с проверкой RBAC на каждый scope)
		if anon, _ := h.rt.Sec.AnonymousPrincipal(ctx); anon != nil {
			principal = anon
		} else {
			writeOCIError(w, http.StatusUnauthorized, "UNAUTHORIZED", "требуется аутентификация")
			return
		}
	}

	_ = r.ParseForm()
	rawScopes := r.URL.Query()["scope"]
	if len(rawScopes) == 0 && r.Form.Has("scope") {
		rawScopes = r.Form["scope"]
	}

	var granted []accessEntry
	for _, sc := range rawScopes {
		for _, item := range strings.Fields(sc) {
			parts := strings.Split(item, ":")
			if len(parts) < 3 {
				continue
			}
			typ := parts[0]
			name := parts[1]
			reqActions := strings.Split(parts[2], ",")

			if typ == "registry" && name == "catalog" {
				if !principal.Anonymous {
					granted = append(granted, accessEntry{Type: typ, Name: name, Actions: []string{"*"}})
				}
				continue
			}

			if typ == "repository" {
				repoName, _ := h.splitRepoAndImage(name)
				if repoName == "" {
					continue
				}
				allowedActions := h.filterAllowedOCIActions(principal, repoName, reqActions)
				if len(allowedActions) > 0 {
					granted = append(granted, accessEntry{
						Type:    typ,
						Name:    name,
						Actions: allowedActions,
					})
				}
			}
		}
	}

	now := time.Now().UTC()
	ttl := 15 * time.Minute
	claims := ociTokenClaims{
		Username:  principal.Username,
		Anonymous: principal.Anonymous,
		Access:    granted,
		RegisteredClaims: jwt.RegisteredClaims{
			ID:        uuid.NewString(),
			Subject:   principal.UserID,
			Issuer:    "artifact-registry",
			Audience:  jwt.ClaimStrings{"artifact-registry"},
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(now.Add(ttl)),
		},
	}

	tok := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	signed, err := tok.SignedString(h.tokenSecret())
	if err != nil {
		writeOCIError(w, http.StatusInternalServerError, "UNKNOWN", "failed to sign token")
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"token":        signed,
		"access_token": signed,
		"expires_in":   int(ttl.Seconds()),
		"issued_at":    now.Format(time.RFC3339),
	})
}

func (h *Handler) filterAllowedOCIActions(p *security.Principal, repoName string, reqActions []string) []string {
	var out []string
	for _, act := range reqActions {
		act = strings.TrimSpace(act)
		switch act {
		case "pull":
			if p.HasPermission(fmt.Sprintf("ar:repository-view:oci:%s:read", repoName)) {
				out = append(out, "pull")
			}
		case "push":
			if p.HasPermission(fmt.Sprintf("ar:repository-view:oci:%s:add", repoName)) {
				out = append(out, "push")
			}
		case "delete":
			if p.HasPermission(fmt.Sprintf("ar:repository-view:oci:%s:delete", repoName)) {
				out = append(out, "delete")
			}
		case "*":
			if p.HasPermission(fmt.Sprintf("ar:repository-view:oci:%s:read", repoName)) {
				out = append(out, "pull")
			}
			if p.HasPermission(fmt.Sprintf("ar:repository-view:oci:%s:add", repoName)) {
				out = append(out, "push")
			}
			if p.HasPermission(fmt.Sprintf("ar:repository-view:oci:%s:delete", repoName)) {
				out = append(out, "delete")
			}
		}
	}
	return out
}

func (h *Handler) authenticateBasicOrPAT(ctx context.Context, r *http.Request) (*security.Principal, error) {
	auth := r.Header.Get("Authorization")
	if auth == "" {
		return nil, nil
	}
	if strings.HasPrefix(auth, "Basic ") {
		raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(strings.TrimPrefix(auth, "Basic ")))
		if err != nil {
			return nil, security.ErrInvalidCredentials
		}
		user, pass, ok := strings.Cut(string(raw), ":")
		if !ok {
			return nil, security.ErrInvalidCredentials
		}
		ip := security.ClientIPFromContext(ctx)
		if strings.HasPrefix(pass, "ar_pat_") {
			patKey := "pat:" + user
			if rlErr := h.rt.Sec.CheckFailureLockout(ip, patKey); rlErr != nil {
				return nil, rlErr
			}
			p, patErr := h.rt.Sec.AuthenticatePAT(ctx, pass)
			h.rt.Sec.RecordAuthResult(ip, patKey, patErr == nil)
			if patErr != nil {
				h.rt.Sec.RecordAudit(ctx, user, ip, "security", "auth.pat.failed", "oci_basic", "failure", map[string]any{"reason": patErr.Error()})
			}
			return p, patErr
		}
		if rlErr := h.rt.Sec.CheckLoginRateLimit(ip, user); rlErr != nil {
			return nil, rlErr
		}
		p, err := h.rt.Sec.Authenticate(ctx, user, pass)
		h.rt.Sec.RecordAuthResult(ip, user, err == nil)
		return p, err
	}
	if strings.HasPrefix(auth, "Bearer ") {
		tok := strings.TrimSpace(strings.TrimPrefix(auth, "Bearer "))
		if strings.HasPrefix(tok, "ar_pat_") {
			ip := security.ClientIPFromContext(ctx)
			if rlErr := h.rt.Sec.CheckFailureLockout(ip, "pat:bearer"); rlErr != nil {
				return nil, rlErr
			}
			p, err := h.rt.Sec.AuthenticatePAT(ctx, tok)
			h.rt.Sec.RecordAuthResult(ip, "pat:bearer", err == nil)
			if err != nil {
				h.rt.Sec.RecordAudit(ctx, "", ip, "security", "auth.pat.failed", "oci_bearer", "failure", map[string]any{"reason": err.Error()})
			}
			return p, err
		}
	}
	return nil, nil
}

type ociAuthResult struct {
	Username  string
	Anonymous bool
	Principal *security.Principal
	Access    []accessEntry
	FromJWT   bool
}

func (h *Handler) authenticateRequest(ctx context.Context, r *http.Request) (*ociAuthResult, error) {
	auth := r.Header.Get("Authorization")
	if strings.HasPrefix(auth, "Bearer ") {
		tok := strings.TrimSpace(strings.TrimPrefix(auth, "Bearer "))
		if strings.HasPrefix(tok, "ar_pat_") {
			ip := security.ClientIPFromContext(ctx)
			if rlErr := h.rt.Sec.CheckFailureLockout(ip, "pat:bearer"); rlErr != nil {
				return nil, rlErr
			}
			p, err := h.rt.Sec.AuthenticatePAT(ctx, tok)
			h.rt.Sec.RecordAuthResult(ip, "pat:bearer", err == nil)
			if err != nil {
				h.rt.Sec.RecordAudit(ctx, "", ip, "security", "auth.pat.failed", "oci_bearer", "failure", map[string]any{"reason": err.Error()})
				return nil, err
			}
			return &ociAuthResult{Username: p.Username, Principal: p}, nil
		}
		// Проверяем наш OCI Bearer JWT (строгий пиннинг HS256)
		var claims ociTokenClaims
		parsed, err := jwt.ParseWithClaims(tok, &claims, func(t *jwt.Token) (any, error) {
			if t.Method != jwt.SigningMethodHS256 {
				return nil, fmt.Errorf("unexpected alg")
			}
			return h.tokenSecret(), nil
		}, jwt.WithValidMethods([]string{"HS256"}))
		if err != nil || !parsed.Valid {
			return nil, security.ErrTokenRevoked
		}
		return &ociAuthResult{
			Username:  claims.Username,
			Anonymous: claims.Anonymous,
			Access:    claims.Access,
			FromJWT:   true,
		}, nil
	}
	if strings.HasPrefix(auth, "Basic ") {
		p, err := h.authenticateBasicOrPAT(ctx, r)
		if err != nil {
			return nil, err
		}
		if p != nil {
			return &ociAuthResult{Username: p.Username, Principal: p}, nil
		}
	}
	// Фоллбек на анонимного пользователя (если включён)
	if anon, _ := h.rt.Sec.AnonymousPrincipal(ctx); anon != nil {
		return &ociAuthResult{Username: anon.Username, Anonymous: true, Principal: anon}, nil
	}
	return nil, nil
}

func (a *ociAuthResult) hasRepoAccess(repoName, fullName, ociAction string) bool {
	if a == nil {
		return false
	}
	if a.FromJWT {
		for _, entry := range a.Access {
			if entry.Type == "repository" && (entry.Name == fullName || entry.Name == repoName) {
				for _, act := range entry.Actions {
					if act == ociAction || act == "*" {
						return true
					}
				}
			}
		}
		return false
	}
	if a.Principal == nil {
		return false
	}
	rbacAction := "read"
	switch ociAction {
	case "push":
		rbacAction = "add"
	case "delete":
		rbacAction = "delete"
	}
	return a.Principal.HasPermission(fmt.Sprintf("ar:repository-view:oci:%s:%s", repoName, rbacAction))
}

func (h *Handler) writeAuthChallenge(w http.ResponseWriter, r *http.Request, repo *repository.Repository, scope string) {
	w.Header().Set("Docker-Distribution-Api-Version", "registry/2.0")
	if repo != nil && repo.Config.OCI != nil && repo.Config.OCI.ForceBasicAuth {
		w.Header().Set("WWW-Authenticate", `Basic realm="Artifact Registry"`)
	} else {
		scheme := "http"
		if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
			scheme = "https"
		}
		realm := fmt.Sprintf("%s://%s/v2/token", scheme, r.Host)
		hdr := fmt.Sprintf(`Bearer realm="%s",service="artifact-registry"`, realm)
		if scope != "" {
			hdr += fmt.Sprintf(`,scope="%s"`, scope)
		}
		w.Header().Set("WWW-Authenticate", hdr)
	}
	writeOCIError(w, http.StatusUnauthorized, "UNAUTHORIZED", "authentication required")
}
