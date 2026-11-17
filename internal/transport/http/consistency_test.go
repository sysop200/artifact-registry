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
)

func TestSecurityAndAuditConsistency(t *testing.T) {
	ctx := context.Background()

	cfg, err := config.Load("../../../configs/config.yaml")
	if err != nil {
		t.Fatalf("не удалось загрузить конфиг: %v", err)
	}

	// Изолируем хранилище блобов для теста
	cfg.Storage.Driver = "filesystem"
	cfg.Storage.Filesystem.BasePath = t.TempDir()
	cfg.Security.AllowAnonymousRead = true
	cfg.Security.BootstrapAdmin = config.BootstrapAdminCfg{
		Enabled:  true,
		Username: "admin_test",
		Email:    "admin@test.local",
		Password: "InitialPassword123!",
	}

	application, err := app.NewApplication(ctx, cfg)
	if err != nil {
		t.Skipf("БД недоступна, пропускаем тест: %v", err)
	}

	// Очистка тестовых данных до и после теста
	cleanup := func() {
		_, _ = application.DB.Pool.Exec(ctx, "DELETE FROM audit_logs WHERE actor_username IN ('admin_test', 'anonymous')")
		_, _ = application.DB.Pool.Exec(ctx, "DELETE FROM repositories WHERE key IN ('public-repo', 'private-repo')")
		_, _ = application.DB.Pool.Exec(ctx, "DELETE FROM users WHERE username = 'admin_test'")
	}
	cleanup()
	defer func() {
		cleanup()
		application.Close()
	}()

	// Пересоздаем bootstrap admin после очистки
	_, _ = application.DB.Pool.Exec(ctx, "DELETE FROM users")
	application.Close()

	application, err = app.NewApplication(ctx, cfg)
	if err != nil {
		t.Fatalf("повторная инициализация приложения: %v", err)
	}

	ts := httptest.NewServer(application.HTTPServer.Handler)
	defer ts.Close()
	client := ts.Client()

	// 1. Проверка блокировки админа до смены дефолтного пароля (MustChangePassword = true)
	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/v1/repositories", nil)
	req.SetBasicAuth("admin_test", "InitialPassword123!")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("ошибка запроса: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("ожидался статус 403 Forbidden до смены пароля, получено: %d", resp.StatusCode)
	}

	// 2. Смена дефолтного пароля
	changePayload := bytes.NewBufferString(`{"new_password":"NewSecurePassword999!"}`)
	req, _ = http.NewRequest(http.MethodPost, ts.URL+"/api/v1/auth/change-password", changePayload)
	req.SetBasicAuth("admin_test", "InitialPassword123!")
	resp, err = client.Do(req)
	if err != nil {
		t.Fatalf("ошибка смены пароля: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("ожидался статус 200 OK при смене пароля, получено: %d", resp.StatusCode)
	}

	// 3. Выпуск Personal Access Token (PAT) новым паролем
	tokenPayload := bytes.NewBufferString(`{"name":"ci-pipeline","role":"admin"}`)
	req, _ = http.NewRequest(http.MethodPost, ts.URL+"/api/v1/auth/tokens", tokenPayload)
	req.SetBasicAuth("admin_test", "NewSecurePassword999!")
	resp, err = client.Do(req)
	if err != nil {
		t.Fatalf("ошибка создания токена: %v", err)
	}
	var tokenResp struct {
		Token string `json:"token"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&tokenResp)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusCreated || tokenResp.Token == "" {
		t.Fatalf("ожидался выпуск токена (201 Created), статус: %d", resp.StatusCode)
	}

	// 4. Создание двух репозиториев по Bearer Token: публичного и закрытого
	createRepo := func(key string, allowAnon bool) {
		body, _ := json.Marshal(domain.Repository{
			Key:            key,
			Format:         "raw",
			Type:           domain.RepoTypeHosted,
			IsImmutable:    true,
			AllowAnonymous: allowAnon,
		})
		r, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/v1/repositories", bytes.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+tokenResp.Token)
		res, err := client.Do(r)
		if err != nil || res.StatusCode != http.StatusCreated {
			t.Fatalf("не удалось создать репозиторий %s: err=%v, status=%d", key, err, res.StatusCode)
		}
		_ = res.Body.Close()
	}

	createRepo("public-repo", true)
	createRepo("private-repo", false)

	// 5. Загрузка артефактов в оба репозитория
	upload := func(repoKey, path string, data []byte) {
		r, _ := http.NewRequest(http.MethodPut, ts.URL+"/repository/"+repoKey+"/"+path, bytes.NewReader(data))
		r.Header.Set("Authorization", "Bearer "+tokenResp.Token)
		res, err := client.Do(r)
		if err != nil || res.StatusCode != http.StatusCreated {
			t.Fatalf("не удалось загрузить в %s: err=%v, status=%d", repoKey, err, res.StatusCode)
		}
		_ = res.Body.Close()
	}

	upload("public-repo", "pkg/v1.tar.gz", []byte("public-data"))
	upload("private-repo", "secret/v1.tar.gz", []byte("secret-data"))

	// 6. Проверка анонимного доступа: разрешен к public-repo, запрещен к private-repo
	resPub, err := client.Get(ts.URL + "/repository/public-repo/pkg/v1.tar.gz")
	if err != nil || resPub.StatusCode != http.StatusOK {
		t.Fatalf("анонимное чтение public-repo должно быть разрешено (200), получено: %d", resPub.StatusCode)
	}
	gotBytes, _ := io.ReadAll(resPub.Body)
	_ = resPub.Body.Close()
	if string(gotBytes) != "public-data" {
		t.Fatalf("неверное содержимое из public-repo")
	}

	resPriv, err := client.Get(ts.URL + "/repository/private-repo/secret/v1.tar.gz")
	if err != nil || resPriv.StatusCode != http.StatusUnauthorized {
		t.Fatalf("анонимное чтение private-repo должно быть запрещено (401), получено: %d", resPriv.StatusCode)
	}
	_ = resPriv.Body.Close()

	// 7. Проверка сброса буфера аудита в БД после остановки AuditLogger
	application.AuditLog.Close()
	application.AuditLog = nil // предотвращаем повторный Close в defer

	var auditCount int
	err = application.DB.Pool.QueryRow(ctx, `
		SELECT COUNT(*) FROM audit_logs WHERE repository_key IN ('public-repo', 'private-repo')
	`).Scan(&auditCount)
	if err != nil {
		t.Fatalf("ошибка запроса audit_logs: %v", err)
	}
	// Ожидаем 3 записи: 2 UPLOAD (в public и private) + 1 успешный DOWNLOAD (из public)
	if auditCount != 3 {
		t.Fatalf("нарушена консистентность аудита: ожидалось 3 записи, в БД зафиксировано %d", auditCount)
	}
}
