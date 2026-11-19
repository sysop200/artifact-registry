package domain

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sync"
	"time"

	"artifact-registry/internal/infrastructure/storage"
)

// ErrGCAlreadyRunning возвращается при попытке запустить сборку мусора, когда процесс уже выполняется.
var ErrGCAlreadyRunning = errors.New("сборка мусора уже выполняется")

// GCStore определяет методы БД, необходимые сборщику мусора.
type GCStore interface {
	TryAcquireGCLock(ctx context.Context) (bool, error)
	ReleaseGCLock(ctx context.Context)
	GetReferencedBlobDigests(ctx context.Context) (map[string]struct{}, error)
	DeleteOrphanArtifactRecords(ctx context.Context, sha256List []string) (int64, error)
}

// GCResult содержит детальный отчет о выполненном прогоне сборщика мусора.
type GCResult struct {
	StartedAt        time.Time `json:"started_at"`
	FinishedAt       time.Time `json:"finished_at"`
	Duration         string    `json:"duration"`
	DryRun           bool      `json:"dry_run"`
	GracePeriod      string    `json:"grace_period"`
	TotalBlobs       int       `json:"total_blobs"`
	ReferencedBlobs  int       `json:"referenced_blobs"`
	SkippedRecent    int       `json:"skipped_recent"`
	DeletedBlobs     int       `json:"deleted_blobs"`
	ReclaimedBytes   int64     `json:"reclaimed_bytes"`
	DeletedDBRecords int64     `json:"deleted_db_records"`
	Errors           []string  `json:"errors,omitempty"`
}

// GarbageCollector управляет периодической и ручной очисткой неиспользуемых блобов.
type GarbageCollector struct {
	db          GCStore
	blobStore   storage.BlobStore
	gracePeriod time.Duration

	runMu      sync.Mutex
	isRunning  bool
	lastResult *GCResult

	stopCh chan struct{}
	wg     sync.WaitGroup
}

// NewGarbageCollector создает экземпляр сборщика мусора с заданным защитным окном.
func NewGarbageCollector(db GCStore, blobStore storage.BlobStore, gracePeriod time.Duration) *GarbageCollector {
	if gracePeriod < 0 {
		gracePeriod = 24 * time.Hour
	}
	return &GarbageCollector{
		db:          db,
		blobStore:   blobStore,
		gracePeriod: gracePeriod,
		stopCh:      make(chan struct{}),
	}
}

// StartScheduler запускает фоновый цикл сборки мусора с заданным интервалом.
func (gc *GarbageCollector) StartScheduler(interval time.Duration) {
	if interval <= 0 {
		return
	}
	gc.wg.Add(1)
	go func() {
		defer gc.wg.Done()
		ticker := time.NewTicker(interval)
		defer ticker.Stop()

		for {
			select {
			case <-gc.stopCh:
				return
			case <-ticker.C:
				ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
				res, err := gc.Run(ctx, false, gc.gracePeriod)
				cancel()
				if err != nil {
					if !errors.Is(err, ErrGCAlreadyRunning) {
						log.Printf("[GC] Ошибка плановой сборки мусора: %v", err)
					}
					continue
				}
				log.Printf("[GC] Плановая очистка завершена: удалено блобов=%d, освобождено=%d байт", res.DeletedBlobs, res.ReclaimedBytes)
			}
		}
	}()
}

// Stop корректно останавливает фоновый планировщик GC.
func (gc *GarbageCollector) Stop() {
	select {
	case <-gc.stopCh:
	default:
		close(gc.stopCh)
	}
	gc.wg.Wait()
}

// LastResult возвращает отчет о последнем выполненном прогоне GC.
func (gc *GarbageCollector) LastResult() *GCResult {
	gc.runMu.Lock()
	defer gc.runMu.Unlock()
	return gc.lastResult
}

// Run выполняет двухфазный Mark-and-Sweep проход по хранилищу блобов.
func (gc *GarbageCollector) Run(ctx context.Context, dryRun bool, overrideGrace ...time.Duration) (*GCResult, error) {
	gc.runMu.Lock()
	if gc.isRunning {
		gc.runMu.Unlock()
		return nil, ErrGCAlreadyRunning
	}
	gc.isRunning = true
	gc.runMu.Unlock()

	defer func() {
		gc.runMu.Lock()
		gc.isRunning = false
		gc.runMu.Unlock()
	}()

	locked, err := gc.db.TryAcquireGCLock(ctx)
	if err != nil {
		return nil, err
	}
	if !locked {
		return nil, ErrGCAlreadyRunning
	}
	defer gc.db.ReleaseGCLock(ctx)

	grace := gc.gracePeriod
	if len(overrideGrace) > 0 && overrideGrace[0] >= 0 {
		grace = overrideGrace[0]
	}

	startedAt := time.Now().UTC()

	// Фаза 1 (MARK): собираем все живые ссылки из всех таблиц репозиториев
	referenced, err := gc.db.GetReferencedBlobDigests(ctx)
	if err != nil {
		return nil, fmt.Errorf("mark phase failed: %w", err)
	}

	// Получаем список всех физических блобов в CAS-хранилище
	blobs, err := gc.blobStore.ListBlobs(ctx)
	if err != nil {
		return nil, fmt.Errorf("list physical blobs failed: %w", err)
	}

	res := &GCResult{
		StartedAt:       startedAt,
		DryRun:          dryRun,
		GracePeriod:     grace.String(),
		TotalBlobs:      len(blobs),
		ReferencedBlobs: len(referenced),
	}

	cutoffTime := time.Now().Add(-grace)
	var deletedDigests []string

	// Фаза 2 (SWEEP): удаляем неиспользуемые блобы старше защитного окна
	for _, b := range blobs {
		if _, isAlive := referenced[b.SHA256]; isAlive {
			continue
		}

		// Защита от гонки с параллельными загрузками: пропускаем свежие файлы
		if grace > 0 && b.ModTime.After(cutoffTime) {
			res.SkippedRecent++
			continue
		}

		if !dryRun {
			if delErr := gc.blobStore.Delete(ctx, b.SHA256); delErr != nil {
				res.Errors = append(res.Errors, fmt.Sprintf("%s: %v", b.SHA256, delErr))
				continue
			}
		}

		res.DeletedBlobs++
		res.ReclaimedBytes += b.Size
		deletedDigests = append(deletedDigests, b.SHA256)
	}

	if !dryRun && len(deletedDigests) > 0 {
		if affected, dbErr := gc.db.DeleteOrphanArtifactRecords(ctx, deletedDigests); dbErr == nil {
			res.DeletedDBRecords = affected
		} else {
			res.Errors = append(res.Errors, fmt.Sprintf("db cleanup: %v", dbErr))
		}
	}

	res.FinishedAt = time.Now().UTC()
	res.Duration = res.FinishedAt.Sub(res.StartedAt).Round(time.Millisecond).String()

	gc.runMu.Lock()
	gc.lastResult = res
	gc.runMu.Unlock()

	return res, nil
}
