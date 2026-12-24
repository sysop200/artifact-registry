package mirror

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"artifact-registry/internal/blobstore"
	"artifact-registry/internal/database"
	"artifact-registry/internal/events"
	"artifact-registry/internal/httpclient"
	"artifact-registry/internal/repository"
	"artifact-registry/internal/search"

	"github.com/google/uuid"
)

const (
	minDiskHeadroomBytes int64 = 128 << 20 // 128 MiB минимальный резерв на диске
	maxConcurrentSyncs         = 2         // максимум одновременных синхронизаций разных зеркал
)

type activeRun struct {
	runID           uuid.UUID
	cancel          context.CancelFunc
	done            chan struct{}
	startedAt       time.Time
	phase           atomic.Value // string
	totalPackages   atomic.Int64
	toDownload      atomic.Int64
	downloaded      atomic.Int64
	skipped         atomic.Int64
	pruned          atomic.Int64
	failedCount     atomic.Int64
	totalBytes      atomic.Int64
	downloadedBytes atomic.Int64
	availableBytes  atomic.Int64
}

// Service координирует Dry-Run оценку и фоновую синхронизацию mirroring-репозиториев (RPM / APT).
type Service struct {
	db         *database.DB
	rt         *repository.PluginRuntime
	blobMgr    *blobstore.Manager
	httpClient *httpclient.Client
	searchSvc  *search.Service
	bus        *events.Bus
	logger     *slog.Logger

	mu      sync.RWMutex
	drivers map[string]Driver
	active  map[uuid.UUID]*activeRun
}

func NewService(
	db *database.DB,
	rt *repository.PluginRuntime,
	blobMgr *blobstore.Manager,
	httpClient *httpclient.Client,
	searchSvc *search.Service,
	bus *events.Bus,
	logger *slog.Logger,
) *Service {
	return &Service{
		db:         db,
		rt:         rt,
		blobMgr:    blobMgr,
		httpClient: httpClient,
		searchSvc:  searchSvc,
		bus:        bus,
		logger:     logger,
		drivers:    make(map[string]Driver),
		active:     make(map[uuid.UUID]*activeRun),
	}
}

func (s *Service) RegisterDriver(d Driver) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.drivers[strings.ToLower(d.Format())] = d
}

func (s *Service) getDriver(format string) (Driver, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	d, ok := s.drivers[strings.ToLower(format)]
	return d, ok
}

// RecoverInterruptedRuns переводит зависшие после рестарта сервера запуски в статус failed (с жёстким таймаутом 5с, чтобы не задерживать readyz).
func (s *Service) RecoverInterruptedRuns(ctx context.Context) {
	rctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	tag, err := s.db.Pool.Exec(rctx, `
		UPDATE mirror_sync_runs
		SET status = 'failed',
		    phase = 'interrupted',
		    error_message = 'синхронизация прервана перезапуском сервера',
		    finished_at = NOW()
		WHERE status = 'running'
	`)
	if err != nil {
		s.logger.Warn("failed to recover interrupted mirror runs", "error", err)
		return
	}
	if tag.RowsAffected() > 0 {
		s.logger.Info("recovered interrupted mirror sync runs", "count", tag.RowsAffected())
	}
}

// StopAll отменяет все активные синхронизации при graceful shutdown.
func (s *Service) StopAll(ctx context.Context) {
	s.mu.RLock()
	list := make([]*activeRun, 0, len(s.active))
	for _, ar := range s.active {
		list = append(list, ar)
	}
	s.mu.RUnlock()

	for _, ar := range list {
		ar.cancel()
	}
	for _, ar := range list {
		select {
		case <-ar.done:
		case <-ctx.Done():
			return
		}
	}
}

func (s *Service) validateMirrorRepo(repoName string) (*repository.Repository, Driver, error) {
	repo, err := s.rt.Manager.Get(repoName)
	if err != nil {
		return nil, nil, err
	}
	if repo.Type != repository.TypeMirroring || repo.Config.Mirroring == nil {
		return nil, nil, ErrNotMirroringRepo
	}
	drv, ok := s.getDriver(repo.Format)
	if !ok {
		return nil, nil, ErrUnsupportedMirrorFormat
	}
	if err := ValidateFilters(repo.Config.Mirroring); err != nil {
		return nil, nil, err
	}
	return repo, drv, nil
}

