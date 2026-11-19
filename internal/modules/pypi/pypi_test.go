package pypi_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"artifact-registry/internal/app"
	"artifact-registry/internal/config"
	"artifact-registry/internal/domain"
	"artifact-registry/internal/security/auth"
)

func TestPyPIModule_HostedAndProxy(t *testing.T) {
	ctx := context.Background()

	// 1. Поднимаем mock внешнего PyPI-сервера (Upstream)
	upstreamWheel := []byte("fake-requests-2.32.3-py3-none-any-wheel-bytes")
	sumWheel := sha256.Sum256(upstreamWheel)
	wheelSHA := hex.EncodeToString(sumWheel[:])

	var upstreamServer *httptest.Server
	upstreamServer = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/requests/":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprintf(w, `<!DOCTYPE html><html><body><a href="%s/files/requests-2.32.3-py3-none-any.whl#sha256=%s" data-requires-python="&gt;=3.8">requests-2.32.3-py3-none-any.whl</a></body></html>`,
				upstreamServer.URL, wheelSHA)
		case "/files/requests-2.32.3-py3-none-any.whl":
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write(upstreamWheel)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer upstreamServer.Close()

	// 2. Инициализация приложения
	cfg, err := config.Load("../../../configs/config.yaml")
	if err != nil {
		t.Fatalf("не удалось загрузить конфиг: %v", err)
	}
	cfg.Storage.Driver = "filesystem"
	cfg.Storage.Filesystem.BasePath = t.TempDir()
	cfg.Security.AllowAnonymousRead = true
	cfg.Modules.PyPI = true

	application, err := app.NewApplication(ctx, cfg)
	if err != nil {
		t.Skipf("БД недоступна, пропускаем тест: %v", err)
	}

	testUser := "pypi_test_admin"
	testPass := "PypiSecurePass123!"

	cleanup := func() {
		_, _ = application.DB.Pool.Exec(ctx, "DELETE FROM audit_logs WHERE repository_key IN ('pypi-hosted', 'pypi-proxy')")
		_, _ = application.DB.Pool.Exec(ctx, "DELETE FROM repositories WHERE key IN ('pypi-hosted', 'pypi-proxy')")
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
		Email:              "pypi@test.local",
		Role:               domain.RoleAdmin,
		IsActive:           true,
		MustChangePassword: false,
	})

	_ = application.DB.CreateRepository(ctx, &domain.Repository{
		Key:            "pypi-hosted",
		Format:         "pypi",
		Type:           domain.RepoTypeHosted,
		IsImmutable:    true,
		AllowAnonymous: true,
	})

	_ = application.DB.CreateRepository(ctx, &domain.Repository{
		Key:            "pypi-proxy",
		Format:         "pypi",
		Type:           domain.RepoTypeProxy,
		IsImmutable:    false,
		AllowAnonymous: true,
		UpstreamURL:    upstreamServer.URL,
	})

	ts := httptest.NewServer(application.HTTPServer.Handler)
	defer ts.Close()
	client := ts.Client()

	// 3. Тест Hosted-режима: публикация через twine upload (multipart/form-data)
	localWheel := []byte("local-internal-sdk-1.0.0-wheel-content")
	localSum := sha256.Sum256(localWheel)
	localSHA := hex.EncodeToString(localSum[:])

	buildUploadReq := func() *http.Request {
		var body bytes.Buffer
		writer := multipart.NewWriter(&body)
		_ = writer.WriteField("name", "Internal_Corp.SDK")
		_ = writer.WriteField("version", "1.0.0")
		_ = writer.WriteField("requires_python", ">=3.11")
		_ = writer.WriteField("sha256_digest", localSHA)
		part, _ := writer.CreateFormFile("content", "internal_corp_sdk-1.0.0-py3-none-any.whl")
		_, _ = part.Write(localWheel)
		_ = writer.Close()

		req, _ := http.NewRequest(http.MethodPost, ts.URL+"/pypi/pypi-hosted/", &body)
		req.Header.Set("Content-Type", writer.FormDataContentType())
		req.SetBasicAuth(testUser, testPass)
		return req
	}

	upRes, err := client.Do(buildUploadReq())
	if err != nil || upRes.StatusCode != http.StatusOK {
		t.Fatalf("ошибка публикации PyPI пакета: err=%v, status=%d", err, upRes.StatusCode)
	}
	_ = upRes.Body.Close()

	// Проверка блокировки перезаписи в immutable-репозитории
	dupRes, err := client.Do(buildUploadReq())
	if err != nil {
		t.Fatalf("ошибка повторной отправки: %v", err)
	}
	_ = dupRes.Body.Close()
	if dupRes.StatusCode != http.StatusConflict {
		t.Fatalf("ожидалась блокировка перезаписи immutable-файла (409 Conflict), получено: %d", dupRes.StatusCode)
	}

	// Проверка PEP 503 нормализации имени ("Internal_Corp.SDK" -> "internal-corp-sdk")
	idxRes, err := client.Get(ts.URL + "/pypi/pypi-hosted/simple/internal-corp-sdk/")
	if err != nil || idxRes.StatusCode != http.StatusOK {
		t.Fatalf("ошибка получения Simple Index: status=%d", idxRes.StatusCode)
	}
	idxHTML, _ := io.ReadAll(idxRes.Body)
	_ = idxRes.Body.Close()
	if !strings.Contains(string(idxHTML), "internal_corp_sdk-1.0.0-py3-none-any.whl#sha256="+localSHA) {
		t.Fatalf("индекс PEP 503 не содержит ожидаемую ссылку с sha256: %s", string(idxHTML))
	}

	// Скачивание локального .whl
	dlLocalRes, err := client.Get(ts.URL + "/pypi/pypi-hosted/packages/internal-corp-sdk/internal_corp_sdk-1.0.0-py3-none-any.whl")
	if err != nil || dlLocalRes.StatusCode != http.StatusOK {
		t.Fatalf("ошибка скачивания локального wheel: status=%d", dlLocalRes.StatusCode)
	}
	gotLocal, _ := io.ReadAll(dlLocalRes.Body)
	_ = dlLocalRes.Body.Close()
	if !bytes.Equal(gotLocal, localWheel) {
		t.Fatalf("содержимое скачанного локального wheel не совпадает")
	}

	// 4. Тест Proxy-режима: запрос индекса requests и скачивание .whl с валидацией sha256
	proxyIdxRes, err := client.Get(ts.URL + "/pypi/pypi-proxy/simple/requests/")
	if err != nil || proxyIdxRes.StatusCode != http.StatusOK {
		t.Fatalf("ошибка получения прокси-индекса PyPI: status=%d", proxyIdxRes.StatusCode)
	}
	proxyHTML, _ := io.ReadAll(proxyIdxRes.Body)
	_ = proxyIdxRes.Body.Close()
	expectedProxyHref := "/pypi/pypi-proxy/packages/requests/requests-2.32.3-py3-none-any.whl#sha256=" + wheelSHA
	if !strings.Contains(string(proxyHTML), expectedProxyHref) {
		t.Fatalf("прокси-индекс не переписал ссылку корректно: %s", string(proxyHTML))
	}

	proxyFileRes, err := client.Get(ts.URL + "/pypi/pypi-proxy/packages/requests/requests-2.32.3-py3-none-any.whl")
	if err != nil || proxyFileRes.StatusCode != http.StatusOK {
		t.Fatalf("ошибка скачивания wheel через pypi-proxy: status=%d", proxyFileRes.StatusCode)
	}
	gotProxyWheel, _ := io.ReadAll(proxyFileRes.Body)
	_ = proxyFileRes.Body.Close()
	if !bytes.Equal(gotProxyWheel, upstreamWheel) {
		t.Fatalf("содержимое проксированного wheel не совпадает с оригиналом")
	}
}
