package nuget_test

import (
	"archive/zip"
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

func buildMockNupkg(t *testing.T, id, version string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)

	f, err := zw.Create(id + ".nuspec")
	if err != nil {
		t.Fatalf("ошибка создания записи в zip: %v", err)
	}
	nuspec := `<?xml version="1.0" encoding="utf-8"?>
<package xmlns="http://schemas.microsoft.com/packaging/2013/05/nuspec.xsd">
  <metadata>
    <id>` + id + `</id>
    <version>` + version + `</version>
    <authors>CorpTeam</authors>
    <description>Internal NuGet Package</description>
  </metadata>
</package>`
	_, _ = f.Write([]byte(nuspec))
	_ = zw.Close()
	return buf.Bytes()
}

func TestNuGetModule_HostedAndProxy(t *testing.T) {
	ctx := context.Background()

	// 1. Mock внешнего NuGet V3 сервера (Upstream)
	upstreamNupkg := buildMockNupkg(t, "Newtonsoft.Json", "13.0.3")
	var upstreamServer *httptest.Server
	upstreamServer = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v3/index.json":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"version": "3.0.0",
				"resources": []map[string]string{
					{
						"@id":   upstreamServer.URL + "/v3-flatcontainer/",
						"@type": "PackageBaseAddress/3.0.0",
					},
				},
			})
		case "/v3-flatcontainer/newtonsoft.json/index.json":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"versions":["13.0.3"]}`))
		case "/v3-flatcontainer/newtonsoft.json/13.0.3/newtonsoft.json.13.0.3.nupkg":
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write(upstreamNupkg)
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
	cfg.Modules.NuGet = true

	application, err := app.NewApplication(ctx, cfg)
	if err != nil {
		t.Skipf("БД недоступна, пропускаем тест: %v", err)
	}

	testUser := "nuget_test_admin"
	testPass := "NugetSecurePass123!"

	cleanup := func() {
		_, _ = application.DB.Pool.Exec(ctx, "DELETE FROM audit_logs WHERE repository_key IN ('nuget-hosted', 'nuget-proxy')")
		_, _ = application.DB.Pool.Exec(ctx, "DELETE FROM repositories WHERE key IN ('nuget-hosted', 'nuget-proxy')")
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
		Email:              "nuget@test.local",
		Role:               domain.RoleAdmin,
		IsActive:           true,
		MustChangePassword: false,
	})

	_ = application.DB.CreateRepository(ctx, &domain.Repository{
		Key:            "nuget-hosted",
		Format:         "nuget",
		Type:           domain.RepoTypeHosted,
		IsImmutable:    true,
		AllowAnonymous: true,
	})

	_ = application.DB.CreateRepository(ctx, &domain.Repository{
		Key:            "nuget-proxy",
		Format:         "nuget",
		Type:           domain.RepoTypeProxy,
		IsImmutable:    false,
		AllowAnonymous: true,
		UpstreamURL:    upstreamServer.URL + "/v3/index.json",
	})

	ts := httptest.NewServer(application.HTTPServer.Handler)
	defer ts.Close()
	client := ts.Client()

	// Выпускаем PAT токен для проверки заголовка X-NuGet-ApiKey
	tokenReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/v1/auth/tokens", bytes.NewBufferString(`{"name":"nuget-ci","role":"admin"}`))
	tokenReq.SetBasicAuth(testUser, testPass)
	tokenRes, err := client.Do(tokenReq)
	if err != nil || tokenRes.StatusCode != http.StatusCreated {
		t.Fatalf("ошибка создания токена: status=%d", tokenRes.StatusCode)
	}
	var tokenObj struct {
		Token string `json:"token"`
	}
	_ = json.NewDecoder(tokenRes.Body).Decode(&tokenObj)
	_ = tokenRes.Body.Close()

	// 3. Тест Hosted-режима: публикация .nupkg с заголовком X-NuGet-ApiKey
	localNupkg := buildMockNupkg(t, "Corp.Shared.Logging", "2.1.0")
	pushReq, _ := http.NewRequest(http.MethodPut, ts.URL+"/nuget/nuget-hosted/api/v2/package", bytes.NewReader(localNupkg))
	pushReq.Header.Set("X-NuGet-ApiKey", tokenObj.Token)
	pushRes, err := client.Do(pushReq)
	if err != nil || pushRes.StatusCode != http.StatusCreated {
		t.Fatalf("ошибка публикации пакета NuGet: err=%v, status=%d", err, pushRes.StatusCode)
	}
	_ = pushRes.Body.Close()

	// Проверка блокировки перезаписи immutable-пакета
	dupReq, _ := http.NewRequest(http.MethodPut, ts.URL+"/nuget/nuget-hosted/api/v2/package", bytes.NewReader(localNupkg))
	dupReq.Header.Set("X-NuGet-ApiKey", tokenObj.Token)
	dupRes, err := client.Do(dupReq)
	if err != nil {
		t.Fatalf("ошибка повторной отправки: %v", err)
	}
	_ = dupRes.Body.Close()
	if dupRes.StatusCode != http.StatusConflict {
		t.Fatalf("ожидался статус 409 Conflict при повторной публикации immutable версии, получено: %d", dupRes.StatusCode)
	}

	// Проверка списка версий и скачивания .nupkg из Hosted
	verRes, err := client.Get(ts.URL + "/nuget/nuget-hosted/v3-flatcontainer/corp.shared.logging/index.json")
	if err != nil || verRes.StatusCode != http.StatusOK {
		t.Fatalf("ошибка получения списка версий NuGet: status=%d", verRes.StatusCode)
	}
	_ = verRes.Body.Close()

	dlLocalRes, err := client.Get(ts.URL + "/nuget/nuget-hosted/v3-flatcontainer/corp.shared.logging/2.1.0/corp.shared.logging.2.1.0.nupkg")
	if err != nil || dlLocalRes.StatusCode != http.StatusOK {
		t.Fatalf("ошибка скачивания локального .nupkg: status=%d", dlLocalRes.StatusCode)
	}
	gotLocal, _ := io.ReadAll(dlLocalRes.Body)
	_ = dlLocalRes.Body.Close()
	if !bytes.Equal(gotLocal, localNupkg) {
		t.Fatalf("содержимое скачанного локального .nupkg не совпадает")
	}

	// 4. Тест Proxy-режима: скачивание Newtonsoft.Json из upstream через flatcontainer
	proxyPkgRes, err := client.Get(ts.URL + "/nuget/nuget-proxy/v3-flatcontainer/newtonsoft.json/13.0.3/newtonsoft.json.13.0.3.nupkg")
	if err != nil || proxyPkgRes.StatusCode != http.StatusOK {
		t.Fatalf("ошибка скачивания .nupkg через nuget-proxy: status=%d", proxyPkgRes.StatusCode)
	}
	gotProxyPkg, _ := io.ReadAll(proxyPkgRes.Body)
	_ = proxyPkgRes.Body.Close()
	if !bytes.Equal(gotProxyPkg, upstreamNupkg) {
		t.Fatalf("содержимое проксированного .nupkg не совпадает с оригиналом")
	}
}