func (s *Service) newFetcher(ctx context.Context, repo *repository.Repository) (*Fetcher, error) {
	cfg := repo.Config.Mirroring
	pass, err := s.rt.Manager.GetMirrorPassword(ctx, repo)
	if err != nil {
		return nil, fmt.Errorf("load mirror credentials: %w", err)
	}
	return NewFetcher(s.httpClient, cfg.AuthType, cfg.Username, pass, cfg.MaxBandwidthMBps), nil
}

type localAssetInfo struct {
	ID     uuid.UUID
	Path   string
	Kind   string
	SHA256 string
	SHA1   string
}

func (s *Service) loadLocalAssets(ctx context.Context, repoID uuid.UUID) (map[string]localAssetInfo, error) {
	rows, err := s.db.Pool.Query(ctx, `
		SELECT a.id, a.path, a.kind,
		       COALESCE(ab.checksums->>'sha256', ''),
		       COALESCE(ab.checksums->>'sha1', '')
		FROM assets a
		LEFT JOIN asset_blobs ab ON ab.id = a.asset_blob_id
		WHERE a.repository_id = $1
	`, repoID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make(map[string]localAssetInfo)
	for rows.Next() {
		var info localAssetInfo
		if err := rows.Scan(&info.ID, &info.Path, &info.Kind, &info.SHA256, &info.SHA1); err != nil {
			return nil, err
		}
		out[info.Path] = info
	}
	return out, rows.Err()
}

func isMetadataKind(kind string) bool {
	return kind == "metadata" || strings.HasSuffix(kind, "_metadata")
}

func isPackageCached(local map[string]localAssetInfo, e PackageEntry) bool {
	existing, ok := local[e.Path]
	if !ok {
		return false
	}
	if e.SHA256 != "" && existing.SHA256 != "" {
		return strings.EqualFold(e.SHA256, existing.SHA256)
	}
	if e.SHA1 != "" && existing.SHA1 != "" {
		return strings.EqualFold(e.SHA1, existing.SHA1)
	}
	return true
}

func (s *Service) checkDiskAndQuota(ctx context.Context, repo *repository.Repository, neededBytes int64) (availBytes int64, enough bool, warning string) {
	bs, err := s.blobMgr.Get(repo.BlobStoreName)
	if err != nil {
		return 0, true, ""
	}
	m, err := bs.Metrics(ctx)
	if err != nil || m == nil {
		return 0, true, ""
	}
	availBytes = m.AvailableBytes
	enough = true

	if availBytes > 0 && neededBytes+minDiskHeadroomBytes > availBytes {
		enough = false
		warning = fmt.Sprintf("недостаточно места на диске BlobStore «%s»: требуется ~%.1f МБ, доступно %.1f МБ",
			repo.BlobStoreName, float64(neededBytes)/(1024*1024), float64(availBytes)/(1024*1024))
	}

	if qs, qErr := bs.QuotaStatus(ctx); qErr == nil && qs != nil {
		if qs.IsViolation {
			enough = false
			warning = "квота BlobStore уже превышена: " + qs.Message
		} else if qs.LimitBytes > 0 && qs.QuotaType == "spaceUsedQuota" && qs.CurrentBytes+neededBytes > qs.LimitBytes {
			enough = false
			warning = fmt.Sprintf("загрузка превысит квоту BlobStore «%s» (лимит %.1f МБ)",
				repo.BlobStoreName, float64(qs.LimitBytes)/(1024*1024))
		}
	}
	return availBytes, enough, warning
}

// DryRun скачивает только индексные файлы upstream, применяет фильтры и рассчитывает объём загрузки.
func (s *Service) DryRun(ctx context.Context, repoName, actor string) (*DryRunResult, error) {
	repo, drv, err := s.validateMirrorRepo(repoName)
	if err != nil {
		return nil, err
	}
	fetcher, err := s.newFetcher(ctx, repo)
	if err != nil {
		return nil, err
	}

	disc, err := drv.Discover(ctx, repo, fetcher)
	if err != nil {
		s.logger.Warn("mirror dry-run discovery failed",
			"repo", repo.Name,
			"format", repo.Format,
			"remote_url", repo.Config.Mirroring.RemoteURL,
			"error", err,
		)
		return nil, err
	}
	local, err := s.loadLocalAssets(ctx, repo.ID)
	if err != nil {
		return nil, err
	}

	wantPaths := make(map[string]struct{}, len(disc.Packages))
	var (
		toDownloadCount int
		alreadyCached   int
		toDownloadBytes int64
		sample          []string
	)
	for _, pkg := range disc.Packages {
		wantPaths[pkg.Path] = struct{}{}
		if isPackageCached(local, pkg) {
			alreadyCached++
			continue
		}
		toDownloadCount++
		toDownloadBytes += pkg.Size
		if len(sample) < 20 {
			sample = append(sample, pkg.Path)
		}
	}

	var toPrune int
	if repo.Config.Mirroring.Prune {
		for path, info := range local {
			if isMetadataKind(info.Kind) {
				continue
			}
			if _, keep := wantPaths[path]; !keep {
				toPrune++
			}
		}
	}

	avail, enough, warn := s.checkDiskAndQuota(ctx, repo, toDownloadBytes)
	res := &DryRunResult{
		RepositoryName:        repo.Name,
		Format:                repo.Format,
		SigningMode:           repo.Config.Mirroring.SigningMode,
		RemoteURL:             repo.Config.Mirroring.RemoteURL,
		TotalUpstreamPackages: disc.TotalRawPackages,
		FilteredOut:           disc.FilteredOut,
		MatchingPackages:      len(disc.Packages),
		ToDownloadCount:       toDownloadCount,
		AlreadyCachedCount:    alreadyCached,
		ToPruneCount:          toPrune,
		ToDownloadBytes:       toDownloadBytes,
		AvailableBytes:        avail,
		EnoughSpace:           enough,
		Warning:               warn,
		SampleToDownload:      sample,
	}

	// Сохраняем запись Dry-Run в историю
	detailsJSON, _ := json.Marshal(map[string]any{
		"signing_mode":  repo.Config.Mirroring.SigningMode,
		"filtered_out":  disc.FilteredOut,
		"enough_space":  enough,
		"warning":       warn,
		"to_prune":      toPrune,
		"available_b":   avail,
	})
	_, _ = s.db.Pool.Exec(ctx, `
		INSERT INTO mirror_sync_runs (
			repository_id, repository_name, format, mode, trigger, triggered_by,
			status, phase, total_packages, to_download, downloaded, skipped, pruned,
			total_bytes, downloaded_bytes, details, started_at, finished_at
		) VALUES ($1,$2,$3,'dry_run','manual',$4,'completed','done',$5,$6,0,$7,$8,$9,0,$10,NOW(),NOW())
	`, repo.ID, repo.Name, repo.Format, actor, len(disc.Packages), toDownloadCount, alreadyCached, toPrune, toDownloadBytes, detailsJSON)

	return res, nil
}

// StartSync запускает фоновую синхронизацию mirroring-репозитория и сразу возвращает объект SyncRun.
func (s *Service) StartSync(ctx context.Context, repoName, trigger, actor string) (*SyncRun, error) {
	if err := s.db.Freeze.CheckWritable(); err != nil {
		return nil, err
	}
	repo, drv, err := s.validateMirrorRepo(repoName)
	if err != nil {
		return nil, err
	}
	if trigger == "" {
		trigger = "manual"
	}

	s.mu.Lock()
	if _, busy := s.active[repo.ID]; busy {
		s.mu.Unlock()
		return nil, ErrAlreadyRunning
	}
	if len(s.active) >= maxConcurrentSyncs {
		s.mu.Unlock()
		return nil, ErrTooManyConcurrentSyncs
	}

	runID := uuid.New()
	now := time.Now().UTC()
	runCtx, cancel := context.WithCancel(context.Background())
	ar := &activeRun{
		runID:     runID,
		cancel:    cancel,
		done:      make(chan struct{}),
		startedAt: now,
	}
	ar.phase.Store("fetching_index")
	s.active[repo.ID] = ar
	s.mu.Unlock()

	if _, err := s.db.Pool.Exec(ctx, `
		INSERT INTO mirror_sync_runs (
			id, repository_id, repository_name, format, mode, trigger, triggered_by,
			status, phase, started_at
		) VALUES ($1,$2,$3,$4,'sync',$5,$6,'running','fetching_index',$7)
	`, runID, repo.ID, repo.Name, repo.Format, trigger, actor, now); err != nil {
		s.mu.Lock()
		delete(s.active, repo.ID)
		s.mu.Unlock()
		cancel()
		close(ar.done)
		return nil, err
	}

	go s.executeSync(runCtx, ar, repo, drv, actor)

	return &SyncRun{
		ID:             runID,
		RepositoryID:   repo.ID,
		RepositoryName: repo.Name,
		Format:         repo.Format,
		Mode:           ModeSync,
		Trigger:        trigger,
		TriggeredBy:    actor,
		Status:         StatusRunning,
		Phase:          "fetching_index",
		Active:         true,
		StartedAt:      now,
	}, nil
}

// RunSyncBlocking запускает синхронизацию и ждёт её завершения (для Cron-задачи и тестов).
func (s *Service) RunSyncBlocking(ctx context.Context, repoName, trigger, actor string) (*SyncRun, error) {
	run, err := s.StartSync(ctx, repoName, trigger, actor)
	if err != nil {
		return nil, err
	}
	s.mu.RLock()
	ar := s.active[run.RepositoryID]
	s.mu.RUnlock()
	if ar != nil {
		select {
		case <-ar.done:
		case <-ctx.Done():
			ar.cancel()
			<-ar.done
		}
	}
	return s.GetRun(context.Background(), run.ID)
}

// StopSync отменяет выполняющуюся синхронизацию репозитория.
func (s *Service) StopSync(repoName string) error {
	repo, err := s.rt.Manager.Get(repoName)
	if err != nil {
		return err
	}
	s.mu.RLock()
	ar, ok := s.active[repo.ID]
	s.mu.RUnlock()
	if !ok {
		return ErrNotRunning
	}
	ar.cancel()
	return nil
}

func (s *Service) executeSync(ctx context.Context, ar *activeRun, repo *repository.Repository, drv Driver, actor string) {
	defer func() {
		ar.cancel()
		s.mu.Lock()
		delete(s.active, repo.ID)
		s.mu.Unlock()
		close(ar.done)
	}()

	cfg := repo.Config.Mirroring
	details := map[string]any{
		"signing_mode": cfg.SigningMode,
		"prune":        cfg.Prune,
		"remote_url":   cfg.RemoteURL,
	}

	finish := func(status, phase, errMsg string) {
		ar.phase.Store(phase)
		finAt := time.Now().UTC()
		detJSON, _ := json.Marshal(details)
		_, _ = s.db.Pool.Exec(context.Background(), `
			UPDATE mirror_sync_runs
			SET status = $2, phase = $3,
			    total_packages = $4, to_download = $5, downloaded = $6,
			    skipped = $7, pruned = $8, failed_count = $9,
			    total_bytes = $10, downloaded_bytes = $11,
			    error_message = $12, details = $13, finished_at = $14
			WHERE id = $1
		`, ar.runID, status, phase,
			int(ar.totalPackages.Load()), int(ar.toDownload.Load()), int(ar.downloaded.Load()),
			int(ar.skipped.Load()), int(ar.pruned.Load()), int(ar.failedCount.Load()),
			ar.totalBytes.Load(), ar.downloadedBytes.Load(),
			errMsg, detJSON, finAt,
		)
		s.publishProgress(repo, ar, status, errMsg)
		logAttrs := []any{
			"repo", repo.Name, "format", repo.Format, "status", status, "phase", phase,
			"downloaded", ar.downloaded.Load(), "skipped", ar.skipped.Load(),
			"pruned", ar.pruned.Load(), "failed", ar.failedCount.Load(),
		}
		if errMsg != "" {
			logAttrs = append(logAttrs, "error", errMsg)
		}
		switch {
		case status == StatusFailed:
			s.logger.Error("mirror sync failed", logAttrs...)
		case status == StatusCancelled || ar.failedCount.Load() > 0:
			s.logger.Warn("mirror sync finished with issues", logAttrs...)
		default:
			s.logger.Info("mirror sync finished", logAttrs...)
		}
	}

	fetcher, err := s.newFetcher(ctx, repo)
	if err != nil {
		finish(StatusFailed, "fetching_index", err.Error())
		return
	}

	// 1. Получение и разбор индексов upstream
	ar.phase.Store("fetching_index")
	s.publishProgress(repo, ar, StatusRunning, "")
	disc, err := drv.Discover(ctx, repo, fetcher)
	if err != nil {
		if errors.Is(err, context.Canceled) || ctx.Err() != nil {
			finish(StatusCancelled, "cancelled", "синхронизация отменена пользователем")
			return
		}
		finish(StatusFailed, "fetching_index", err.Error())
		return
	}
	details["total_upstream"] = disc.TotalRawPackages
	details["filtered_out"] = disc.FilteredOut

	// 2. Инкрементальный diff с локальной БД
	ar.phase.Store("diffing")
	local, err := s.loadLocalAssets(ctx, repo.ID)
	if err != nil {
		finish(StatusFailed, "diffing", err.Error())
		return
	}

	wantPaths := make(map[string]struct{}, len(disc.Packages))
	toDownload := make([]PackageEntry, 0, len(disc.Packages))
	var skippedCount int64
	var totalBytes int64
	for _, pkg := range disc.Packages {
		wantPaths[pkg.Path] = struct{}{}
		if isPackageCached(local, pkg) {
			skippedCount++
			continue
		}
		toDownload = append(toDownload, pkg)
		totalBytes += pkg.Size
	}

	ar.totalPackages.Store(int64(len(disc.Packages)))
	ar.toDownload.Store(int64(len(toDownload)))
	ar.skipped.Store(skippedCount)
	ar.totalBytes.Store(totalBytes)

	avail, enough, warn := s.checkDiskAndQuota(ctx, repo, totalBytes)
	ar.availableBytes.Store(avail)
	if !enough {
		finish(StatusFailed, "diffing", fmt.Sprintf("%v: %s", ErrDiskQuotaExceeded, warn))
		return
	}

	// 3. Параллельная закачка пакетов
	ar.phase.Store("downloading")
	s.flushRunProgress(ar)
	s.publishProgress(repo, ar, StatusRunning, "")

	progressStop := make(chan struct{})
	go func() {
		ticker := time.NewTicker(600 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-progressStop:
				return
			case <-ticker.C:
				s.flushRunProgress(ar)
				s.publishProgress(repo, ar, StatusRunning, "")
			}
		}
	}()

	dlCtx, dlCancel := context.WithCancel(ctx)
	defer dlCancel()

	concurrency := cfg.Concurrency
	if concurrency < 1 {
		concurrency = 4
	}
	if concurrency > 16 {
		concurrency = 16
	}
	if len(toDownload) < concurrency && len(toDownload) > 0 {
		concurrency = len(toDownload)
	}

	jobs := make(chan PackageEntry)
	var (
		wg          sync.WaitGroup
		errMu       sync.Mutex
		firstErr    error
		failedPaths []string
	)

	for i := 0; i < concurrency; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for entry := range jobs {
				if dlCtx.Err() != nil {
					return
				}
				if err := s.downloadAndStorePackage(dlCtx, repo, drv, fetcher, entry, actor, ar); err != nil {
					if errors.Is(err, context.Canceled) || dlCtx.Err() != nil {
						return
					}
					ar.failedCount.Add(1)
					s.logger.Warn("mirror package download failed",
						"repo", repo.Name,
						"path", entry.Path,
						"url", entry.RemoteURL,
						"error", err,
					)
					errMu.Lock()
					if len(failedPaths) < 50 {
						failedPaths = append(failedPaths, fmt.Sprintf("%s: %v", entry.Path, err))
					}
					if firstErr == nil {
						firstErr = err
					}
					errMu.Unlock()
					if !cfg.ContinueOnError {
						dlCancel()
						return
					}
					continue
				}
				ar.downloaded.Add(1)
			}
		}()
	}

