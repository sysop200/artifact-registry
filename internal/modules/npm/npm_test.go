package npm_test

import (
	"bytes"
	"context"
	"encoding/base64"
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

func TestNPMModule_HostedAndProxy(t *testing.T) {
	ctx := context.Background()

	// 1. Mock внешнего NPM-реестра (Upstream)
	upstreamTgz := []byte("fake-tgz-archive-bytes-for-left-pad")
	var upstreamServer *httptest.Server
	upstreamServer = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/left-pad":
			w.Header().Set("Content-Type", "application/json")
			doc := map[string]any{
				"name":      "left-pad",
				"dist-tags": map[string]string{"latest": "1.3.0"},
				"versions": map[string]any{
					"1.3.0": map[string]any{
						"name":    "left-pad",
						"version": "1.3.0",
						"dist": map[string]any{
							"tarball": upstreamServer.URL + "/left-pad/-/left-pad-1.3.0.tgz",
						},
					},
				},
			}
			_ = json.NewEncoder(w).Encode(doc)
		case "/left-pad/-/left-pad-1.3.0.tgz":
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write(upstreamTgz)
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
	cfg.Modules.NPM = true

	application, err := app.NewApplication(ctx, cfg)
	if err != nil {
		t.Skipf("БД недоступна, пропускаем тест: %v", err)
	}

	testUser := "npm_test_admin"
	testPass := "NpmSecurePass123!"

	cleanup := func() {
		_, _ = application.DB.Pool.Exec(ctx, "DELETE FROM audit_logs WHERE repository_key IN ('npm-hosted', 'npm-proxy')")
		_, _ = application.DB.Pool.Exec(ctx, "DELETE FROM repositories WHERE key IN ('npm-hosted', 'npm-proxy')")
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
		Email:              "npm@test.local",
		Role:               domain.RoleAdmin,
		IsActive:           true,
		MustChangePassword: false,
	})

	_ = application.DB.CreateRepository(ctx, &domain.Repository{
		Key:            "npm-hosted",
		Format:         "npm",
		Type:           domain.RepoTypeHosted,
		IsImmutable:    true,
		AllowAnonymous: true,
	})

	_ = application.DB.CreateRepository(ctx, &domain.Repository{
		Key:            "npm-proxy",
		Format:         "npm",
		Type:           domain.RepoTypeProxy,
		IsImmutable:    false,
		AllowAnonymous: true,
		UpstreamURL:    upstreamServer.URL,
	})

	ts := httptest.NewServer(application.HTTPServer.Handler)
	defer ts.Close()
	client := ts.Client()

	// 3. Тест Hosted-режима: публикация scoped-пакета `@corp/ui-kit@1.0.0`
	localTgz := []byte("local-corp-ui-kit-tarball-content")
	pubDoc := map[string]any{
		"name":      "@corp/ui-kit",
		"dist-tags": map[string]string{"latest": "1.0.0"},
		"versions": map[string]any{
			"1.0.0": map[string]any{
				"name":    "@corp/ui-kit",
				"version": "1.0.0",
			},
		},
		"_attachments": map[string]any{
			"ui-kit-1.0.0.tgz": map[string]any{
				"content_type": "application/octet-stream",
				"data":         base64.StdEncoding.EncodeToString(localTgz),
				"length":       len(localTgz),
			},
		},
	}
	pubBytes, _ := json.Marshal(pubDoc)

	pubReq, _ := http.NewRequest(http.MethodPut, ts.URL+"/npm/npm-hosted/@corp%2fui-kit", bytes.NewReader(pubBytes))
	pubReq.SetBasicAuth(testUser, testPass)
	pubRes, err := client.Do(pubReq)
	if err != nil || pubRes.StatusCode != http.StatusCreated {
		t.Fatalf("ошибка публикации npm пакета: err=%v, status=%d", err, pubRes.StatusCode)
	}
	_ = pubRes.Body.Close()

	// Проверка блокировки перезаписи immutable-версии
	pubDupReq, _ := http.NewRequest(http.MethodPut, ts.URL+"/npm/npm-hosted/@corp%2fui-kit", bytes.NewReader(pubBytes))
	pubDupReq.SetBasicAuth(testUser, testPass)
	pubDupRes, _ := client.Do(pubDupReq)
	_ = pubDupRes.Body.Close()
	if pubDupRes.StatusCode != http.StatusConflict {
		t.Fatalf("ожидался статус 409 Conflict при повторной публикации immutable версии, получено: %d", pubDupRes.StatusCode)
	}

	// Скачивание локального тарбола
	dlLocalRes, err := client.Get(ts.URL + "/npm/npm-hosted/@corp/ui-kit/-/ui-kit-1.0.0.tgz")
	if err != nil || dlLocalRes.StatusCode != http.StatusOK {
		t.Fatalf("ошибка скачивания локального npm-тарбола: status=%d", dlLocalRes.StatusCode)
	}
	gotLocal, _ := io.ReadAll(dlLocalRes.Body)
	_ = dlLocalRes.Body.Close()
	if !bytes.Equal(gotLocal, localTgz) {
		t.Fatalf("содержимое скачанного локального тарбола не совпадает")
	}

	// 4. Тест Proxy-режима: получение метаданных и проверка перезаписи URL тарбола
	proxyMetaRes, err := client.Get(ts.URL + "/npm/npm-proxy/left-pad")
	if err != nil || proxyMetaRes.StatusCode != http.StatusOK {
		t.Fatalf("ошибка получения метаданных из npm-proxy: status=%d", proxyMetaRes.StatusCode)
	}
	var proxyMeta struct {
		Versions map[string]struct {
			Dist struct {
				Tarball string `json:"tarball"`
			} `json:"dist"`
		} `json:"versions"`
	}
	_ = json.NewDecoder(proxyMetaRes.Body).Decode(&proxyMeta)
	_ = proxyMetaRes.Body.Close()

	expectedTarballURL := fmt.Sprintf("%s/npm/npm-proxy/left-pad/-/left-pad-1.3.0.tgz", ts.URL)
	if proxyMeta.Versions["1.3.0"].Dist.Tarball != expectedTarballURL {
		t.Fatalf("некорректная перезапись URL тарбола в прокси: получено %s, ожидалось %s",
			proxyMeta.Versions["1.3.0"].Dist.Tarball, expectedTarballURL)
	}

	// Скачивание тарбола через прокси-кэш
	proxyTgzRes, err := client.Get(expectedTarballURL)
	if err != nil || proxyTgzRes.StatusCode != http.StatusOK {
		t.Fatalf("ошибка скачивания тарбола через npm-proxy: status=%d", proxyTgzRes.StatusCode)
	}
	gotProxyTgz, _ := io.ReadAll(proxyTgzRes.Body)
	_ = proxyTgzRes.Body.Close()
	if !bytes.Equal(gotProxyTgz, upstreamTgz) {
		t.Fatalf("содержимое проксированного тарбола не совпадает с оригиналом")
	}
}
