package maven_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"artifact-registry/internal/app"
	"artifact-registry/internal/config"
	"artifact-registry/internal/domain"
	"artifact-registry/internal/security/auth"
)

func TestMavenModule_HostedAndProxy(t *testing.T) {
	ctx := context.Background()

	// 1. Mock внешнего Maven Central (Upstream)
	upstreamJar := []byte("mock-slf4j-api-2.0.16-jar-bytecode")
	upstreamPom := []byte(`<project><groupId>org.slf4j</groupId><artifactId>slf4j-api</artifactId><version>2.0.16</version></project>`)

	upstreamServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/org/slf4j/slf4j-api/2.0.16/slf4j-api-2.0.16.jar":
			w.Header().Set("Content-Type", "application/java-archive")
			_, _ = w.Write(upstreamJar)
		case "/org/slf4j/slf4j-api/2.0.16/slf4j-api-2.0.16.pom":
			w.Header().Set("Content-Type", "application/xml")
			_, _ = w.Write(upstreamPom)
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
	cfg.Modules.Maven = true

	application, err := app.NewApplication(ctx, cfg)
	if err != nil {
		t.Skipf("БД недоступна, пропускаем тест: %v", err)
	}

	testUser := "maven_test_admin"
	testPass := "MavenSecurePass123!"

	cleanup := func() {
		_, _ = application.DB.Pool.Exec(ctx, "DELETE FROM audit_logs WHERE repository_key IN ('maven-hosted', 'maven-proxy')")
		_, _ = application.DB.Pool.Exec(ctx, "DELETE FROM repositories WHERE key IN ('maven-hosted', 'maven-proxy')")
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
		Email:              "maven@test.local",
		Role:               domain.RoleAdmin,
		IsActive:           true,
		MustChangePassword: false,
	})

	_ = application.DB.CreateRepository(ctx, &domain.Repository{
		Key:            "maven-hosted",
		Format:         "maven",
		Type:           domain.RepoTypeHosted,
		IsImmutable:    true,
		AllowAnonymous: true,
	})

	_ = application.DB.CreateRepository(ctx, &domain.Repository{
		Key:            "maven-proxy",
		Format:         "maven",
		Type:           domain.RepoTypeProxy,
		IsImmutable:    false,
		AllowAnonymous: true,
		UpstreamURL:    upstreamServer.URL,
	})

	ts := httptest.NewServer(application.HTTPServer.Handler)
	defer ts.Close()
	client := ts.Client()

	// 3. Тест Hosted-режима: публикация релиза com/corp/billing/1.0.0/billing-1.0.0.jar
	releaseJar := []byte("corp-billing-1.0.0-jar-content")
	releaseSum := sha256.Sum256(releaseJar)
	expectedReleaseSHA := hex.EncodeToString(releaseSum[:])

	relPath := "/maven/maven-hosted/com/corp/billing/1.0.0/billing-1.0.0.jar"
	putReq, _ := http.NewRequest(http.MethodPut, ts.URL+relPath, bytes.NewReader(releaseJar))
	putReq.SetBasicAuth(testUser, testPass)
	putRes, err := client.Do(putReq)
	if err != nil || putRes.StatusCode != http.StatusCreated {
		t.Fatalf("ошибка публикации Maven релиза: err=%v, status=%d", err, putRes.StatusCode)
	}
	_ = putRes.Body.Close()

	// Проверка блокировки перезаписи релиза в immutable-репозитории
	dupReq, _ := http.NewRequest(http.MethodPut, ts.URL+relPath, bytes.NewReader(releaseJar))
	dupReq.SetBasicAuth(testUser, testPass)
	dupRes, err := client.Do(dupReq)
	if err != nil {
		t.Fatalf("ошибка повторной отправки релиза: %v", err)
	}
	_ = dupRes.Body.Close()
	if dupRes.StatusCode != http.StatusConflict {
		t.Fatalf("ожидалась блокировка перезаписи immutable-релиза (409 Conflict), получено: %d", dupRes.StatusCode)
	}

	// Проверка автоматической отдачи .sha256 контрольной суммы
	shaRes, err := client.Get(ts.URL + relPath + ".sha256")
	if err != nil || shaRes.StatusCode != http.StatusOK {
		t.Fatalf("ошибка получения .sha256 файла Maven: status=%d", shaRes.StatusCode)
	}
	gotSHA, _ := io.ReadAll(shaRes.Body)
	_ = shaRes.Body.Close()
	if string(gotSHA) != expectedReleaseSHA {
		t.Fatalf("вычисленный .sha256 не совпадает: получено %s, ожидалось %s", string(gotSHA), expectedReleaseSHA)
	}

	// Проверка разрешения перезаписи SNAPSHOT-сборки даже при is_immutable=true
	snapPath := "/maven/maven-hosted/com/corp/billing/1.0.1-SNAPSHOT/billing-1.0.1-SNAPSHOT.jar"
	for i := 1; i <= 2; i++ {
		snapReq, _ := http.NewRequest(http.MethodPut, ts.URL+snapPath, bytes.NewReader([]byte("snapshot-build")))
		snapReq.SetBasicAuth(testUser, testPass)
		snapRes, sErr := client.Do(snapReq)
		if sErr != nil || snapRes.StatusCode != http.StatusCreated {
			t.Fatalf("SNAPSHOT сборка #%d должна перезаписываться в immutable-репозитории: status=%d", i, snapRes.StatusCode)
		}
		_ = snapRes.Body.Close()
	}

	// 4. Тест Proxy-режима: скачивание slf4j-api-2.0.16.jar из Maven Central upstream
	proxyJarRes, err := client.Get(ts.URL + "/maven/maven-proxy/org/slf4j/slf4j-api/2.0.16/slf4j-api-2.0.16.jar")
	if err != nil || proxyJarRes.StatusCode != http.StatusOK {
		t.Fatalf("ошибка скачивания .jar через maven-proxy: status=%d", proxyJarRes.StatusCode)
	}
	gotProxyJar, _ := io.ReadAll(proxyJarRes.Body)
	_ = proxyJarRes.Body.Close()
	if !bytes.Equal(gotProxyJar, upstreamJar) {
		t.Fatalf("содержимое проксированного .jar не совпадает с оригиналом")
	}
}