enqueueLoop:
	for _, entry := range toDownload {
		select {
		case <-dlCtx.Done():
			break enqueueLoop
		case jobs <- entry:
		}
	}
	close(jobs)
	wg.Wait()
	close(progressStop)

	if len(failedPaths) > 0 {
		details["failed_paths"] = failedPaths
	}

	if ctx.Err() != nil {
		finish(StatusCancelled, "cancelled", "синхронизация отменена пользователем")
		return
	}
	if firstErr != nil && !cfg.ContinueOnError {
		finish(StatusFailed, "downloading", firstErr.Error())
		return
	}

	// 4. Опциональная очистка устаревших пакетов (только если не было ошибок загрузки!)
	if cfg.Prune && ar.failedCount.Load() == 0 {
		ar.phase.Store("pruning")
		s.publishProgress(repo, ar, StatusRunning, "")
		for path, info := range local {
			if ctx.Err() != nil {
				finish(StatusCancelled, "cancelled", "синхронизация отменена пользователем")
				return
			}
			if isMetadataKind(info.Kind) {
				continue
			}
			if _, keep := wantPaths[path]; !keep {
				if _, delErr := s.rt.Content.DeleteAssetByID(ctx, info.ID); delErr == nil {
					ar.pruned.Add(1)
				}
			}
		}
	}

	// 5. Финализация индексов (upstream_verbatim или re_sign) + BrowseNode + SearchIndex
	ar.phase.Store("rebuilding_index")
	s.flushRunProgress(ar)
	s.publishProgress(repo, ar, StatusRunning, "")

	if cfg.SigningMode == repository.MirrorSignUpstreamVerbatim {
		wantMeta := make(map[string]struct{}, len(disc.MetadataFiles))
		for _, mf := range disc.MetadataFiles {
			if ctx.Err() != nil {
				finish(StatusCancelled, "cancelled", "синхронизация отменена пользователем")
				return
			}
			wantMeta[mf.Path] = struct{}{}
			kind := mf.Kind
			if kind == "" {
				kind = "metadata"
			}
			_, err := s.rt.Content.PutAsset(ctx, repo, repository.PutAssetRequest{
				Path:             mf.Path,
				Kind:             kind,
				ContentType:      mf.ContentType,
				Body:             bytes.NewReader(mf.Data),
				CreatedBy:        "mirror-sync",
				InternalMetadata: true,
				SkipMIMECheck:    true,
			})
			if err != nil {
				finish(StatusFailed, "rebuilding_index", fmt.Sprintf("store upstream metadata %s: %v", mf.Path, err))
				return
			}
		}
		// Удаляем старые хешированные файлы метаданных, которые больше не упоминаются в новом индексе
		for path, info := range local {
			if !isMetadataKind(info.Kind) {
				continue
			}
			if _, keep := wantMeta[path]; !keep {
				_, _ = s.rt.Content.DeleteAssetByID(ctx, info.ID)
			}
		}
	} else {
		if plug, ok := s.rt.Manager.Registry().Get(repo.Format); ok {
			if err := plug.RebuildIndex(ctx, repo, s.rt); err != nil {
				finish(StatusFailed, "rebuilding_index", fmt.Sprintf("rebuild signed metadata: %v", err))
				return
			}
		}
	}

	if err := s.rt.Browse.RebuildRepository(ctx, repo.ID); err != nil {
		s.logger.Warn("mirror browse rebuild failed", "repo", repo.Name, "error", err)
	}
	if s.searchSvc != nil {
		if err := s.searchSvc.RebuildRepository(ctx, repo.ID); err != nil {
			s.logger.Warn("mirror search rebuild failed", "repo", repo.Name, "error", err)
		}
	}

	errSummary := ""
	if fc := ar.failedCount.Load(); fc > 0 {
		errSummary = fmt.Sprintf("завершено с %d ошибками загрузки отдельных пакетов", fc)
	}
	finish(StatusCompleted, "done", errSummary)
}

