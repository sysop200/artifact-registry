package domain_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"testing"

	"artifact-registry/internal/config"
	"artifact-registry/internal/domain"
	"artifact-registry/internal/infrastructure/database"
	"artifact-registry/internal/infrastructure/storage"
)

func TestRepositoryEngine_LifecycleAndImmutability(t *testing.T) {
	ctx := context.Background()

	// 1. Подключаемся к тестовой БД из конфига
	cfg, err := config.Load("../../configs/config.yaml")
	if err != nil {
		t.Fatalf("не удалось загрузить конфиг: %v", err)
	}

	db, err := database.NewPostgresDB(ctx, cfg.Database)
	if err != nil {
		t.Skipf("БД недоступна, пропускаем интеграционный тест: %v", err)
	}
	defer db.Pool.Close()

	// 2. Создаем временное изолированное хранилище блобов для теста
	tempBlobDir := t.TempDir()
	blobStore, err := storage.NewFilesystemStore(tempBlobDir)
	if err != nil {
		t.Fatalf("ошибка создания FilesystemStore: %v", err)
	}

	engine := domain.NewRepositoryEngine(db, blobStore)

	// 3. Создаем тестовый immutable-репозиторий
	repoKey := "test-immutable-repo"
	_, _ = db.Pool.Exec(ctx, "DELETE FROM repositories WHERE key = $1", repoKey)

	err = db.CreateRepository(ctx, &domain.Repository{
		Key:         repoKey,
		Format:      "raw",
		Type:        domain.RepoTypeHosted,
		IsImmutable: true,
	})
	if err != nil {
		t.Fatalf("ошибка создания репозитория: %v", err)
	}
	defer func() {
		_, _ = db.Pool.Exec(ctx, "DELETE FROM repositories WHERE key = $1", repoKey)
	}()

	// 4. Первая загрузка артефакта (ожидается успех)
	payload := []byte("binary-artifact-content-v1.0.0")
	artifactPath := "releases/app-1.0.0.bin"

	art, err := engine.UploadArtifact(ctx, repoKey, artifactPath, bytes.NewReader(payload), "")
	if err != nil {
		t.Fatalf("первая загрузка завершилась ошибкой: %v", err)
	}
	if art.SizeBytes != int64(len(payload)) {
		t.Errorf("неверный размер: ожидалось %d, получено %d", len(payload), art.SizeBytes)
	}

	// 5. Повторная загрузка по тому же пути в immutable-репозиторий (ожидается блокировка)
	_, err = engine.UploadArtifact(ctx, repoKey, artifactPath, bytes.NewReader([]byte("malicious-payload")), "")
	if !errors.Is(err, domain.ErrArtifactAlreadyExists) {
		t.Fatalf("ожидалась ошибка ErrArtifactAlreadyExists при перезаписи, получено: %v", err)
	}

	// 6. Скачивание и сверка содержимого
	reader, downloadedArt, err := engine.DownloadArtifact(ctx, repoKey, artifactPath)
	if err != nil {
		t.Fatalf("ошибка скачивания артефакта: %v", err)
	}
	defer reader.Close()

	downloadedBytes, err := io.ReadAll(reader)
	if err != nil {
		t.Fatalf("ошибка чтения потока: %v", err)
	}
	if !bytes.Equal(payload, downloadedBytes) {
		t.Errorf("содержимое скачанного файла не совпадает с оригиналом")
	}
	if downloadedArt.SHA256 != art.SHA256 {
		t.Errorf("SHA-256 не совпадает")
	}
}
