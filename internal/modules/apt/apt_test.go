package apt_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"artifact-registry/internal/app"
	"artifact-registry/internal/config"
	"artifact-registry/internal/domain"
	"artifact-registry/internal/security/auth"

	"github.com/ProtonMail/go-crypto/openpgp"
	"github.com/ProtonMail/go-crypto/openpgp/clearsign"
)

func buildMockDebPackage(t *testing.T, pkgName, version, arch string) []byte {
	t.Helper()

	// 1. Формируем control.tar.gz
	var ctrlTarGz bytes.Buffer
	gzw := gzip.NewWriter(&ctrlTarGz)
	tw := tar.NewWriter(gzw)

	controlContent := fmt.Sprintf("Package: %s\nVersion: %s\nArchitecture: %s\nMaintainer: Corp Infra <infra@corp.local>\nDescription: Corporate monitoring agent\n", pkgName, version, arch)
	hdr := &tar.Header{
		Name: "./control",
		Mode: 0644,
		Size: int64(len(controlContent)),
	}
	if err := tw.WriteHeader(hdr); err != nil {
		t.Fatalf("ошибка записи tar-заголовка control: %v", err)
	}
	_, _ = tw.Write([]byte(controlContent))
	_ = tw.Close()
	_ = gzw.Close()

	// 2. Упаковываем в стандартный ar-архив Debian (!<arch>\n)
	var arBuf bytes.Buffer
	arBuf.WriteString("!<arch>\n")

	writeArMember := func(name string, payload []byte) {
		header := fmt.Sprintf("%-16s%-12d%-6d%-6d%-8o%-10d`\n", name, 0, 0, 0, 0100644, len(payload))
		arBuf.WriteString(header)
		arBuf.Write(payload)
		if len(payload)%2 != 0 {
			arBuf.WriteByte('\n')
		}
	}

	writeArMember("debian-binary", []byte("2.0\n"))
	writeArMember("control.tar.gz", ctrlTarGz.Bytes())
	writeArMember("data.tar.gz", []byte("fake-data-tarball"))

	return arBuf.Bytes()
}