func (s *Service) downloadAndStorePackage(
	ctx context.Context,
	repo *repository.Repository,
	drv Driver,
	fetcher *Fetcher,
	entry PackageEntry,
	actor string,
	ar *activeRun,
) error {
	// Периодическая проверка квоты / свободного места перед загрузкой очередного пакета
	if _, enough, warn := s.checkDiskAndQuota(ctx, repo, entry.Size); !enough {
		return fmt.Errorf("%w: %s", ErrDiskQuotaExceeded, warn)
	}

	dl, err := fetcher.DownloadToTempFile(ctx, entry.RemoteURL, entry.SHA256, entry.SHA1, func(delta int64) {
		ar.downloadedBytes.Add(delta)
	})
	if err != nil {
		return err
	}
	defer dl.Cleanup()

	coord := entry.Coord
	attrs := entry.Attributes
	if attrs == nil {
		attrs = map[string]any{}
	}

	// В режиме re_sign (или если драйверу нужно распарсить заголовки пакета) парсим заголовок потоково с диска без загрузки всего файла в RAM
	var parsedMeta any
	if repo.Config.Mirroring.SigningMode == repository.MirrorSignReSign || coord == nil {
		if parsedCoord, parsedAttrs, metaObj, perr := drv.ParseDownloadedPackage(ctx, repo, entry, dl.TempPath); perr == nil {
			parsedMeta = metaObj
			if parsedCoord != nil {
				coord = parsedCoord
			}
			for k, v := range parsedAttrs {
				attrs[k] = v
			}
		}
	}

	f, err := os.Open(dl.TempPath)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()

	ct := entry.ContentType
	if ct == "" {
		ct = dl.ContentType
	}
	createdBy := actor
	if createdBy == "" {
		createdBy = "mirror-sync"
	}

	ab, err := s.rt.Content.PutAsset(ctx, repo, repository.PutAssetRequest{
		Path:             entry.Path,
		Kind:             entry.Kind,
		ContentType:      ct,
		Body:             f,
		Component:        coord,
		Attributes:       attrs,
		CreatedBy:        createdBy,
		InternalMetadata: true,
		SkipMIMECheck:    true,
	})
	if err != nil {
		return err
	}
	return drv.OnPackageStored(ctx, repo, entry, ab, parsedMeta)
}

