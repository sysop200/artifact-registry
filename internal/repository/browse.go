package repository

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"time"

	"artifact-registry/internal/database"
	"artifact-registry/internal/events"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// BrowseService асинхронно поддерживает дерево browse_nodes и предоставляет API навигации.
type BrowseService struct {
	db     *database.DB
	logger *slog.Logger

	mu      sync.Mutex
	flushMu sync.Mutex
	pending []AssetEventPayload
	stopCh  chan struct{}
	doneCh  chan struct{}
	closed  bool
}

func NewBrowseService(db *database.DB, bus *events.Bus, logger *slog.Logger) *BrowseService {
	b := &BrowseService{
		db:     db,
		logger: logger,
		stopCh: make(chan struct{}),
		doneCh: make(chan struct{}),
	}
	if bus != nil {
		bus.Subscribe("asset.stored", func(ev events.Event) {
			if p, ok := ev.Payload.(AssetEventPayload); ok {
				b.enqueue(p)
			}
		})
		bus.Subscribe("asset.deleted", func(ev events.Event) {
			if p, ok := ev.Payload.(AssetEventPayload); ok {
				go func() {
					ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
					defer cancel()
					if err := b.DeleteAssetNode(ctx, p.RepositoryID, p.Path); err != nil {
						logger.Warn("failed to prune browse node", "repo", p.RepositoryName, "path", p.Path, "error", err)
					}
				}()
			}
		})
	}
	go b.flushLoop()
	return b
}

func (b *BrowseService) Close() {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	b.closed = true
	close(b.stopCh)
	b.mu.Unlock()
	<-b.doneCh
}

func (b *BrowseService) enqueue(p AssetEventPayload) {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	b.pending = append(b.pending, p)
	shouldFlush := len(b.pending) >= 100
	b.mu.Unlock()
	if shouldFlush {
		b.flushNow()
	}
}

func (b *BrowseService) flushLoop() {
	defer close(b.doneCh)
	ticker := time.NewTicker(400 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-b.stopCh:
			b.flushNow()
			return
		case <-ticker.C:
			b.flushNow()
		}
	}
}

func (b *BrowseService) flushNow() {
	b.flushMu.Lock()
	defer b.flushMu.Unlock()

	b.mu.Lock()
	if len(b.pending) == 0 {
		b.mu.Unlock()
		return
	}
	batch := b.pending
	b.pending = nil
	b.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	for _, item := range batch {
		if err := b.UpsertAssetNode(ctx, item.RepositoryID, item.Path, item.AssetID, item.ComponentID); err != nil {
			b.logger.Warn("browse node upsert failed", "path", item.Path, "error", err)
		}
	}
}

// UpsertAssetNode создаёт или обновляет всю цепочку директорий и конечный лист для пути ассета.
// Если репозиторий или ассет были удалены до асинхронной записи (FK 23503), транзакция откатывается без ошибки.
func (b *BrowseService) UpsertAssetNode(ctx context.Context, repoID uuid.UUID, assetPath string, assetID uuid.UUID, componentID *uuid.UUID) error {
	clean, err := NormalizeAssetPath(assetPath)
	if err != nil || clean == "" {
		return nil
	}
	segments := strings.Split(clean, "/")

	err = b.db.WithTx(ctx, func(tx pgx.Tx) error {
		var parentID int64 = 0
		var currPath strings.Builder

		for i, seg := range segments {
			if i > 0 {
				currPath.WriteByte('/')
			}
			currPath.WriteString(seg)
			reqPath := currPath.String()
			isLeaf := i == len(segments)-1

			var (
				aID *uuid.UUID
				cID *uuid.UUID
			)
			if isLeaf {
				idCopy := assetID
				aID = &idCopy
				cID = componentID
			}

			var nodeID int64
			err := tx.QueryRow(ctx, `
				INSERT INTO browse_nodes (repository_id, parent_id, display_name, request_path, component_id, asset_id)
				VALUES ($1, $2, $3, $4, $5, $6)
				ON CONFLICT (repository_id, parent_id, display_name) DO UPDATE SET
					component_id = COALESCE(EXCLUDED.component_id, browse_nodes.component_id),
					asset_id = COALESCE(EXCLUDED.asset_id, browse_nodes.asset_id)
				RETURNING id
			`, repoID, parentID, seg, reqPath, cID, aID).Scan(&nodeID)
			if err != nil {
				return err
			}
			parentID = nodeID
		}
		return nil
	})
	if isForeignKeyViolation(err) {
		return nil
	}
	return err
}

func isForeignKeyViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23503"
}

