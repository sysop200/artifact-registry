package docker_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"artifact-registry/internal/app"
	"artifact-registry/internal/config"
	"artifact-registry/internal/domain"
	"artifact-registry/internal/security/auth"
)

func TestDockerModule_HostedAndProxy(t *testing.T) {
	ctx := context.Background()

	// 1. Поднимаем mock внешнего OCI-реестра (Upstream) с проверкой Bearer Token
	upstreamLayer := []byte("upstream-alpine-rootfs-tar-gz-content")
	sumLayer := sha256.Sum256(upstreamLayer)
	layerDigest := "sha256:" + hex.EncodeToString(sumLayer[:])

	upstreamManifest := []byte(fmt.Sprintf(`{"schemaVersion":2,"mediaType":"application/vnd.oci.image.manifest.v1+json","layers":[{"digest":"%s","size":%d}]}`, layerDigest, len(upstreamLayer)))
	sumManifest := sha256.Sum256(upstreamManifest)
	manifestDigest := "sha256:" + hex.EncodeToString(sumManifest[:])

	var upstreamServer *httptest.Server
	upstreamServer = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"token":"mock-upstream-bearer-token"}`))
		case "/v2/library/alpine/manifests/3.20":
			if r.Header.Get("Authorization") != "Bearer mock-upstream-bearer-token" {
				w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Bearer realm="%s/token",service="mock-registry",scope="repository:library/alpine:pull"`, upstreamServer.URL))
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/vnd.oci.image.manifest.v1+json")
			w.Header().Set("Docker-Content-Digest", manifestDigest)
			_, _ = w.Write(upstreamManifest)
		case "/v2/library/alpine/blobs/" + layerDigest:
			if r.Header.Get("Authorization") != "Bearer mock-upstream-bearer-token" {
				w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Bearer realm="%s/token",service="mock-registry",scope="repository:library/alpine:pull"`, upstreamServer.URL))
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Header().Set("Docker-Content-Digest", layerDigest)
			_, _ = w.Write(upstreamLayer)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer upstreamServer.Close()

	// 2. Инициализируем наше приложение
	cfg, err := config.Load("../../../configs/config.yaml")
	if err != nil {
		t.Fatalf("не удалось загрузить конфиг: %v", err)
	}
	cfg.Storage.Driver = "filesystem"
	cfg.Storage.Filesystem.BasePath = t.TempDir()
	cfg.Security.AllowAnonymousRead = true
	cfg.Modules.Docker = true

	application, err := app.NewApplication(ctx, cfg)
	if err != nil {
		t.Skipf("БД недоступна, пропускаем тест: %v", err)
	}

	testUser := "oci_test_admin"
	testPass := "OciSecurePass123!"

	cleanup := func() {
		_, _ = application.DB.Pool.Exec(ctx, "DELETE FROM audit_logs WHERE repository_key IN ('oci-hosted', 'oci-proxy')")
		_, _ = application.DB.Pool.Exec(ctx, "DELETE FROM repositories WHERE key IN ('oci-hosted', 'oci-proxy')")
		_, _ = application.DB.Pool.Exec(ctx, "DELETE FROM users WHERE username = $1", testUser)
	}
	cleanup()
	defer func() {
		cleanup()
		application.Close()
	}()

	// Создаем изолированного тестового администратора с известным паролем
	passHash, err := auth.HashPassword(testPass)
	if err != nil {
		t.Fatalf("ошибка хэширования пароля: %v", err)
	}
	err = application.DB.CreateUser(ctx, &domain.User{
		Username:           testUser,
		PasswordHash:       passHash,
		Email:              "oci@test.local",
		Role:               domain.RoleAdmin,
		IsActive:           true,
		MustChangePassword: false,
	})
	if err != nil {
		t.Fatalf("ошибка создания тестового пользователя: %v", err)
	}

	// Создаем hosted и proxy репозитории в БД
	err = application.DB.CreateRepository(ctx, &domain.Repository{
		Key:            "oci-hosted",
		Format:         "docker",
		Type:           domain.RepoTypeHosted,
		IsImmutable:    true,
		AllowAnonymous: true,
	})
	if err != nil {
		t.Fatalf("ошибка создания oci-hosted: %v", err)
	}

	err = application.DB.CreateRepository(ctx, &domain.Repository{
		Key:            "oci-proxy",
		Format:         "docker",
		Type:           domain.RepoTypeProxy,
		IsImmutable:    false,
		AllowAnonymous: true,
		UpstreamURL:    upstreamServer.URL,
	})
	if err != nil {
		t.Fatalf("ошибка создания oci-proxy: %v", err)
	}

	ts := httptest.NewServer(application.HTTPServer.Handler)
	defer ts.Close()
	client := ts.Client()

	// Получаем токен через API от имени изолированного пользователя
	tokenReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/v1/auth/tokens", bytes.NewBufferString(`{"name":"oci-test","role":"admin"}`))
	tokenReq.SetBasicAuth(testUser, testPass)
	tokenRes, err := client.Do(tokenReq)
	if err != nil || tokenRes.StatusCode != http.StatusCreated {
		t.Fatalf("ошибка выпуска токена: err=%v, status=%d", err, tokenRes.StatusCode)
	}
	var tokenData struct {
		Token string `json:"token"`
	}
	_ = json.NewDecoder(tokenRes.Body).Decode(&tokenData)
	_ = tokenRes.Body.Close()

	// 3. Тест Hosted-режима: сессия загрузки слоя POST -> PATCH -> PUT -> Манифест PUT
	initReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/v2/oci-hosted/my-app/blobs/uploads/", nil)
	initReq.Header.Set("Authorization", "Bearer "+tokenData.Token)
	initRes, err := client.Do(initReq)
	if err != nil || initRes.StatusCode != http.StatusAccepted {
		t.Fatalf("ошибка инициализации загрузки слоя: %v, status=%d", err, initRes.StatusCode)
	}
	uploadLoc := initRes.Header.Get("Location")
	_ = initRes.Body.Close()

	localLayer := []byte("local-service-layer-binary")
	localSum := sha256.Sum256(localLayer)
	localDigest := "sha256:" + hex.EncodeToString(localSum[:])

	patchReq, _ := http.NewRequest(http.MethodPatch, ts.URL+uploadLoc, bytes.NewReader(localLayer))
	patchReq.Header.Set("Authorization", "Bearer "+tokenData.Token)
	patchRes, err := client.Do(patchReq)
	if err != nil || patchRes.StatusCode != http.StatusAccepted {
		t.Fatalf("ошибка PATCH чанка: %v, status=%d", err, patchRes.StatusCode)
	}
	_ = patchRes.Body.Close()

	putBlobReq, _ := http.NewRequest(http.MethodPut, ts.URL+uploadLoc+"?digest="+localDigest, nil)
	putBlobReq.Header.Set("Authorization", "Bearer "+tokenData.Token)
	putBlobRes, err := client.Do(putBlobReq)
	if err != nil || putBlobRes.StatusCode != http.StatusCreated {
		t.Fatalf("ошибка завершения загрузки слоя PUT: %v, status=%d", err, putBlobRes.StatusCode)
	}
	_ = putBlobRes.Body.Close()

	// Загрузка манифеста v1.0.0
	manifestBody := []byte(`{"schemaVersion":2,"mediaType":"application/vnd.oci.image.manifest.v1+json"}`)
	putManReq, _ := http.NewRequest(http.MethodPut, ts.URL+"/v2/oci-hosted/my-app/manifests/v1.0.0", bytes.NewReader(manifestBody))
	putManReq.Header.Set("Authorization", "Bearer "+tokenData.Token)
	putManReq.Header.Set("Content-Type", "application/vnd.oci.image.manifest.v1+json")
	putManRes, err := client.Do(putManReq)
	if err != nil || putManRes.StatusCode != http.StatusCreated {
		t.Fatalf("ошибка загрузки манифеста: %v, status=%d", err, putManRes.StatusCode)
	}
	_ = putManRes.Body.Close()

	// Повторная загрузка того же тега v1.0.0 в immutable-репозиторий (должна быть заблокирована)
	putManDup, _ := http.NewRequest(http.MethodPut, ts.URL+"/v2/oci-hosted/my-app/manifests/v1.0.0", bytes.NewReader(manifestBody))
	putManDup.Header.Set("Authorization", "Bearer "+tokenData.Token)
	putManDupRes, err := client.Do(putManDup)
	if err != nil {
		t.Fatalf("ошибка запроса дубликата манифеста: %v", err)
	}
	_ = putManDupRes.Body.Close()
	if putManDupRes.StatusCode != http.StatusConflict {
		t.Fatalf("ожидалась блокировка перезаписи immutable-тега (409 Conflict), получено: %d", putManDupRes.StatusCode)
	}

	// 4. Тест Proxy-режима: скачивание манифеста и слоя из upstream-реестра (через Bearer Token handshake)
	proxyManRes, err := client.Get(ts.URL + "/v2/oci-proxy/library/alpine/manifests/3.20")
	if err != nil || proxyManRes.StatusCode != http.StatusOK {
		t.Fatalf("ошибка проксирования манифеста: err=%v, status=%d", err, proxyManRes.StatusCode)
	}
	gotMan, _ := io.ReadAll(proxyManRes.Body)
	_ = proxyManRes.Body.Close()
	if !bytes.Equal(gotMan, upstreamManifest) {
		t.Fatalf("содержимое проксированного манифеста не совпадает")
	}

	proxyBlobRes, err := client.Get(ts.URL + "/v2/oci-proxy/library/alpine/blobs/" + layerDigest)
	if err != nil || proxyBlobRes.StatusCode != http.StatusOK {
		t.Fatalf("ошибка проксирования слоя: err=%v, status=%d", err, proxyBlobRes.StatusCode)
	}
	gotLayer, _ := io.ReadAll(proxyBlobRes.Body)
	_ = proxyBlobRes.Body.Close()
	if !bytes.Equal(gotLayer, upstreamLayer) {
		t.Fatalf("содержимое проксированного слоя не совпадает")
	}
}