func (s *Service) flushRunProgress(ar *activeRun) {
	phase, _ := ar.phase.Load().(string)
	_, _ = s.db.Pool.Exec(context.Background(), `
		UPDATE mirror_sync_runs
		SET phase = $2,
		    total_packages = $3, to_download = $4, downloaded = $5,
		    skipped = $6, pruned = $7, failed_count = $8,
		    total_bytes = $9, downloaded_bytes = $10
		WHERE id = $1
	`, ar.runID, phase,
		int(ar.totalPackages.Load()), int(ar.toDownload.Load()), int(ar.downloaded.Load()),
		int(ar.skipped.Load()), int(ar.pruned.Load()), int(ar.failedCount.Load()),
		ar.totalBytes.Load(), ar.downloadedBytes.Load(),
	)
}

func (s *Service) publishProgress(repo *repository.Repository, ar *activeRun, status, errMsg string) {
	if s.bus == nil {
		return
	}
	phase, _ := ar.phase.Load().(string)
	elapsed := time.Since(ar.startedAt).Seconds()
	var bps int64
	if elapsed > 0.2 {
		bps = int64(float64(ar.downloadedBytes.Load()) / elapsed)
	}
	s.bus.Publish("mirror.sync", map[string]any{
		"run_id":           ar.runID.String(),
		"repository":       repo.Name,
		"format":           repo.Format,
		"status":           status,
		"phase":            phase,
		"total_packages":   ar.totalPackages.Load(),
		"to_download":      ar.toDownload.Load(),
		"downloaded":       ar.downloaded.Load(),
		"skipped":          ar.skipped.Load(),
		"pruned":           ar.pruned.Load(),
		"failed_count":     ar.failedCount.Load(),
		"total_bytes":      ar.totalBytes.Load(),
		"downloaded_bytes": ar.downloadedBytes.Load(),
		"bytes_per_sec":    bps,
		"error":            errMsg,
	})
}

