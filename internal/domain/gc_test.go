package domain_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"artifact-registry/internal/config"
	"artifact-registry/internal/domain"
	"artifact-registry/internal/infrastructure/database"
	"artifact-registry/internal/infrastructure/storage"
)

func TestGarbageCollector_MarkAndSweepWithGracePeriod(t *testing.T) {
	ctx := context.Background()

	cfg, err := config.Load("../../configs/config.yaml")
	if err != nil {
		t.Fatalf("не удалось загрузить конфиг: %v", err)
	}

	db, err := database.NewPostgresDB(ctx, cfg.Database)
	if err != nil {
		t.Skipf("БД недоступна, пропускаем тест GC: %v", err)
	}

	tmpDir := t.TempDir()
	store, err := storage.NewFilesystemStore(tmpDir)
	if err != nil {
		db.Pool.Close()
		t.Fatalf("ошибка создания хранилища: %v", err)
	}

	cleanup := func() {
		_, _ = db.Pool.Exec(ctx, "DELETE FROM repositories WHERE key = 'gc-test-repo'")
		_, _ = db.Pool.Exec(ctx, "DELETE FROM artifacts WHERE id NOT IN (SELECT artifact_id FROM repository_artifacts)")
	}
	cleanup()
	defer func() {
		cleanup()
		db.Pool.Close()
	}()

	_ = db.CreateRepository(ctx, &domain.Repository{
		Key:            "gc-test-repo",
		Format:         "raw",
		Type:           domain.RepoTypeHosted,
		IsImmutable:    false,
		AllowAnonymous: true,
	})

	engine := domain.NewRepositoryEngine(db, store)

	// 1. Загружаем живой артефакт через движок (на него есть ссылка в repository_artifacts)
	livePayload := []byte("active-production-artifact-content")
	liveArt, err := engine.UploadArtifact(ctx, "gc-test-repo", "releases/app-1.0.bin", bytes.NewReader(livePayload), "")
	if err != nil {
		t.Fatalf("ошибка загрузки живого артефакта: %v", err)
	}

	// 2. Записываем "висячий" блоб напрямую в BlobStore (без привязки к репозиторию)
	orphanPayload := []byte("unreferenced-dangling-blob-content")
	orphanSHA, _, _, err := store.Put(ctx, bytes.NewReader(orphanPayload), "")
	if err != nil {
		t.Fatalf("ошибка записи висячего блоба: %v", err)
	}

	gc := domain.NewGarbageCollector(db, store, 1*time.Hour)

	// 3. Запуск с защитным окном 1 час: свежий висячий блоб должен быть пропущен
	resGrace, err := gc.Run(ctx, false, 1*time.Hour)
	if err != nil {
		t.Fatalf("ошибка выполнения GC (grace period): %v", err)
	}
	if resGrace.DeletedBlobs != 0 || resGrace.SkippedRecent != 1 {
		t.Fatalf("ожидался пропуск свежего блоба (Deleted=0, Skipped=1), получено: %+v", resGrace)
	}

	// Искусственно состариваем mtime висячего блоба на 2 часа назад
	orphanFilePath := filepath.Join(tmpDir, "sha256", orphanSHA[:2], orphanSHA)
	pastTime := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(orphanFilePath, pastTime, pastTime); err != nil {
		t.Fatalf("ошибка изменения mtime файла: %v", err)
	}

	// 4. Пробный прогон (DryRun = true): должен обнаружить 1 кандидата, но не удалять файл
	resDry, err := gc.Run(ctx, true, 1*time.Hour)
	if err != nil {
		t.Fatalf("ошибка выполнения GC (dry-run): %v", err)
	}
	if resDry.DeletedBlobs != 1 || resDry.ReclaimedBytes != int64(len(orphanPayload)) {
		t.Fatalf("ожидался 1 кандидат на удаление в dry-run, получено: %+v", resDry)
	}
	if exists, _ := store.Exists(ctx, orphanSHA); !exists {
		t.Fatalf("в режиме dry-run физический файл не должен удаляться")
	}

	// 5. Реальная очистка (DryRun = false): висячий блоб удаляется, живой артефакт сохраняется
	resReal, err := gc.Run(ctx, false, 1*time.Hour)
	if err != nil {
		t.Fatalf("ошибка выполнения GC (real sweep): %v", err)
	}
	if resReal.DeletedBlobs != 1 {
		t.Fatalf("ожидалось удаление 1 висячего блоба, получено: %+v", resReal)
	}
	if exists, _ := store.Exists(ctx, orphanSHA); exists {
		t.Fatalf("висячий блоб %s должен быть физически удален", orphanSHA)
	}
	if exists, _ := store.Exists(ctx, liveArt.SHA256); !exists {
		t.Fatalf("живой артефакт %s был ошибочно удален сборщиком мусора!", liveArt.SHA256)
	}
}
