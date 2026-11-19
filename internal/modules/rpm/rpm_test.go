package rpm_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/binary"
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
)

func buildMockRPMPackage(t *testing.T, name, version, release, arch, summary string) []byte {
	t.Helper()

	var buf bytes.Buffer

	// 1. Бинарный Lead (96 байт)
	lead := make([]byte, 96)
	binary.BigEndian.PutUint32(lead[0:4], 0xedabeedb)
	lead[4] = 3 // major version
	buf.Write(lead)

	// 2. Минимальный Signature Header (0 записей, 0 байт хранилища)
	var sigHdr [16]byte
	binary.BigEndian.PutUint32(sigHdr[0:4], 0x8eade801)
	buf.Write(sigHdr[:])

	// 3. Основной Immutable Header с 5 строковыми тегами
	type tagEntry struct {
		tag uint32
		val string
	}
	tags := []tagEntry{
		{1000, name},
		{1001, version},
		{1002, release},
		{1004, summary},
		{1022, arch},
	}

	var store bytes.Buffer
	var index bytes.Buffer
	for _, tg := range tags {
		off := uint32(store.Len())
		store.WriteString(tg.val)
		store.WriteByte(0)

		var rec [16]byte
		binary.BigEndian.PutUint32(rec[0:4], tg.tag)
		binary.BigEndian.PutUint32(rec[4:8], 6) // STRING type
		binary.BigEndian.PutUint32(rec[8:12], off)
		binary.BigEndian.PutUint32(rec[12:16], 1)
		index.Write(rec[:])
	}

	var mainHdr [16]byte
	binary.BigEndian.PutUint32(mainHdr[0:4], 0x8eade801)
	binary.BigEndian.PutUint32(mainHdr[8:12], uint32(len(tags)))
	binary.BigEndian.PutUint32(mainHdr[12:16], uint32(store.Len()))
	buf.Write(mainHdr[:])
	buf.Write(index.Bytes())
	buf.Write(store.Bytes())

	// 4. Полезная нагрузка cpio.gz
	buf.WriteString("fake-rpm-cpio-payload")
	return buf.Bytes()
}