func (s *Service) enrichActive(run *SyncRun) {
	s.mu.RLock()
	ar, ok := s.active[run.RepositoryID]
	s.mu.RUnlock()
	if !ok || ar.runID != run.ID {
		return
	}
	run.Active = true
	if ph, ok := ar.phase.Load().(string); ok {
		run.Phase = ph
	}
	run.TotalPackages = int(ar.totalPackages.Load())
	run.ToDownload = int(ar.toDownload.Load())
	run.Downloaded = int(ar.downloaded.Load())
	run.Skipped = int(ar.skipped.Load())
	run.Pruned = int(ar.pruned.Load())
	run.FailedCount = int(ar.failedCount.Load())
	run.TotalBytes = ar.totalBytes.Load()
	run.DownloadedBytes = ar.downloadedBytes.Load()
	run.AvailableBytes = ar.availableBytes.Load()
	elapsed := time.Since(ar.startedAt).Seconds()
	if elapsed > 0.2 {
		run.BytesPerSec = int64(float64(run.DownloadedBytes) / elapsed)
	}
}

// GetRun возвращает одну запись запуска по UUID.
func (s *Service) GetRun(ctx context.Context, runID uuid.UUID) (*SyncRun, error) {
	var (
		r      SyncRun
		detRaw []byte
	)
	err := s.db.Pool.QueryRow(ctx, `
		SELECT id, repository_id, repository_name, format, mode, trigger, triggered_by,
		       status, phase, total_packages, to_download, downloaded, skipped, pruned,
		       failed_count, total_bytes, downloaded_bytes, error_message, details, started_at, finished_at
		FROM mirror_sync_runs
		WHERE id = $1
	`, runID).Scan(
		&r.ID, &r.RepositoryID, &r.RepositoryName, &r.Format, &r.Mode, &r.Trigger, &r.TriggeredBy,
		&r.Status, &r.Phase, &r.TotalPackages, &r.ToDownload, &r.Downloaded, &r.Skipped, &r.Pruned,
		&r.FailedCount, &r.TotalBytes, &r.DownloadedBytes, &r.ErrorMessage, &detRaw, &r.StartedAt, &r.FinishedAt,
	)
	if err != nil {
		return nil, err
	}
	if len(detRaw) > 0 {
		_ = json.Unmarshal(detRaw, &r.Details)
	}
	s.enrichActive(&r)
	return &r, nil
}

