package blobstore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"sync"
	"time"

	"artifact-registry/internal/database"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// PGSoftDeleteIndex реализует SoftDeleteIndex поверх таблицы soft_deleted_blobs в PostgreSQL.
type PGSoftDeleteIndex struct {
	db *database.DB
}

func NewPGSoftDeleteIndex(db *database.DB) *PGSoftDeleteIndex {
	return &PGSoftDeleteIndex{db: db}
}

func (p *PGSoftDeleteIndex) Add(ctx context.Context, storeID uuid.UUID, bid BlobID, reason string) error {
	_, err := p.db.Pool.Exec(ctx, `
		INSERT INTO soft_deleted_blobs (blob_store_id, blob_id, date_path_ref, deleted_reason, deleted_at)
		VALUES ($1, $2, $3, $4, NOW())
		ON CONFLICT (blob_store_id, blob_id) DO NOTHING
	`, storeID, bid.ID, bid.CreatedAt.UTC(), reason)
	return err
}

func (p *PGSoftDeleteIndex) Remove(ctx context.Context, storeID uuid.UUID, blobID string) error {
	_, err := p.db.Pool.Exec(ctx, `
		DELETE FROM soft_deleted_blobs WHERE blob_store_id = $1 AND blob_id = $2
	`, storeID, blobID)
	return err
}