func TestRPMModule_HostedAndProxyWithGPG(t *testing.T) {
	ctx := context.Background()

	// 1. Mock внешнего RPM-репозитория (Upstream)
	upstreamRPM := buildMockRPMPackage(t, "nginx-exporter", "1.3.0", "1.el9", "x86_64", "Prometheus exporter for Nginx")
	upstreamServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/packages/nginx-exporter-1.3.0-1.el9.x86_64.rpm":
			w.Header().Set("Content-Type", "application/x-rpm")
			_, _ = w.Write(upstreamRPM)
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
	cfg.Security.GPGKeyPath = tmpDir + "/keys/test-rpm-signing.asc"
	cfg.Security.AllowAnonymousRead = true
	cfg.Modules.RPM = true

	application, err := app.NewApplication(ctx, cfg)
	if err != nil {
		t.Skipf("БД недоступна, пропускаем тест: %v", err)
	}

	testUser := "rpm_test_admin"
	testPass := "RpmSecurePass123!"

	cleanup := func() {
		_, _ = application.DB.Pool.Exec(ctx, "DELETE FROM audit_logs WHERE repository_key IN ('rpm-hosted', 'rpm-proxy')")
		_, _ = application.DB.Pool.Exec(ctx, "DELETE FROM repositories WHERE key IN ('rpm-hosted', 'rpm-proxy')")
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
		Email:              "rpm@test.local",
		Role:               domain.RoleAdmin,
		IsActive:           true,
		MustChangePassword: false,
	})

	_ = application.DB.CreateRepository(ctx, &domain.Repository{
		Key:            "rpm-hosted",
		Format:         "rpm",
		Type:           domain.RepoTypeHosted,
		IsImmutable:    true,
		AllowAnonymous: true,
	})

	_ = application.DB.CreateRepository(ctx, &domain.Repository{
		Key:            "rpm-proxy",
		Format:         "rpm",
		Type:           domain.RepoTypeProxy,
		IsImmutable:    false,
		AllowAnonymous: true,
		UpstreamURL:    upstreamServer.URL,
	})

	ts := httptest.NewServer(application.HTTPServer.Handler)
	defer ts.Close()
	client := ts.Client()

	// 3. Тест Hosted-режима: загрузка .rpm пакета corp-cli-2.0.1-1.el9.x86_64.rpm
	localRPM := buildMockRPMPackage(t, "corp-cli", "2.0.1", "1.el9", "x86_64", "Corporate CLI tool")
	upReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/rpm/rpm-hosted/api/packages", bytes.NewReader(localRPM))
	upReq.SetBasicAuth(testUser, testPass)
	upRes, err := client.Do(upReq)
	if err != nil || upRes.StatusCode != http.StatusCreated {
		t.Fatalf("ошибка загрузки .rpm пакета: err=%v, status=%d", err, upRes.StatusCode)
	}
	_ = upRes.Body.Close()

	// Проверка блокировки перезаписи immutable .rpm пакета
	dupReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/rpm/rpm-hosted/api/packages", bytes.NewReader(localRPM))
	dupReq.SetBasicAuth(testUser, testPass)
	dupRes, err := client.Do(dupReq)
	if err != nil {
		t.Fatalf("ошибка повторной отправки .rpm: %v", err)
	}
	_ = dupRes.Body.Close()
	if dupRes.StatusCode != http.StatusConflict {
		t.Fatalf("ожидалась блокировка перезаписи immutable .rpm (409 Conflict), получено: %d", dupRes.StatusCode)
	}

	// Синхронно пересобираем метаданные repodata/
	if err := application.RPMHandler.FlushIndex(ctx, "rpm-hosted"); err != nil {
		t.Fatalf("ошибка пересборки repodata: %v", err)
	}

	// 4. Криптографическая проверка подписи repomd.xml.asc через публичный ключ /rpm/rpm-hosted/gpg.key
	keyRes, err := client.Get(ts.URL + "/rpm/rpm-hosted/gpg.key")
	if err != nil || keyRes.StatusCode != http.StatusOK {
		t.Fatalf("ошибка получения GPG-ключа RPM: status=%d", keyRes.StatusCode)
	}
	pubKeyBytes, _ := io.ReadAll(keyRes.Body)
	_ = keyRes.Body.Close()

	keyRing, err := openpgp.ReadArmoredKeyRing(bytes.NewReader(pubKeyBytes))
	if err != nil {
		t.Fatalf("не удалось распарсить GPG-ключ: %v", err)
	}

	repomdRes, err := client.Get(ts.URL + "/rpm/rpm-hosted/repodata/repomd.xml")
	if err != nil || repomdRes.StatusCode != http.StatusOK {
		t.Fatalf("ошибка получения repomd.xml: status=%d", repomdRes.StatusCode)
	}
	repomdBytes, _ := io.ReadAll(repomdRes.Body)
	_ = repomdRes.Body.Close()

	ascRes, err := client.Get(ts.URL + "/rpm/rpm-hosted/repodata/repomd.xml.asc")
	if err != nil || ascRes.StatusCode != http.StatusOK {
		t.Fatalf("ошибка получения repomd.xml.asc: status=%d", ascRes.StatusCode)
	}
	ascBytes, _ := io.ReadAll(ascRes.Body)
	_ = ascRes.Body.Close()

	signerEntity, err := openpgp.CheckArmoredDetachedSignature(keyRing, bytes.NewReader(repomdBytes), bytes.NewReader(ascBytes), nil)
	if err != nil || signerEntity == nil {
		t.Fatalf("проверка отсоединенной GPG-подписи repomd.xml.asc провалилась: %v", err)
	}

	// Проверяем содержимое primary.xml.gz
	primRes, err := client.Get(ts.URL + "/rpm/rpm-hosted/repodata/primary.xml.gz")
	if err != nil || primRes.StatusCode != http.StatusOK {
		t.Fatalf("ошибка получения primary.xml.gz: status=%d", primRes.StatusCode)
	}
	gzr, err := gzip.NewReader(primRes.Body)
	if err != nil {
		t.Fatalf("ошибка распаковки primary.xml.gz: %v", err)
	}
	primXML, _ := io.ReadAll(gzr)
	_ = gzr.Close()
	_ = primRes.Body.Close()
	if !strings.Contains(string(primXML), `packages/corp-cli-2.0.1-1.el9.x86_64.rpm`) {
		t.Fatalf("primary.xml.gz не содержит запись о загруженном пакете: %s", string(primXML))
	}

	// 5. Тест Proxy-режима: скачивание .rpm пакета из upstream
	proxyRPMRes, err := client.Get(ts.URL + "/rpm/rpm-proxy/packages/nginx-exporter-1.3.0-1.el9.x86_64.rpm")
	if err != nil || proxyRPMRes.StatusCode != http.StatusOK {
		t.Fatalf("ошибка скачивания .rpm через rpm-proxy: status=%d", proxyRPMRes.StatusCode)
	}
	gotProxyRPM, _ := io.ReadAll(proxyRPMRes.Body)
	_ = proxyRPMRes.Body.Close()
	if !bytes.Equal(gotProxyRPM, upstreamRPM) {
		t.Fatalf("содержимое проксированного .rpm не совпадает с оригиналом")
	}
}
