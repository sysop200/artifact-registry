package scheduler

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"artifact-registry/internal/blobstore"
	"artifact-registry/internal/cleanup"
	"artifact-registry/internal/database"
	"artifact-registry/internal/formats/maven2"
	"artifact-registry/internal/repository"
	"artifact-registry/internal/search"
)

// RegisterBuiltinTasksV1 регистрирует 10 из 11 встроенных фоновых задач v1 (11-я задача repository.mirror-sync регистрируется в app.go).
func RegisterBuiltinTasksV1(
	s *Scheduler,
	db *database.DB,
	blobMgr *blobstore.Manager,
	repoRT *repository.PluginRuntime,
	searchSvc *search.Service,
	cleanupSvc *cleanup.Service,
	dataDir string,
) {
	// 1. blobstore.compact
	s.RegisterTaskType(TaskTypeInfo{
		Type:        "blobstore.compact",
		DisplayName: "Уплотнение хранилища (Compact BlobStore)",
		Description: "Окончательно удаляет мягко удалённые блобы старше older_than_days после проверки ссылок в БД.",
	}, func(ctx context.Context, props map[string]any, logf func(string, ...any)) (string, error) {
		storeName, _ := props["blobstore"].(string)
		olderDays := intProp(props, "older_than_days", 0)
		olderThan := time.Duration(olderDays) * 24 * time.Hour

		stores, err := blobMgr.List(ctx)
		if err != nil {
			return "", err
		}
		var totalDel, totalBytes int64
		for _, rec := range stores {
			if storeName != "" && storeName != "*" && rec.Name != storeName {
				continue
			}
			st, err := blobMgr.Get(rec.Name)
			if err != nil {
				continue
			}
			stats, err := st.Compact(ctx, olderThan, func(c context.Context, blobID string) (bool, error) {
				var used bool
				err := db.Pool.QueryRow(c, `
					SELECT EXISTS(SELECT 1 FROM assets a JOIN asset_blobs ab ON ab.id = a.asset_blob_id WHERE ab.blob_ref LIKE $1 || '@%')
				`, blobID).Scan(&used)
				return used, err
			})
			if err != nil {
				return "", err
			}
			totalDel += stats.Deleted
			totalBytes += stats.ReclaimedB
			logf("blobstore %q: scanned=%d deleted=%d reclaimed=%d Б", rec.Name, stats.Scanned, stats.Deleted, stats.ReclaimedB)
		}
		return fmt.Sprintf("удалено блобов: %d, освобождено: %d Б", totalDel, totalBytes), nil
	})

	// 2. blobstore.recalculate
	s.RegisterTaskType(TaskTypeInfo{
		Type:        "blobstore.recalculate",
		DisplayName: "Пересчёт метрик BlobStore",
		Description: "Сбрасывает и синхронизирует счётчики блобов и объёма данных в PostgreSQL.",
	}, func(ctx context.Context, _ map[string]any, logf func(string, ...any)) (string, error) {
		blobMgr.FlushMetrics(ctx)
		list, _ := blobMgr.List(ctx)
		for _, rec := range list {
			if rec.Metrics != nil {
				logf("blobstore %q: count=%d size=%d Б", rec.Name, rec.Metrics.BlobCount, rec.Metrics.TotalSizeBytes)
			}
		}
		return fmt.Sprintf("обновлены метрики для %d хранилищ", len(list)), nil
	})

	// 3. blobstore.cleanup-unused
	s.RegisterTaskType(TaskTypeInfo{
		Type:        "blobstore.cleanup-unused",
		DisplayName: "Очистка неиспользуемых Asset Blobs",
		Description: "Находит записи asset_blobs без ссылок из assets и удаляет их из таблицы asset_blobs (без удаления файлов до blobstore.compact).",
	}, func(ctx context.Context, _ map[string]any, logf func(string, ...any)) (string, error) {
		rows, err := db.Pool.Query(ctx, `
			SELECT ab.id, ab.blob_store_id, ab.blob_ref
			FROM asset_blobs ab
			LEFT JOIN assets a ON a.asset_blob_id = ab.id
			WHERE a.id IS NULL
			LIMIT 5000
		`)
		if err != nil {
			return "", err
		}
		type orphan struct {
			id      string
			storeID string
			ref     string
		}
		var orphans []orphan
		for rows.Next() {
			var o orphan
			if err := rows.Scan(&o.id, &o.storeID, &o.ref); err != nil {
				rows.Close()
				return "", fmt.Errorf("scan orphan asset_blob: %w", err)
			}
			orphans = append(orphans, o)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return "", fmt.Errorf("iterate orphan asset_blobs: %w", err)
		}
		rows.Close()

		cleaned := 0
		for _, o := range orphans {
			if _, err := db.Pool.Exec(ctx, `DELETE FROM asset_blobs WHERE id = $1`, o.id); err != nil {
				logf("предупреждение: не удалось удалить asset_blob %s: %v", o.id, err)
			} else {
				cleaned++
			}
		}
		logf("очищено осиротевших записей asset_blobs: %d", cleaned)
		return fmt.Sprintf("очищено %d неиспользуемых asset_blobs", cleaned), nil
	})

	// 4. repository.cleanup
	s.RegisterTaskType(TaskTypeInfo{
		Type:        "repository.cleanup",
		DisplayName: "Применение политик очистки (Cleanup Policies)",
		Description: "Выполняет все привязанные к репозиториям политики очистки.",
	}, func(ctx context.Context, props map[string]any, logf func(string, ...any)) (string, error) {
		repoName, _ := props["repository"].(string)
		repos := selectRepos(repoRT, repoName, "")
		totalDel := 0
		var totalBytes int64
		for _, r := range repos {
			cp := r
			del, bytes, err := cleanupSvc.ExecuteForRepository(ctx, &cp, logf)
			if err != nil {
				return "", err
			}
			totalDel += del
			totalBytes += bytes
		}
		return fmt.Sprintf("удалено ассетов: %d, освобождено: %d Б", totalDel, totalBytes), nil
	})

	// 5. repository.browse-rebuild
	s.RegisterTaskType(TaskTypeInfo{
		Type:        "repository.browse-rebuild",
		DisplayName: "Пересборка дерева обзора (BrowseNode)",
		Description: "Перестраивает таблицу browse_nodes из актуального списка assets.",
	}, func(ctx context.Context, props map[string]any, logf func(string, ...any)) (string, error) {
		repoName, _ := props["repository"].(string)
		repos := selectRepos(repoRT, repoName, "")
		for _, r := range repos {
			if err := repoRT.Browse.RebuildRepository(ctx, r.ID); err != nil {
				return "", err
			}
			logf("перестроено дерево BrowseNode для %q", r.Name)
		}
		return fmt.Sprintf("перестроено репозиториев: %d", len(repos)), nil
	})

	// 6. repository.search-rebuild
	s.RegisterTaskType(TaskTypeInfo{
		Type:        "repository.search-rebuild",
		DisplayName: "Переиндексация поиска (Search Index)",
		Description: "Пересобирает TSVECTOR и pg_trgm индекс search_index в PostgreSQL.",
	}, func(ctx context.Context, props map[string]any, logf func(string, ...any)) (string, error) {
		repoName, _ := props["repository"].(string)
		repos := selectRepos(repoRT, repoName, "")
		for _, r := range repos {
			if err := searchSvc.RebuildRepository(ctx, r.ID); err != nil {
				return "", err
			}
			logf("переиндексирован Search Index для %q", r.Name)
		}
		return fmt.Sprintf("переиндексировано репозиториев: %d", len(repos)), nil
	})

	// 7. apt.rebuild-metadata, 8. rpm.rebuild-metadata, maven.rebuild-metadata, helm.rebuild-index
	registerRebuildMetadataTask(
		s, repoRT,
		"apt.rebuild-metadata", "apt",
		"Пересборка метаданных APT (Packages/Release/GPG)",
		"Перегенерирует Packages{,.gz,.bz2}, Release, Release.gpg и InRelease для hosted APT-репозиториев.",
		"APT метаданные", "APT-репозиториев",
	)
	registerRebuildMetadataTask(
		s, repoRT,
		"rpm.rebuild-metadata", "rpm",
		"Пересборка метаданных RPM (repodata + GPG)",
		"Перегенерирует primary/filelists/other.xml.gz, repomd.xml и repomd.xml.asc для hosted RPM-репозиториев.",
		"RPM repodata", "RPM-репозиториев",
	)
	registerRebuildMetadataTask(
		s, repoRT,
		"maven.rebuild-metadata", "maven2",
		"Пересборка метаданных Maven 2 (maven-metadata.xml)",
		"Перегенерирует maven-metadata.xml, checksum-файлы (.md5/.sha1/.sha256/.sha512) и archetype-catalog.xml для hosted Maven 2 репозиториев.",
		"Maven метаданные", "Maven 2 репозиториев",
	)
	registerRebuildMetadataTask(
		s, repoRT,
		"helm.rebuild-index", "helm",
		"Пересборка индекса Helm (index.yaml)",
		"Перегенерирует классический index.yaml для hosted Helm-репозиториев.",
		"Helm index.yaml", "Helm-репозиториев",
	)
	registerRebuildMetadataTask(
		s, repoRT,
		"go.rebuild-index", "go",
		"Пересборка индекса Go Modules (@v/list, @latest)",
		"Перегенерирует @v/list и @latest для hosted Go-репозиториев (GOPROXY).",
		"Go GOPROXY индекс", "Go-репозиториев",
	)
	registerRebuildMetadataTask(
		s, repoRT,
		"cargo.rebuild-index", "cargo",
		"Пересборка Cargo Sparse Index (JSONL)",
		"Перегенерирует индексные JSONL-файлы Sparse HTTP Registry для hosted Cargo-репозиториев.",
		"Cargo Sparse Index", "Cargo-репозиториев",
	)

	// maven.remove-snapshots
	s.RegisterTaskType(TaskTypeInfo{
		Type:        "maven.remove-snapshots",
		DisplayName: "Очистка старых SNAPSHOT в Maven 2",
		Description: "Удаляет устаревшие timestamped SNAPSHOT-артефакты (retention_days, min_retained, remove_if_released) и пересобирает maven-metadata.xml.",
	}, func(ctx context.Context, props map[string]any, logf func(string, ...any)) (string, error) {
		repoName, _ := props["repository"].(string)
		retentionDays := intProp(props, "retention_days", 30)
		minRetained := intProp(props, "min_retained", 1)
		removeIfReleased, _ := props["remove_if_released"].(bool)
		repos := selectRepos(repoRT, repoName, "maven2")
		total := 0
		for _, r := range repos {
			if r.Type != repository.TypeHosted {
				continue
			}
			cp := r
			del, err := maven2.RemoveSnapshots(ctx, repoRT, &cp, maven2.RemoveSnapshotsOptions{
				RetentionDays:    retentionDays,
				MinRetained:      minRetained,
				RemoveIfReleased: removeIfReleased,
			})
			if err != nil {
				return "", err
			}
			total += del
			logf("maven2 %q: удалено устаревших SNAPSHOT-ассетов: %d", r.Name, del)
		}
		return fmt.Sprintf("удалено SNAPSHOT-ассетов: %d", total), nil
	})

	// 9. oci.gc-unreferenced-blobs
	s.RegisterTaskType(TaskTypeInfo{
		Type:        "oci.gc-unreferenced-blobs",
		DisplayName: "Сборка мусора OCI-слоёв (GC Unreferenced Blobs)",
		Description: "Удаляет OCI-блобы, на которые не ссылается ни один сохранённый манифест.",
	}, func(ctx context.Context, props map[string]any, logf func(string, ...any)) (string, error) {
		const maxOCIManifestGCBytes = 64 << 20
		repoName, _ := props["repository"].(string)
		repos := selectRepos(repoRT, repoName, "oci")
		removed := 0
		for _, r := range repos {
			manifests, err := repoRT.Content.ListAssetsByRepo(ctx, r.ID, "oci_manifest", "")
			if err != nil {
				return "", fmt.Errorf("list oci manifests for %s: %w", r.Name, err)
			}
			var manifestText strings.Builder
			skipRepo := false
			for _, m := range manifests {
				rc, _, err := repoRT.Content.OpenAssetBlob(ctx, &m)
				if err != nil {
					return "", fmt.Errorf("open oci manifest %s/%s: %w", r.Name, m.Asset.Path, err)
				}
				raw, readErr := io.ReadAll(io.LimitReader(rc, maxOCIManifestGCBytes+1))
				_ = rc.Close()
				if readErr != nil {
					return "", fmt.Errorf("read oci manifest %s/%s: %w", r.Name, m.Asset.Path, readErr)
				}
				if int64(len(raw)) > maxOCIManifestGCBytes {
					logf("oci gc[%s]: пропуск репозитория — размер манифеста %s превышает %d Б", r.Name, m.Asset.Path, maxOCIManifestGCBytes)
					skipRepo = true
					break
				}
				manifestText.Write(raw)
				manifestText.WriteByte('\n')
			}
			if skipRepo {
				continue
			}
			refBlobText := manifestText.String()

			blobs, err := repoRT.Content.ListAssetsByRepo(ctx, r.ID, "oci_blob", "")
			if err != nil {
				return "", fmt.Errorf("list oci blobs for %s: %w", r.Name, err)
			}
			for _, b := range blobs {
				dg, _ := b.Asset.Attributes["oci.digest"].(string)
				if dg != "" && !strings.Contains(refBlobText, dg) {
					if _, err := repoRT.Content.DeleteAssetByID(ctx, b.Asset.ID); err != nil {
						logf("oci gc[%s]: ошибка удаления слоя %s: %v", r.Name, dg, err)
					} else {
						removed++
						logf("oci gc[%s]: удалён неиспользуемый слой %s", r.Name, dg)
					}
				}
			}
		}
		return fmt.Sprintf("удалено неиспользуемых OCI-блобов: %d", removed), nil
	})

	// 10. logs.cleanup
	s.RegisterTaskType(TaskTypeInfo{
		Type:        "logs.cleanup",
		DisplayName: "Очистка старых логов задач и отозванных JWT",
		Description: "Удаляет файлы логов задач старше retention_days и истёкшие записи revoked_jwts.",
	}, func(ctx context.Context, props map[string]any, logf func(string, ...any)) (string, error) {
		days := intProp(props, "retention_days", 30)
		cutoff := time.Now().UTC().Add(-time.Duration(days) * 24 * time.Hour)
		logDir := filepath.Join(dataDir, "logs", "tasks")
		entries, err := os.ReadDir(logDir)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("read task log dir %s: %w", logDir, err)
		}
		deletedFiles := 0
		for _, e := range entries {
			if info, infoErr := e.Info(); infoErr == nil && info.ModTime().Before(cutoff) {
				if os.Remove(filepath.Join(logDir, e.Name())) == nil {
					deletedFiles++
				}
			}
		}
		tag, err := db.Pool.Exec(ctx, `DELETE FROM revoked_jwts WHERE expires_at < NOW()`)
		if err != nil {
			return "", fmt.Errorf("cleanup revoked_jwts: %w", err)
		}
		logf("удалено лог-файлов: %d, истёкших revoked_jwts: %d", deletedFiles, tag.RowsAffected())
		return fmt.Sprintf("очищено файлов логов: %d, JWT: %d", deletedFiles, tag.RowsAffected()), nil
	})
}

