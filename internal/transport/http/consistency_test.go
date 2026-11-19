package httptransport_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"artifact-registry/internal/app"
	"artifact-registry/internal/config"
	"artifact-registry/internal/domain"
	"artifact-registry/internal/security/auth"
)

func TestSecurityAndAuditConsistency(t *testing.T) {
	ctx := context.Background()

	cfg, err := config.Load("../../../configs/config.yaml")
	if err != nil {
		t.Fatalf("ошибка загрузки конфига: %v", err)
	}
	cfg.Storage.Driver = "filesystem"
	cfg.Storage.Filesystem.BasePath = t.TempDir()
	cfg.Security.AllowAnonymousRead = false
	cfg.Security.BootstrapAdmin.Enabled = true
	cfg.Security.BootstrapAdmin.Username = "admin_test"
	cfg.Security.BootstrapAdmin.Password = "InitialAdminPass123!"

	application, err := app.NewApplication(ctx, cfg)
	if err != nil {
		t.Skipf("БД недоступна, пропускаем тест: %v", err)
	}

	cleanup := func() {
		_, _ = application.DB.Pool.Exec(ctx, "DELETE FROM audit_logs WHERE actor_username = 'admin_test' OR repository_key = 'sec-test-repo'")
		_, _ = application.DB.Pool.Exec(ctx, "DELETE FROM repositories WHERE key = 'sec-test-repo'")
		_, _ = application.DB.Pool.Exec(ctx, "DELETE FROM users WHERE username = 'admin_test'")
	}
	cleanup()

	// Гарантируем создание admin_test в состоянии обязательной смены пароля независимо от параллельных тестов
	initHash, _ := auth.HashPassword(cfg.Security.BootstrapAdmin.Password)
	if err := application.DB.CreateUser(ctx, &domain.User{
		Username:           cfg.Security.BootstrapAdmin.Username,
		PasswordHash:       initHash,
		Email:              "admin_test@local",
		Role:               domain.RoleAdmin,
		IsActive:           true,
		MustChangePassword: true,
	}); err != nil {
		t.Fatalf("не удалось создать тестового администратора: %v", err)
	}

	ts := httptest.NewServer(application.HTTPServer.Handler)
	client := ts.Client()

	// 1. До смены пароля любой запрос к API (кроме /change-password) должен возвращать 403 Forbidden
	reqBefore, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/v1/repositories", nil)
	reqBefore.SetBasicAuth("admin_test", "InitialAdminPass123!")
	resBefore, err := client.Do(reqBefore)
	if err != nil {
		t.Fatalf("ошибка HTTP-запроса: %v", err)
	}
	_ = resBefore.Body.Close()
	if resBefore.StatusCode != http.StatusForbidden {
		t.Fatalf("ожидался статус 403 Forbidden до смены пароля, получено: %d", resBefore.StatusCode)
	}

	// 2. Смена пароля администратора
	newPass := "UpdatedSecureAdminPass2026!"
	changeBody, _ := json.Marshal(map[string]string{"new_password": newPass})
	reqChange, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/v1/auth/change-password", bytes.NewReader(changeBody))
	reqChange.SetBasicAuth("admin_test", "InitialAdminPass123!")
	resChange, err := client.Do(reqChange)
	if err != nil || resChange.StatusCode != http.StatusOK {
		t.Fatalf("ошибка смены пароля: err=%v, status=%d", err, resChange.StatusCode)
	}
	_ = resChange.Body.Close()

	ts.Close()
	application.Close()

	// 3. Повторный запуск приложения (проверка сохранения нового пароля после рестарта)
	appRestarted, err := app.NewApplication(ctx, cfg)
	if err != nil {
		t.Fatalf("ошибка повторного запуска приложения: %v", err)
	}
	defer func() {
		_, _ = appRestarted.DB.Pool.Exec(ctx, "DELETE FROM audit_logs WHERE actor_username = 'admin_test' OR repository_key = 'sec-test-repo'")
		_, _ = appRestarted.DB.Pool.Exec(ctx, "DELETE FROM repositories WHERE key = 'sec-test-repo'")
		_, _ = appRestarted.DB.Pool.Exec(ctx, "DELETE FROM users WHERE username = 'admin_test'")
		appRestarted.Close()
	}()

	ts2 := httptest.NewServer(appRestarted.HTTPServer.Handler)
	defer ts2.Close()

	reqAfter, _ := http.NewRequest(http.MethodGet, ts2.URL+"/api/v1/repositories", nil)
	reqAfter.SetBasicAuth("admin_test", newPass)
	resAfter, err := ts2.Client().Do(reqAfter)
	if err != nil || resAfter.StatusCode != http.StatusOK {
		t.Fatalf("ожидался статус 200 OK после смены пароля и рестарта, получено: %d", resAfter.StatusCode)
	}
	_ = resAfter.Body.Close()
}