func (p *PGSoftDeleteIndex) ListOlderThan(ctx context.Context, storeID uuid.UUID, cutoff time.Time, limit int) ([]SoftDeletedEntry, error) {
	rows, err := p.db.Pool.Query(ctx, `
		SELECT id, blob_store_id, blob_id, date_path_ref, deleted_reason, deleted_at
		FROM soft_deleted_blobs
		WHERE blob_store_id = $1 AND deleted_at <= $2
		ORDER BY id ASC
		LIMIT $3
	`, storeID, cutoff.UTC(), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []SoftDeletedEntry
	for rows.Next() {
		var e SoftDeletedEntry
		if err := rows.Scan(&e.RecordID, &e.BlobStoreID, &e.BlobID, &e.DatePathRef, &e.DeletedReason, &e.DeletedAt); err != nil {
			return nil, err
		}
		list = append(list, e)
	}
	return list, rows.Err()
}

// FileStoreFactory создаёт экземпляр файлового BlobStore (разрывает цикл импортов между blobstore и blobstore/file).
type FileStoreFactory func(id uuid.UUID, name, rootPath string, quota SoftQuotaConfig, idx SoftDeleteIndex, initCount, initSize int64) (BlobStore, error)

// Manager управляет жизненным циклом, конфигурацией в БД и метриками всех BlobStore.
type Manager struct {
	db          *database.DB
	logger      *slog.Logger
	fileFactory FileStoreFactory
	delIndex    SoftDeleteIndex
	dataDir     string

	mu     sync.RWMutex
	stores map[string]BlobStore
	byID   map[uuid.UUID]BlobStore
}

func NewManager(db *database.DB, logger *slog.Logger, dataDir string, factory FileStoreFactory) *Manager {
	return &Manager{
		db:          db,
		logger:      logger,
		fileFactory: factory,
		delIndex:    NewPGSoftDeleteIndex(db),
		dataDir:     dataDir,
		stores:      make(map[string]BlobStore),
		byID:        make(map[uuid.UUID]BlobStore),
	}
}

type fileStoreConfigJSON struct {
	Path string `json:"path"`
}

// LoadAll загружает все BlobStore из PostgreSQL и создаёт дефолтный, если таблица пуста.
func (m *Manager) LoadAll(ctx context.Context, defaultName, defaultPath string) error {
	rows, err := m.db.Pool.Query(ctx, `
		SELECT bs.id, bs.name, bs.type, bs.config, bs.soft_quota,
		       COALESCE(mt.blob_count, 0), COALESCE(mt.total_size_bytes, 0)
		FROM blob_stores bs
		LEFT JOIN blob_store_metrics mt ON mt.blob_store_id = bs.id
		ORDER BY bs.name ASC
	`)
	if err != nil {
		return fmt.Errorf("query blob stores: %w", err)
	}
	defer rows.Close()

	loaded := 0
	for rows.Next() {
		var (
			id        uuid.UUID
			name      string
			storeType string
			cfgRaw    []byte
			quotaRaw  []byte
			count     int64
			sizeBytes int64
		)
		if err := rows.Scan(&id, &name, &storeType, &cfgRaw, &quotaRaw, &count, &sizeBytes); err != nil {
			return fmt.Errorf("scan blob store: %w", err)
		}
		var quota SoftQuotaConfig
		_ = json.Unmarshal(quotaRaw, &quota)

		switch storeType {
		case TypeFile:
			var fc fileStoreConfigJSON
			_ = json.Unmarshal(cfgRaw, &fc)
			if fc.Path == "" {
				fc.Path = filepath.Join(m.dataDir, "blobs", name)
			}
			st, err := m.fileFactory(id, name, fc.Path, quota, m.delIndex, count, sizeBytes)
			if err != nil {
				return fmt.Errorf("init file blobstore %q: %w", name, err)
			}
			m.register(st)
			loaded++
		default:
			m.logger.Warn("skipping blob store of unsupported type in v1", "name", name, "type", storeType)
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}

	if loaded == 0 {
		m.logger.Info("provisioning default file blobstore", "name", defaultName, "path", defaultPath)
		if _, err := m.CreateFile(ctx, defaultName, defaultPath, SoftQuotaConfig{}); err != nil {
			return fmt.Errorf("create default blobstore: %w", err)
		}
	}
	return nil
}

func (m *Manager) register(st BlobStore) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.stores[st.Name()] = st
	m.byID[st.ID()] = st
}

func (m *Manager) Get(name string) (BlobStore, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	st, ok := m.stores[name]
	if !ok {
		return nil, ErrStoreNotFound
	}
	return st, nil
}

func (m *Manager) GetByID(id uuid.UUID) (BlobStore, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	st, ok := m.byID[id]
	if !ok {
		return nil, ErrStoreNotFound
	}
	return st, nil
}

// CreateFile регистрирует новое локальное файловое хранилище в БД и памяти.
func (m *Manager) CreateFile(ctx context.Context, name, rootPath string, quota SoftQuotaConfig) (*StoreConfigRecord, error) {
	if err := m.db.Freeze.CheckWritable(); err != nil {
		return nil, err
	}
	if rootPath == "" {
		rootPath = filepath.Join(m.dataDir, "blobs", name)
	}
	absPath, err := filepath.Abs(rootPath)
	if err != nil {
		return nil, fmt.Errorf("resolve path: %w", err)
	}
	id := uuid.New()
	cfgJSON, _ := json.Marshal(fileStoreConfigJSON{Path: absPath})
	quotaJSON, _ := json.Marshal(quota)

	// Инициализируем файловую структуру до записи в БД
	st, err := m.fileFactory(id, name, absPath, quota, m.delIndex, 0, 0)
	if err != nil {
		return nil, err
	}

	var rec StoreConfigRecord
	err = m.db.WithTx(ctx, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `
			INSERT INTO blob_stores (id, name, type, config, soft_quota, created_at, updated_at)
			VALUES ($1, $2, $3, $4, $5, NOW(), NOW())
			RETURNING id, name, type, created_at, updated_at
		`, id, name, TypeFile, cfgJSON, quotaJSON).Scan(&rec.ID, &rec.Name, &rec.Type, &rec.CreatedAt, &rec.UpdatedAt)
		if err != nil {
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && pgErr.Code == "23505" {
				return ErrStoreExists
			}
			return err
		}
		_, err = tx.Exec(ctx, `
			INSERT INTO blob_store_metrics (blob_store_id, blob_count, total_size_bytes, upload_bytes, download_bytes, updated_at)
			VALUES ($1, 0, 0, 0, 0, NOW())
		`, id)
		return err
	})
	if err != nil {
		return nil, err
	}

	m.register(st)
	rec.Path = absPath
	rec.SoftQuota = quota
	rec.Metrics, _ = st.Metrics(ctx)
	rec.Quota, _ = st.QuotaStatus(ctx)
	return &rec, nil
}

