package helm_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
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

func buildMockHelmChart(t *testing.T, name, version, appVersion string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gzw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gzw)

	chartYAML := fmt.Sprintf("apiVersion: v2\nname: %s\nversion: %s\nappVersion: %s\ndescription: Test Helm Chart\n", name, version, appVersion)
	hdr := &tar.Header{
		Name: name + "/Chart.yaml",
		Mode: 0644,
		Size: int64(len(chartYAML)),
	}
	if err := tw.WriteHeader(hdr); err != nil {
		t.Fatalf("ошибка записи tar-заголовка: %v", err)
	}
	_, _ = tw.Write([]byte(chartYAML))
	_ = tw.Close()
	_ = gzw.Close()
	return buf.Bytes()
}

func TestHelmModule_HostedAndProxy(t *testing.T) {
	ctx := context.Background()

	// 1. Поднимаем mock внешнего Helm-репозитория (Upstream)
	upstreamChart := buildMockHelmChart(t, "ingress-nginx", "4.11.2", "1.11.2")
	sumChart := sha256.Sum256(upstreamChart)
	chartDigest := hex.EncodeToString(sumChart[:])

	var upstreamServer *httptest.Server
	upstreamServer = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/index.yaml":
			w.Header().Set("Content-Type", "application/x-yaml")
			fmt.Fprintf(w, `apiVersion: v1
entries:
  ingress-nginx:
    - name: ingress-nginx
      version: 4.11.2
      appVersion: 1.11.2
      digest: %s
      urls:
        - %s/charts/ingress-nginx-4.11.2.tgz
`, chartDigest, upstreamServer.URL)
		case "/charts/ingress-nginx-4.11.2.tgz":
			w.Header().Set("Content-Type", "application/gzip")
			_, _ = w.Write(upstreamChart)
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
	cfg.Modules.Helm = true

	application, err := app.NewApplication(ctx, cfg)
	if err != nil {
		t.Skipf("БД недоступна, пропускаем тест: %v", err)
	}

	testUser := "helm_test_admin"
	testPass := "HelmSecurePass123!"

	cleanup := func() {
		_, _ = application.DB.Pool.Exec(ctx, "DELETE FROM audit_logs WHERE repository_key IN ('helm-hosted', 'helm-proxy')")
		_, _ = application.DB.Pool.Exec(ctx, "DELETE FROM repositories WHERE key IN ('helm-hosted', 'helm-proxy')")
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
		Email:              "helm@test.local",
		Role:               domain.RoleAdmin,
		IsActive:           true,
		MustChangePassword: false,
	})

	_ = application.DB.CreateRepository(ctx, &domain.Repository{
		Key:            "helm-hosted",
		Format:         "helm",
		Type:           domain.RepoTypeHosted,
		IsImmutable:    true,
		AllowAnonymous: true,
	})

	_ = application.DB.CreateRepository(ctx, &domain.Repository{
		Key:            "helm-proxy",
		Format:         "helm",
		Type:           domain.RepoTypeProxy,
		IsImmutable:    false,
		AllowAnonymous: true,
		UpstreamURL:    upstreamServer.URL,
	})

	ts := httptest.NewServer(application.HTTPServer.Handler)
	defer ts.Close()
	client := ts.Client()

	// 3. Тест Hosted-режима: загрузка чарта backend-api-1.2.0.tgz через multipart
	localChart := buildMockHelmChart(t, "backend-api", "1.2.0", "1.2.0")
	buildChartReq := func() *http.Request {
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		part, _ := mw.CreateFormFile("chart", "backend-api-1.2.0.tgz")
		_, _ = part.Write(localChart)
		_ = mw.Close()

		req, _ := http.NewRequest(http.MethodPost, ts.URL+"/helm/helm-hosted/api/charts", &body)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		req.SetBasicAuth(testUser, testPass)
		return req
	}

	upRes, err := client.Do(buildChartReq())
	if err != nil || upRes.StatusCode != http.StatusCreated {
		t.Fatalf("ошибка загрузки Helm чарта: err=%v, status=%d", err, upRes.StatusCode)
	}
	_ = upRes.Body.Close()

	// Проверка блокировки перезаписи immutable-чарта
	dupRes, err := client.Do(buildChartReq())
	if err != nil {
		t.Fatalf("ошибка повторной отправки чарта: %v", err)
	}
	_ = dupRes.Body.Close()
	if dupRes.StatusCode != http.StatusConflict {
		t.Fatalf("ожидалась блокировка перезаписи immutable-чарта (409 Conflict), получено: %d", dupRes.StatusCode)
	}

	// Проверка генерации index.yaml в Hosted
	idxRes, err := client.Get(ts.URL + "/helm/helm-hosted/index.yaml")
	if err != nil || idxRes.StatusCode != http.StatusOK {
		t.Fatalf("ошибка получения index.yaml: status=%d", idxRes.StatusCode)
	}
	idxBody, _ := io.ReadAll(idxRes.Body)
	_ = idxRes.Body.Close()
	if !strings.Contains(string(idxBody), "charts/backend-api-1.2.0.tgz") {
		t.Fatalf("index.yaml не содержит ссылку на загруженный чарт: %s", string(idxBody))
	}

	// 4. Тест Proxy-режима: получение index.yaml и скачивание ingress-nginx-4.11.2.tgz с проверкой digest
	proxyIdxRes, err := client.Get(ts.URL + "/helm/helm-proxy/index.yaml")
	if err != nil || proxyIdxRes.StatusCode != http.StatusOK {
		t.Fatalf("ошибка получения проксированного index.yaml: status=%d", proxyIdxRes.StatusCode)
	}
	proxyIdxBody, _ := io.ReadAll(proxyIdxRes.Body)
	_ = proxyIdxRes.Body.Close()
	if !strings.Contains(string(proxyIdxBody), "charts/ingress-nginx-4.11.2.tgz") {
		t.Fatalf("проксированный index.yaml не переписал URL чарта: %s", string(proxyIdxBody))
	}

	proxyChartRes, err := client.Get(ts.URL + "/helm/helm-proxy/charts/ingress-nginx-4.11.2.tgz")
	if err != nil || proxyChartRes.StatusCode != http.StatusOK {
		t.Fatalf("ошибка скачивания чарта через helm-proxy: status=%d", proxyChartRes.StatusCode)
	}
	gotProxyChart, _ := io.ReadAll(proxyChartRes.Body)
	_ = proxyChartRes.Body.Close()
	if !bytes.Equal(gotProxyChart, upstreamChart) {
		t.Fatalf("содержимое проксированного чарта не совпадает с оригиналом")
	}
}
