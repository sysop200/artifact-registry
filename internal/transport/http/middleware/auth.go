package middleware

import (
	"context"
	"net/http"
	"strings"

	"artifact-registry/internal/domain"
	"artifact-registry/internal/security/auth"
)

type contextKey string

const actorContextKey contextKey = "authenticated_actor"

// IdentityProvider описывает контракт получения субъекта из хранилища.
type IdentityProvider interface {
	GetUserByUsername(ctx context.Context, username string) (*domain.User, error)
	GetActorByTokenHash(ctx context.Context, tokenHash string) (*domain.Actor, error)
}

// AuthMiddleware извлекает учетные данные из заголовка Authorization и помещает Actor в контекст.
func AuthMiddleware(provider IdentityProvider) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			authHeader := r.Header.Get("Authorization")

			// 1. Если заголовок отсутствует — назначаем анонимного субъекта
			if authHeader == "" {
				anon := &domain.Actor{
					Username:    "anonymous",
					Role:        domain.RoleAnonymous,
					IsAnonymous: true,
				}
				ctx := context.WithValue(r.Context(), actorContextKey, anon)
				next.ServeHTTP(w, r.WithContext(ctx))
				return
			}

			// 2. Проверка Bearer Token (PAT)
			if strings.HasPrefix(authHeader, "Bearer ") {
				rawToken := strings.TrimSpace(strings.TrimPrefix(authHeader, "Bearer "))
				tokenHash := auth.HashToken(rawToken)

				actor, err := provider.GetActorByTokenHash(r.Context(), tokenHash)
				if err != nil {
					http.Error(w, "invalid or expired bearer token", http.StatusUnauthorized)
					return
				}

				ctx := context.WithValue(r.Context(), actorContextKey, actor)
				next.ServeHTTP(w, r.WithContext(ctx))
				return
			}

			// 3. Проверка HTTP Basic Auth (для CLI пакетных менеджеров и входа)
			username, password, ok := r.BasicAuth()
			if ok {
				// Если в качестве пароля передан PAT (начинается с "art_")
				if strings.HasPrefix(password, "art_") {
					tokenHash := auth.HashToken(password)
					actor, err := provider.GetActorByTokenHash(r.Context(), tokenHash)
					if err != nil {
						http.Error(w, "invalid personal access token", http.StatusUnauthorized)
						return
					}
					ctx := context.WithValue(r.Context(), actorContextKey, actor)
					next.ServeHTTP(w, r.WithContext(ctx))
					return
				}

				user, err := provider.GetUserByUsername(r.Context(), username)
				if err != nil || !user.IsActive {
					http.Error(w, "invalid credentials", http.StatusUnauthorized)
					return
				}

				valid, err := auth.VerifyPassword(password, user.PasswordHash)
				if err != nil || !valid {
					http.Error(w, "invalid credentials", http.StatusUnauthorized)
					return
				}

				actor := &domain.Actor{
					UserID:             &user.ID,
					Username:           user.Username,
					Role:               user.Role,
					MustChangePassword: user.MustChangePassword,
					IsAnonymous:        false,
				}
				ctx := context.WithValue(r.Context(), actorContextKey, actor)
				next.ServeHTTP(w, r.WithContext(ctx))
				return
			}

			http.Error(w, "unsupported authorization scheme", http.StatusUnauthorized)
		})
	}
}

// GetActor извлекает текущего субъекта из контекста запроса.
func GetActor(ctx context.Context) *domain.Actor {
	if actor, ok := ctx.Value(actorContextKey).(*domain.Actor); ok {
		return actor
	}
	return &domain.Actor{
		Username:    "anonymous",
		Role:        domain.RoleAnonymous,
		IsAnonymous: true,
	}
}

// WithActor помещает информацию об аутентифицированном субъекте в контекст запроса.
func WithActor(ctx context.Context, actor *domain.Actor) context.Context {
	return context.WithValue(ctx, actorContextKey, actor)
}
