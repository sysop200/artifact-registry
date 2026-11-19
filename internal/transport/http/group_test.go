package httptransport_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"artifact-registry/internal/app"
	"artifact-registry/internal/config"
	"artifact-registry/internal/domain"
	"artifact-registry/internal/security/auth"
)

func TestVirtualGroupRepository_PriorityFallbackAndValidation(t *testing.T) {
	ctx := context.Background()

	// 1. Mock внешнего upstream-сервера для proxy-участника группы
	upstreamServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/libs/shared.bin":
			_, _ = w.Write([]byte("upstream-version-of-shared"))
		case "/libs/external-only.bin":
			_, _ = w.Write([]byte("downloaded-from-upstream-proxy"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer upstreamServer.Close()

	cfg, err := config.Load("../../../configs/config.yaml")
	if err != nil {
		t.Fatalf("ошибка загрузки конфига: %v", err)
	}
	cfg.Storage.Driver = "filesystem"
	cfg.Storage.Filesystem.BasePath = t.TempDir()
	cfg.Security.AllowAnonymousRead = true

	application, err := app.NewApplication(ctx, cfg)
	if err != nil {
		t.Skipf("БД недоступна, пропускаем тест групп: %v", err)
	}

	testUser := "group_test_admin"
	testPass := "GroupSecurePass123!"

	cleanup := func() {
		_, _ = application.DB.Pool.Exec(ctx, "DELETE FROM audit_logs WHERE repository_key IN ('grp-hosted', 'grp-proxy', 'grp-public', 'grp-npm')")
		_, _ = application.DB.Pool.Exec(ctx, "DELETE FROM repositories WHERE key IN ('grp-hosted', 'grp-proxy', 'grp-public', 'grp-npm')")
		_, _ = application.DB.Pool.Exec(ctx, "DELETE FROM users WHERE username = $1", testUser)
	}
	cleanup()
	defer func() {
		cleanup()
		application.Close()
	}()

	passHash, _ := auth.HashPassword(testPass)
	_ = application.DB.CreateUser(ctx, &domain.User{
		Username:           testUser,
		PasswordHash:       passHash,
		Email:              "group@test.local",
		Role:               domain.RoleAdmin,
		IsActive:           true,
		MustChangePassword: false,
	})

	// Создаем hosted (приоритет 1), proxy (приоритет 2) и виртуальную группу (grp-public)
	_ = application.DB.CreateRepository(ctx, &domain.Repository{
		Key:            "grp-hosted",
		Format:         "raw",
		Type:           domain.RepoTypeHosted,
		AllowAnonymous: true,
	})
	_ = application.DB.CreateRepository(ctx, &domain.Repository{
		Key:            "grp-proxy",
		Format:         "raw",
		Type:           domain.RepoTypeProxy,
		AllowAnonymous: true,
		UpstreamURL:    upstreamServer.URL,
	})
	_ = application.DB.CreateRepository(ctx, &domain.Repository{
		Key:             "grp-public",
		Format:          "raw",
		Type:            domain.RepoTypeGroup,
		AllowAnonymous:  true,
		GroupMemberKeys: []string{"grp-hosted", "grp-proxy"},
	})

	// Загружаем локальный артефакт в grp-hosted (перекрывает одноименный файл в upstream)
	_, err = application.Engine.UploadArtifact(ctx, "grp-hosted", "libs/shared.bin", bytes.NewReader([]byte("internal-hosted-override")), "")
	if err != nil {
		t.Fatalf("ошибка загрузки в grp-hosted: %v", err)
	}

	ts := httptest.NewServer(application.HTTPServer.Handler)
	defer ts.Close()
	client := ts.Client()

	// 2. Проверка приоритета: grp-public должен вернуть версию из grp-hosted, а не из upstream
	res1, err := client.Get(ts.URL + "/repository/grp-public/libs/shared.bin")
	if err != nil || res1.StatusCode != http.StatusOK {
		t.Fatalf("ошибка скачивания shared.bin из группы: status=%d", res1.StatusCode)
	}
	body1, _ := io.ReadAll(res1.Body)
	_ = res1.Body.Close()
	if string(body1) != "internal-hosted-override" {
		t.Fatalf("нарушен приоритет группы: ожидалось 'internal-hosted-override', получено '%s'", string(body1))
	}

	// 3. Проверка fallback: external-only.bin отсутствует в grp-hosted -> группа берет его из grp-proxy
	res2, err := client.Get(ts.URL + "/repository/grp-public/libs/external-only.bin")
	if err != nil || res2.StatusCode != http.StatusOK {
		t.Fatalf("ошибка скачивания external-only.bin через fallback группы: status=%d", res2.StatusCode)
	}
	body2, _ := io.ReadAll(res2.Body)
	_ = res2.Body.Close()
	if string(body2) != "downloaded-from-upstream-proxy" {
		t.Fatalf("неверное содержимое из proxy-участника: '%s'", string(body2))
	}

	// 4. Запрет прямой записи (PUT) в виртуальную группу -> 405 Method Not Allowed
	putReq, _ := http.NewRequest(http.MethodPut, ts.URL+"/repository/grp-public/libs/new.bin", bytes.NewReader([]byte("data")))
	putReq.SetBasicAuth(testUser, testPass)
	putRes, err := client.Do(putReq)
	if err != nil {
		t.Fatalf("ошибка PUT-запроса: %v", err)
	}
	_ = putRes.Body.Close()
	if putRes.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("ожидался статус 405 Method Not Allowed при записи в группу, получено: %d", putRes.StatusCode)
	}

	// 5. Проверка защиты от циклических зависимостей при обновлении участников группы -> 400 Bad Request
	badMembersBody, _ := json.Marshal(map[string][]string{"group_member_keys": {"grp-hosted", "grp-public"}})
	updReq, _ := http.NewRequest(http.MethodPut, ts.URL+"/api/v1/repositories/grp-public/members", bytes.NewReader(badMembersBody))
	updReq.SetBasicAuth(testUser, testPass)
	updRes, err := client.Do(updReq)
	if err != nil {
		t.Fatalf("ошибка обновления участников группы: %v", err)
	}
	_ = updRes.Body.Close()
	if updRes.StatusCode != http.StatusBadRequest {
		t.Fatalf("ожидался статус 400 Bad Request при циклической ссылке группы, получено: %d", updRes.StatusCode)
	}
}