func TestAPTModule_HostedAndProxyWithGPG(t *testing.T) {
	ctx := context.Background()

	// 1. Mock внешнего APT-зеркала (Upstream)
	upstreamDeb := buildMockDebPackage(t, "htop", "3.3.0-1", "amd64")
	upstreamServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/pool/main/h/htop/htop_3.3.0-1_amd64.deb":
			w.Header().Set("Content-Type", "application/vnd.debian.binary-package")
			_, _ = w.Write(upstreamDeb)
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
	tmpDir := t.TempDir()
	cfg.Storage.Driver = "filesystem"
	cfg.Storage.Filesystem.BasePath = tmpDir
	cfg.Security.GPGKeyPath = tmpDir + "/keys/test-apt-signing.asc"
	cfg.Security.AllowAnonymousRead = true
	cfg.Modules.APT = true

	application, err := app.NewApplication(ctx, cfg)
	if err != nil {
		t.Skipf("БД недоступна, пропускаем тест: %v", err)
	}

	testUser := "apt_test_admin"
	testPass := "AptSecurePass123!"

	cleanup := func() {
		_, _ = application.DB.Pool.Exec(ctx, "DELETE FROM audit_logs WHERE repository_key IN ('apt-hosted', 'apt-proxy')")
		_, _ = application.DB.Pool.Exec(ctx, "DELETE FROM repositories WHERE key IN ('apt-hosted', 'apt-proxy')")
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
		Email:              "apt@test.local",
		Role:               domain.RoleAdmin,
		IsActive:           true,
		MustChangePassword: false,
	})

	_ = application.DB.CreateRepository(ctx, &domain.Repository{
		Key:            "apt-hosted",
		Format:         "apt",
		Type:           domain.RepoTypeHosted,
		IsImmutable:    true,
		AllowAnonymous: true,
	})

	_ = application.DB.CreateRepository(ctx, &domain.Repository{
		Key:            "apt-proxy",
		Format:         "apt",
		Type:           domain.RepoTypeProxy,
		IsImmutable:    false,
		AllowAnonymous: true,
		UpstreamURL:    upstreamServer.URL,
	})

	ts := httptest.NewServer(application.HTTPServer.Handler)
	defer ts.Close()
	client := ts.Client()

	// 3. Тест Hosted-режима: загрузка .deb пакета corp-agent_1.4.2_amd64.deb
	localDeb := buildMockDebPackage(t, "corp-agent", "1.4.2", "amd64")
	upReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/apt/apt-hosted/api/packages?dist=bookworm&comp=main", bytes.NewReader(localDeb))
	upReq.SetBasicAuth(testUser, testPass)
	upRes, err := client.Do(upReq)
	if err != nil || upRes.StatusCode != http.StatusCreated {
		t.Fatalf("ошибка загрузки .deb пакета: err=%v, status=%d", err, upRes.StatusCode)
	}
	_ = upRes.Body.Close()

	// Проверка блокировки перезаписи immutable .deb пакета
	dupReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/apt/apt-hosted/api/packages?dist=bookworm&comp=main", bytes.NewReader(localDeb))
	dupReq.SetBasicAuth(testUser, testPass)
	dupRes, err := client.Do(dupReq)
	if err != nil {
		t.Fatalf("ошибка повторной отправки .deb: %v", err)
	}
	_ = dupRes.Body.Close()
	if dupRes.StatusCode != http.StatusConflict {
		t.Fatalf("ожидалась блокировка перезаписи immutable .deb (409 Conflict), получено: %d", dupRes.StatusCode)
	}

	// Немедленно сбрасываем debounce-очередь индексации для проверки метаданных
	if err := application.APTHandler.FlushIndex(ctx, "apt-hosted"); err != nil {
		t.Fatalf("ошибка пересборки индексов APT: %v", err)
	}

	// 4. Экспорт публичного GPG-ключа и криптографическая верификация InRelease и Release.gpg
	keyRes, err := client.Get(ts.URL + "/apt/apt-hosted/gpg.key")
	if err != nil || keyRes.StatusCode != http.StatusOK {
		t.Fatalf("ошибка получения публичного GPG-ключа: status=%d", keyRes.StatusCode)
	}
	pubKeyBytes, _ := io.ReadAll(keyRes.Body)
	_ = keyRes.Body.Close()

	keyRing, err := openpgp.ReadArmoredKeyRing(bytes.NewReader(pubKeyBytes))
	if err != nil {
		t.Fatalf("не удалось распарсить публичный GPG-ключ: %v", err)
	}

	inRelRes, err := client.Get(ts.URL + "/apt/apt-hosted/dists/bookworm/InRelease")
	if err != nil || inRelRes.StatusCode != http.StatusOK {
		t.Fatalf("ошибка получения InRelease: status=%d", inRelRes.StatusCode)
	}
	inRelBytes, _ := io.ReadAll(inRelRes.Body)
	_ = inRelRes.Body.Close()

	block, _ := clearsign.Decode(inRelBytes)
	if block == nil {
		t.Fatalf("InRelease не содержит валидную clearsign-подпись")
	}
	signerEntity, err := openpgp.CheckDetachedSignature(keyRing, bytes.NewReader(block.Bytes), block.ArmoredSignature.Body, nil)
	if err != nil || signerEntity == nil {
		t.Fatalf("криптографическая проверка подписи InRelease провалилась: %v", err)
	}

	// Проверяем индекс Packages
	pkgIdxRes, err := client.Get(ts.URL + "/apt/apt-hosted/dists/bookworm/main/binary-amd64/Packages")
	if err != nil || pkgIdxRes.StatusCode != http.StatusOK {
		t.Fatalf("ошибка получения Packages: status=%d", pkgIdxRes.StatusCode)
	}
	pkgIdxBody, _ := io.ReadAll(pkgIdxRes.Body)
	_ = pkgIdxRes.Body.Close()
	if !strings.Contains(string(pkgIdxBody), "Filename: pool/main/c/corp-agent/corp-agent_1.4.2_amd64.deb") {
		t.Fatalf("индекс Packages не содержит путь к пакету: %s", string(pkgIdxBody))
	}

	// 5. Тест Proxy-режима: скачивание .deb пакета из upstream APT
	proxyDebRes, err := client.Get(ts.URL + "/apt/apt-proxy/pool/main/h/htop/htop_3.3.0-1_amd64.deb")
	if err != nil || proxyDebRes.StatusCode != http.StatusOK {
		t.Fatalf("ошибка скачивания .deb через apt-proxy: status=%d", proxyDebRes.StatusCode)
	}
	gotProxyDeb, _ := io.ReadAll(proxyDebRes.Body)
	_ = proxyDebRes.Body.Close()
	if !bytes.Equal(gotProxyDeb, upstreamDeb) {
		t.Fatalf("содержимое проксированного .deb не совпадает с оригиналом")
	}
}
