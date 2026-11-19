package httptransport

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"strings"

	"artifact-registry/internal/domain"
	"artifact-registry/internal/security/rbac"
	"artifact-registry/internal/transport/http/middleware"
)

const maxGroupNestingDepth = 8

// bufferedResponseWriter перехватывает ответ внутреннего обработчика участника группы,
// чтобы при статусе 404 продолжить поиск в следующем репозитории по приоритету.
type bufferedResponseWriter struct {
	header     http.Header
	body       bytes.Buffer
	statusCode int
}

func newBufferedResponseWriter() *bufferedResponseWriter {
	return &bufferedResponseWriter{
		header: make(http.Header),
	}
}

func (w *bufferedResponseWriter) Header() http.Header {
	return w.header
}

func (w *bufferedResponseWriter) WriteHeader(code int) {
	if w.statusCode == 0 {
		w.statusCode = code
	}
}

func (w *bufferedResponseWriter) Write(p []byte) (int, error) {
	if w.statusCode == 0 {
		w.statusCode = http.StatusOK
	}
	return w.body.Write(p)
}

func (w *bufferedResponseWriter) flushTo(dst http.ResponseWriter) {
	for k, vals := range w.header {
		for _, v := range vals {
			dst.Header().Add(k, v)
		}
	}
	code := w.statusCode
	if code == 0 {
		code = http.StatusOK
	}
	dst.WriteHeader(code)
	_, _ = dst.Write(w.body.Bytes()) // #nosec G705 -- Транслируется проверенный ответ внутреннего обработчика формата с его оригинальными заголовками Content-Type и CSP
}

// groupDispatcherMiddleware перехватывает запросы к виртуальным репозиториям (type=group)
// и выполняет последовательный поиск артефакта по участникам группы.
func (r *Router) groupDispatcherMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		repoKey, prefix, rest, ok := extractRepoFromURL(req.URL.Path)
		if !ok {
			next.ServeHTTP(w, req)
			return
		}

		repo, err := r.db.GetRepositoryByKey(req.Context(), repoKey)
		if err != nil || repo.Type != domain.RepoTypeGroup {
			next.ServeHTTP(w, req)
			return
		}

		// Прямая запись в виртуальный репозиторий запрещена
		if req.Method != http.MethodGet && req.Method != http.MethodHead {
			http.Error(w, "публикация напрямую в виртуальный group-репозиторий запрещена", http.StatusMethodNotAllowed)
			return
		}

		// Проверяем право чтения самой виртуальной группы
		actor := middleware.GetActor(req.Context())
		if err := r.enforcer.Authorize(actor, rbac.PermRead, repo); err != nil {
			handleSecurityError(w, err)
			return
		}

		members, err := r.resolveGroupLeafMembers(req.Context(), repo)
		if err != nil {
			http.Error(w, fmt.Sprintf("ошибка разрешения участников группы: %v", err), http.StatusInternalServerError)
			return
		}
		if len(members) == 0 {
			http.Error(w, "виртуальный репозиторий не содержит доступных участников", http.StatusNotFound)
			return
		}

		// Внутренний вызов выполняется с правами доверенного системного чтения после авторизации на уровне группы
		privilegedActor := &domain.Actor{
			UserID:      actor.UserID,
			Username:    actor.Username,
			Role:        domain.RoleAdmin,
			IsAnonymous: false,
		}
		internalCtx := middleware.WithActor(req.Context(), privilegedActor)

		var lastNotFoundResp *bufferedResponseWriter

		for _, member := range members {
			subReq := req.Clone(internalCtx)
			subURL := *req.URL
			subURL.Path = buildRewrittenRepoPath(prefix, member.Key, rest)
			subURL.RawPath = ""
			subReq.URL = &subURL

			rec := newBufferedResponseWriter()
			r.mux.ServeHTTP(rec, subReq)

			code := rec.statusCode
			if code == 0 {
				code = http.StatusOK
			}

			if code >= 200 && code < 400 {
				rec.flushTo(w)
				return
			}

			if code == http.StatusNotFound {
				lastNotFoundResp = rec
				continue
			}

			// Ошибки 400/502 и т.д. возвращаем сразу
			rec.flushTo(w)
			return
		}

		if lastNotFoundResp != nil {
			lastNotFoundResp.flushTo(w)
			return
		}
		http.Error(w, "артефакт не найден ни в одном из репозиториев группы", http.StatusNotFound)
	})
}

// extractRepoFromURL извлекает ключ репозитория, префикс формата и остаток пути.
func extractRepoFromURL(urlPath string) (repoKey, prefix, rest string, ok bool) {
	prefixes := []string{"/repository/", "/npm/", "/pypi/", "/nuget/", "/helm/", "/maven/", "/apt/", "/rpm/", "/v2/"}
	for _, p := range prefixes {
		if strings.HasPrefix(urlPath, p) {
			trimmed := strings.TrimPrefix(urlPath, p)
			if trimmed == "" || trimmed == "_catalog" {
				return "", "", "", false
			}
			slashIdx := strings.IndexByte(trimmed, '/')
			if slashIdx <= 0 {
				return "", "", "", false
			}
			return trimmed[:slashIdx], p, trimmed[slashIdx+1:], true
		}
	}
	return "", "", "", false
}

func buildRewrittenRepoPath(prefix, memberKey, rest string) string {
	return prefix + memberKey + "/" + rest
}

// resolveGroupLeafMembers рекурсивно разворачивает состав группы в плоский упорядоченный список
// hosted/proxy репозиториев с защитой от циклических зависимостей.
func (r *Router) resolveGroupLeafMembers(ctx context.Context, root *domain.Repository) ([]domain.Repository, error) {
	visited := map[string]bool{root.Key: true}
	var result []domain.Repository

	var walk func(keys []string, depth int) error
	walk = func(keys []string, depth int) error {
		if depth > maxGroupNestingDepth {
			return fmt.Errorf("превышена максимальная глубина вложенности групп (%d)", maxGroupNestingDepth)
		}
		for _, k := range keys {
			if visited[k] {
				continue
			}
			visited[k] = true

			mRepo, err := r.db.GetRepositoryByKey(ctx, k)
			if err != nil {
				continue
			}
			if mRepo.Format != root.Format {
				continue
			}

			if mRepo.Type == domain.RepoTypeGroup {
				if err := walk(mRepo.GroupMemberKeys, depth+1); err != nil {
					return err
				}
			} else {
				result = append(result, *mRepo)
			}
		}
		return nil
	}

	if err := walk(root.GroupMemberKeys, 1); err != nil {
		return nil, err
	}
	return result, nil
}