func selectRepos(rt *repository.PluginRuntime, name, format string) []repository.Repository {
	var out []repository.Repository
	for _, r := range rt.Manager.List() {
		if name != "" && name != "*" && r.Name != name {
			continue
		}
		if format != "" && r.Format != format {
			continue
		}
		out = append(out, r)
	}
	return out
}

func intProp(props map[string]any, key string, def int) int {
	if props == nil {
		return def
	}
	switch v := props[key].(type) {
	case float64:
		return int(v)
	case int:
		return v
	default:
		return def
	}
}

func registerRebuildMetadataTask(
	s *Scheduler,
	repoRT *repository.PluginRuntime,
	taskType, format, displayName, description, logNoun, summaryNoun string,
) {
	s.RegisterTaskType(TaskTypeInfo{
		Type:        taskType,
		DisplayName: displayName,
		Description: description,
	}, func(ctx context.Context, props map[string]any, logf func(string, ...any)) (string, error) {
		repoName, _ := props["repository"].(string)
		repos := selectRepos(repoRT, repoName, format)
		plug, ok := repoRT.Manager.Registry().Get(format)
		if !ok || plug == nil {
			return "", fmt.Errorf("плагин формата %q не зарегистрирован", format)
		}
		for _, r := range repos {
			if r.Type != repository.TypeHosted {
				continue
			}
			cp := r
			if err := plug.RebuildIndex(ctx, &cp, repoRT); err != nil {
				return "", err
			}
			logf("пересобраны %s для %q", logNoun, r.Name)
		}
		return fmt.Sprintf("обновлено %s: %d", summaryNoun, len(repos)), nil
	})
}