// List возвращает список всех BlobStore с актуальными метриками и статусом квот.
func (m *Manager) List(ctx context.Context) ([]StoreConfigRecord, error) {
	rows, err := m.db.Pool.Query(ctx, `
		SELECT id, name, type, config, soft_quota, created_at, updated_at
		FROM blob_stores
		ORDER BY name ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var result []StoreConfigRecord
	for rows.Next() {
		var (
			rec      StoreConfigRecord
			cfgRaw   []byte
			quotaRaw []byte
		)
		if err := rows.Scan(&rec.ID, &rec.Name, &rec.Type, &cfgRaw, &quotaRaw, &rec.CreatedAt, &rec.UpdatedAt); err != nil {
			return nil, err
		}
		var fc fileStoreConfigJSON
		_ = json.Unmarshal(cfgRaw, &fc)
		rec.Path = fc.Path
		_ = json.Unmarshal(quotaRaw, &rec.SoftQuota)

		if st, err := m.Get(rec.Name); err == nil {
			rec.Metrics, _ = st.Metrics(ctx)
			rec.Quota, _ = st.QuotaStatus(ctx)
		}
		result = append(result, rec)
	}
	if result == nil {
		result = []StoreConfigRecord{}
	}
	return result, rows.Err()
}

// UpdateQuota обновляет мягкую квоту существующего BlobStore.
func (m *Manager) UpdateQuota(ctx context.Context, name string, quota SoftQuotaConfig) (*StoreConfigRecord, error) {
	if err := m.db.Freeze.CheckWritable(); err != nil {
		return nil, err
	}
	quotaJSON, _ := json.Marshal(quota)
	var (
		rec    StoreConfigRecord
		cfgRaw []byte
	)
	err := m.db.Pool.QueryRow(ctx, `
		UPDATE blob_stores
		SET soft_quota = $2, updated_at = NOW()
		WHERE name = $1
		RETURNING id, name, type, config, created_at, updated_at
	`, name, quotaJSON).Scan(&rec.ID, &rec.Name, &rec.Type, &cfgRaw, &rec.CreatedAt, &rec.UpdatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrStoreNotFound
		}
		return nil, err
	}
	var fc fileStoreConfigJSON
	_ = json.Unmarshal(cfgRaw, &fc)
	rec.Path = fc.Path
	rec.SoftQuota = quota

	if st, err := m.Get(name); err == nil {
		if setter, ok := st.(interface{ SetSoftQuota(SoftQuotaConfig) }); ok {
			setter.SetSoftQuota(quota)
		}
		rec.Metrics, _ = st.Metrics(ctx)
		rec.Quota, _ = st.QuotaStatus(ctx)
	}
	return &rec, nil
}

// Delete удаляет BlobStore, если он не используется ни одним репозиторием.
func (m *Manager) Delete(ctx context.Context, name string) error {
	if err := m.db.Freeze.CheckWritable(); err != nil {
		return err
	}
	var id uuid.UUID
	err := m.db.Pool.QueryRow(ctx, `DELETE FROM blob_stores WHERE name = $1 RETURNING id`, name).Scan(&id)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrStoreNotFound
		}
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23503" {
			return ErrStoreInUse
		}
		return err
	}
	m.mu.Lock()
	delete(m.stores, name)
	delete(m.byID, id)
	m.mu.Unlock()
	return nil
}

// FlushMetrics сохраняет актуальные метрики всех BlobStore в PostgreSQL.
func (m *Manager) FlushMetrics(ctx context.Context) {
	m.mu.RLock()
	list := make([]BlobStore, 0, len(m.stores))
	for _, st := range m.stores {
		list = append(list, st)
	}
	m.mu.RUnlock()

	for _, st := range list {
		mt, err := st.Metrics(ctx)
		if err != nil || mt == nil {
			continue
		}
		_, _ = m.db.Pool.Exec(ctx, `
			INSERT INTO blob_store_metrics (blob_store_id, blob_count, total_size_bytes, upload_bytes, download_bytes, updated_at)
			VALUES ($1, $2, $3, $4, $5, NOW())
			ON CONFLICT (blob_store_id) DO UPDATE
			SET blob_count = EXCLUDED.blob_count,
			    total_size_bytes = EXCLUDED.total_size_bytes,
			    upload_bytes = EXCLUDED.upload_bytes,
			    download_bytes = EXCLUDED.download_bytes,
			    updated_at = NOW()
		`, st.ID(), mt.BlobCount, mt.TotalSizeBytes, mt.UploadBytes, mt.DownloadBytes)
	}
}