// ListRuns возвращает историю синхронизаций для указанного репозитория.
func (s *Service) ListRuns(ctx context.Context, repoName string, limit int) ([]SyncRun, error) {
	repo, err := s.rt.Manager.Get(repoName)
	if err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	rows, err := s.db.Pool.Query(ctx, `
		SELECT id, repository_id, repository_name, format, mode, trigger, triggered_by,
		       status, phase, total_packages, to_download, downloaded, skipped, pruned,
		       failed_count, total_bytes, downloaded_bytes, error_message, details, started_at, finished_at
		FROM mirror_sync_runs
		WHERE repository_id = $1
		ORDER BY started_at DESC
		LIMIT $2
	`, repo.ID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]SyncRun, 0)
	for rows.Next() {
		var (
			r      SyncRun
			detRaw []byte
		)
		if err := rows.Scan(
			&r.ID, &r.RepositoryID, &r.RepositoryName, &r.Format, &r.Mode, &r.Trigger, &r.TriggeredBy,
			&r.Status, &r.Phase, &r.TotalPackages, &r.ToDownload, &r.Downloaded, &r.Skipped, &r.Pruned,
			&r.FailedCount, &r.TotalBytes, &r.DownloadedBytes, &r.ErrorMessage, &detRaw, &r.StartedAt, &r.FinishedAt,
		); err != nil {
			return nil, err
		}
		if len(detRaw) > 0 {
			_ = json.Unmarshal(detRaw, &r.Details)
		}
		s.enrichActive(&r)
		out = append(out, r)
	}
	return out, rows.Err()
}