// DeleteAssetNode удаляет лист ассета (или очищает asset_id, если у узла есть дочерние узлы) и рекурсивно подчищает пустые директории.
func (b *BrowseService) DeleteAssetNode(ctx context.Context, repoID uuid.UUID, assetPath string) error {
	clean, err := NormalizeAssetPath(assetPath)
	if err != nil || clean == "" {
		return nil
	}
	var (
		nodeID   int64
		parentID int64
		hasChild bool
	)
	err = b.db.Pool.QueryRow(ctx, `
		SELECT b.id, b.parent_id,
		       EXISTS(SELECT 1 FROM browse_nodes ch WHERE ch.repository_id = b.repository_id AND ch.parent_id = b.id)
		FROM browse_nodes b
		WHERE b.repository_id = $1 AND b.request_path = $2
	`, repoID, clean).Scan(&nodeID, &parentID, &hasChild)
	if err != nil {
		if err == pgx.ErrNoRows {
			return nil
		}
		return err
	}
	if hasChild {
		_, err = b.db.Pool.Exec(ctx, `
			UPDATE browse_nodes SET asset_id = NULL, component_id = NULL WHERE id = $1
		`, nodeID)
		return err
	}
	if _, err := b.db.Pool.Exec(ctx, `DELETE FROM browse_nodes WHERE id = $1`, nodeID); err != nil {
		return err
	}

	// Подчищаем пустые родительские узлы вверх по дереву
	for parentID != 0 {
		var childCount int
		if err := b.db.Pool.QueryRow(ctx, `SELECT COUNT(*) FROM browse_nodes WHERE repository_id = $1 AND parent_id = $2`, repoID, parentID).Scan(&childCount); err != nil || childCount > 0 {
			break
		}
		var nextParent int64
		err := b.db.Pool.QueryRow(ctx, `
			DELETE FROM browse_nodes
			WHERE id = $1 AND asset_id IS NULL
			RETURNING parent_id
		`, parentID).Scan(&nextParent)
		if err != nil {
			break
		}
		parentID = nextParent
	}
	return nil
}

// RebuildRepository полностью перестраивает дерево browse_nodes из таблицы assets.
func (b *BrowseService) RebuildRepository(ctx context.Context, repoID uuid.UUID) error {
	if err := b.db.Freeze.CheckWritable(); err != nil {
		return err
	}
	if _, err := b.db.Pool.Exec(ctx, `DELETE FROM browse_nodes WHERE repository_id = $1`, repoID); err != nil {
		return err
	}
	rows, err := b.db.Pool.Query(ctx, `
		SELECT id, component_id, path FROM assets WHERE repository_id = $1 ORDER BY path ASC
	`, repoID)
	if err != nil {
		return err
	}
	defer rows.Close()

	type rowItem struct {
		assetID uuid.UUID
		compID  *uuid.UUID
		path    string
	}
	var items []rowItem
	for rows.Next() {
		var it rowItem
		if err := rows.Scan(&it.assetID, &it.compID, &it.path); err != nil {
			return err
		}
		items = append(items, it)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, it := range items {
		if err := b.UpsertAssetNode(ctx, repoID, it.path, it.assetID, it.compID); err != nil {
			return err
		}
	}
	return nil
}

// ListNodes возвращает дочерние узлы дерева для заданного пути ("" = корень репозитория).
func (b *BrowseService) ListNodes(ctx context.Context, repoID uuid.UUID, parentPath string) ([]BrowseNode, error) {
	// Сначала гарантируем сброс локального буфера, чтобы только что загруженные файлы были видны сразу
	b.flushNow()

	clean, err := NormalizeAssetPath(parentPath)
	if err != nil {
		return nil, err
	}
	var parentID int64 = 0
	if clean != "" {
		err := b.db.Pool.QueryRow(ctx, `
			SELECT id FROM browse_nodes WHERE repository_id = $1 AND request_path = $2
		`, repoID, clean).Scan(&parentID)
		if err != nil {
			if err == pgx.ErrNoRows {
				return []BrowseNode{}, nil
			}
			return nil, err
		}
	}

	rows, err := b.db.Pool.Query(ctx, `
		SELECT b.id, b.parent_id, b.display_name, b.request_path, b.component_id, b.asset_id, b.package_url,
		       EXISTS(SELECT 1 FROM browse_nodes ch WHERE ch.repository_id = b.repository_id AND ch.parent_id = b.id) AS has_children
		FROM browse_nodes b
		WHERE b.repository_id = $1 AND b.parent_id = $2
		ORDER BY (NOT EXISTS(SELECT 1 FROM browse_nodes ch WHERE ch.repository_id = b.repository_id AND ch.parent_id = b.id) AND b.asset_id IS NOT NULL) ASC,
		         b.display_name ASC
	`, repoID, parentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []BrowseNode
	for rows.Next() {
		var (
			n        BrowseNode
			hasChild bool
		)
		if err := rows.Scan(&n.ID, &n.ParentID, &n.DisplayName, &n.RequestPath, &n.ComponentID, &n.AssetID, &n.PackageURL, &hasChild); err != nil {
			return nil, err
		}
		n.IsLeaf = !hasChild && n.AssetID != nil
		out = append(out, n)
	}
	if out == nil {
		out = []BrowseNode{}
	}
	return out, rows.Err()
}
