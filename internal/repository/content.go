package repository

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"strings"
	"sync"
	"time"

	"artifact-registry/internal/blobstore"
	"artifact-registry/internal/database"
	"artifact-registry/internal/events"
	armime "artifact-registry/internal/mime"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// PutAssetRequest описывает сохранение нового или обновлённого ассета.
type PutAssetRequest struct {
	Path             string
	Kind             string
	ContentType      string
	Body             io.Reader
	Component        *ComponentCoord
	Attributes       map[string]any
	CreatedBy        string
	CreatedByIP      string
	InternalMetadata bool // пропускает проверки WritePolicy (для сгенерированных индексов APT/RPM)
	SkipMIMECheck    bool
}

// AssetEventPayload публикуется в EventBus при сохранении/удалении ассета.
type AssetEventPayload struct {
	RepositoryID   uuid.UUID
	RepositoryName string
	Format         string
	AssetID        uuid.UUID
	ComponentID    *uuid.UUID
	Path           string
}

// ContentService отвечает за транзакционное хранение components, assets, asset_blobs и асинхронный учёт last_downloaded.
type ContentService struct {
	db      *database.DB
	blobMgr *blobstore.Manager
	bus     *events.Bus
	baseURL string
	logger  *slog.Logger

	dlMu     sync.Mutex
	dlBatch  map[uuid.UUID]time.Time
	dlStop   chan struct{}
	dlDone   chan struct{}
	dlClosed bool
}

func NewContentService(db *database.DB, blobMgr *blobstore.Manager, bus *events.Bus, baseURL string, logger *slog.Logger) *ContentService {
	cs := &ContentService{
		db:      db,
		blobMgr: blobMgr,
		bus:     bus,
		baseURL: strings.TrimRight(baseURL, "/"),
		logger:  logger,
		dlBatch: make(map[uuid.UUID]time.Time),
		dlStop:  make(chan struct{}),
		dlDone:  make(chan struct{}),
	}
	go cs.downloadFlushLoop()
	return cs
}

func (c *ContentService) Close() {
	c.dlMu.Lock()
	if c.dlClosed {
		c.dlMu.Unlock()
		return
	}
	c.dlClosed = true
	close(c.dlStop)
	c.dlMu.Unlock()
	<-c.dlDone
}

// FormatBlobRef кодирует BlobID (ID + RFC3339Nano CreatedAt) в строку blob_ref для БД.
func FormatBlobRef(bid blobstore.BlobID) string {
	return bid.ID + "@" + bid.CreatedAt.UTC().Format(time.RFC3339Nano)
}

func parseBlobRef(ref string) (blobstore.BlobID, bool) {
	idPart, tsPart, ok := strings.Cut(ref, "@")
	if !ok || idPart == "" || tsPart == "" {
		return blobstore.BlobID{}, false
	}
	t, err := time.Parse(time.RFC3339Nano, tsPart)
	if err != nil {
		return blobstore.BlobID{}, false
	}
	return blobstore.BlobID{ID: idPart, CreatedAt: t.UTC()}, true
}

// NormalizeAssetPath очищает путь ассета, удаляя ведущие слэши и отклоняя path traversal и управляющие символы.
func NormalizeAssetPath(raw string) (string, error) {
	if strings.Contains(raw, "\\") {
		return "", ErrInvalidPath
	}
	for _, r := range raw {
		if r < 0x20 || r == 0x7f {
			return "", ErrInvalidPath
		}
	}
	trimmed := strings.TrimPrefix(raw, "/")
	if trimmed == "" {
		return "", nil
	}
	parts := strings.Split(trimmed, "/")
	clean := make([]string, 0, len(parts))
	for _, p := range parts {
		if p == "" || p == "." {
			continue
		}
		if p == ".." {
			return "", ErrInvalidPath
		}
		clean = append(clean, p)
	}
	return strings.Join(clean, "/"), nil
}

// BuildDownloadURL формирует экранированный URL скачивания ассета по имени репозитория и пути.
func BuildDownloadURL(baseURL, repoName, assetPath string) string {
	escRepo := url.PathEscape(repoName)
	clean := strings.TrimPrefix(assetPath, "/")
	if clean == "" {
		return fmt.Sprintf("%s/repository/%s", baseURL, escRepo)
	}
	parts := strings.Split(clean, "/")
	escParts := make([]string, 0, len(parts))
	for _, seg := range parts {
		if seg == "" {
			continue
		}
		escParts = append(escParts, url.PathEscape(seg))
	}
	return fmt.Sprintf("%s/repository/%s/%s", baseURL, escRepo, strings.Join(escParts, "/"))
}

func escapeLikePrefix(prefix string) string {
	replacer := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return replacer.Replace(prefix)
}

// PutAsset потоково сохраняет бинарные данные в FileBlobStore и атомарно обновляет PostgreSQL.
func (c *ContentService) PutAsset(ctx context.Context, repo *Repository, req PutAssetRequest) (*AssetWithBlob, error) {
	if err := c.db.Freeze.CheckWritable(); err != nil {
		return nil, err
	}
	cleanPath, err := NormalizeAssetPath(req.Path)
	if err != nil || cleanPath == "" {
		return nil, ErrInvalidPath
	}

	// Проверяем политику записи для hosted-репозиториев (если это не внутренние метаданные)
	allowOnce := false
	if repo.Type == TypeHosted && !req.InternalMetadata {
		switch repo.Config.WritePolicy {
		case WritePolicyDeny, WritePolicyReadOnly:
			return nil, ErrWriteDenied
		case WritePolicyAllowOnce:
			allowOnce = true
			var exists bool
			if err := c.db.Pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM assets WHERE repository_id = $1 AND path = $2)`, repo.ID, cleanPath).Scan(&exists); err != nil {
				return nil, fmt.Errorf("check allow_once policy: %w", err)
			} else if exists {
				return nil, ErrAssetAlreadyExists
			}
		}
	}

	// Читаем первые 512 байт для определения и строгой проверки MIME-типа, не буферизируя весь файл в RAM
	headBuf := make([]byte, 512)
	n, readErr := io.ReadFull(req.Body, headBuf)
	if readErr != nil && !errors.Is(readErr, io.EOF) && !errors.Is(readErr, io.ErrUnexpectedEOF) {
		return nil, fmt.Errorf("read asset header: %w", readErr)
	}
	head := headBuf[:n]
	fullReader := io.MultiReader(bytes.NewReader(head), req.Body)

	strict := repo.Config.StrictContentTypeValidation && !req.SkipMIMECheck && !req.InternalMetadata
	detectedCT, err := armime.Validate(repo.Format, cleanPath, head, strict)
	if err != nil {
		return nil, err
	}
	contentType := strings.TrimSpace(req.ContentType)
	if contentType == "" || contentType == "application/octet-stream" {
		contentType = detectedCT
	}

	bs, err := c.blobMgr.GetByID(repo.BlobStoreID)
	if err != nil {
		return nil, err
	}
	if !req.InternalMetadata {
		if qs, qErr := bs.QuotaStatus(ctx); qErr == nil && qs != nil && qs.IsViolation {
			return nil, fmt.Errorf("%w: %s", ErrQuotaExceeded, qs.Message)
		}
	}

	blobInfo, err := bs.Create(ctx, fullReader, blobstore.BlobHeaders{
		BlobName:       cleanPath,
		ContentType:    contentType,
		RepositoryName: repo.Name,
		CreatedBy:      req.CreatedBy,
		CreatedByIP:    req.CreatedByIP,
	})
	if err != nil {
		return nil, fmt.Errorf("create blob: %w", err)
	}
	if !req.InternalMetadata {
		if qs, qErr := bs.QuotaStatus(ctx); qErr == nil && qs != nil && qs.LimitBytes > 0 && qs.QuotaType == "spaceUsedQuota" && qs.CurrentBytes > qs.LimitBytes {
			if delErr := bs.HardDelete(ctx, blobInfo.BlobID); delErr != nil && c.logger != nil {
				c.logger.Error("failed to rollback blob after quota exceeded", "blob_id", blobInfo.BlobID.ID, "error", delErr)
			}
			return nil, fmt.Errorf("%w: превышена квота занятого места (%d > %d байт)", ErrQuotaExceeded, qs.CurrentBytes, qs.LimitBytes)
		}
	}

	blobRef := FormatBlobRef(blobInfo.BlobID)
	checksumsJSON, _ := json.Marshal(blobInfo.Checksums)
	attrs := req.Attributes
	if attrs == nil {
		attrs = map[string]any{}
	}
	attrsJSON, _ := json.Marshal(attrs)

	var (
		oldBlobRef string
		out        AssetWithBlob
	)

	err = c.db.WithTx(ctx, func(tx pgx.Tx) error {
		// 1. Опционально upsert component
		var compID *uuid.UUID
		if req.Component != nil && req.Component.Name != "" {
			cAttrs := req.Component.Attributes
			if cAttrs == nil {
				cAttrs = map[string]any{}
			}
			cAttrsJSON, _ := json.Marshal(cAttrs)
			normVer := req.Component.NormalizedVersion
			if normVer == "" {
				normVer = req.Component.Version
			}
			baseVer := req.Component.BaseVersion
			if baseVer == "" {
				baseVer = req.Component.Version
			}
			var cid uuid.UUID
			err := tx.QueryRow(ctx, `
				INSERT INTO components (
					repository_id, format, namespace, name, version, normalized_version,
					base_version, kind, prerelease, attributes, entity_version, created_at, updated_at
				)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, 1, NOW(), NOW())
				ON CONFLICT (repository_id, namespace, name, version) DO UPDATE SET
					kind = COALESCE(NULLIF(EXCLUDED.kind, ''), components.kind),
					prerelease = EXCLUDED.prerelease,
					attributes = components.attributes || EXCLUDED.attributes,
					entity_version = components.entity_version + 1,
					updated_at = NOW()
				RETURNING id
			`, repo.ID, repo.Format, req.Component.Namespace, req.Component.Name, req.Component.Version,
				normVer, baseVer, req.Component.Kind, req.Component.Prerelease, cAttrsJSON,
			).Scan(&cid)
			if err != nil {
				return fmt.Errorf("upsert component: %w", err)
			}
			compID = &cid
		}

		// 2. Проверяем, есть ли старый блоб у перезаписываемого ассета
		_ = tx.QueryRow(ctx, `
			SELECT ab.blob_ref
			FROM assets a
			JOIN asset_blobs ab ON ab.id = a.asset_blob_id
			WHERE a.repository_id = $1 AND a.path = $2
		`, repo.ID, cleanPath).Scan(&oldBlobRef)

		// 3. Создаём запись asset_blobs
		var ipVal any
		if strings.TrimSpace(req.CreatedByIP) != "" {
			ipVal = req.CreatedByIP
		}
		err := tx.QueryRow(ctx, `
			INSERT INTO asset_blobs (blob_store_id, blob_ref, blob_size, content_type, checksums, created_by, created_by_ip, created_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
			RETURNING id, blob_store_id, blob_ref, blob_size, content_type, created_by, created_at
		`, repo.BlobStoreID, blobRef, blobInfo.Size, contentType, checksumsJSON, req.CreatedBy, ipVal, blobInfo.BlobID.CreatedAt.UTC()).Scan(
			&out.Blob.ID, &out.Blob.BlobStoreID, &out.Blob.BlobRef, &out.Blob.BlobSize,
			&out.Blob.ContentType, &out.Blob.CreatedBy, &out.Blob.CreatedAt,
		)
		if err != nil {
			return fmt.Errorf("insert asset_blob: %w", err)
		}
		out.Blob.Checksums = blobInfo.Checksums
		out.Blob.CreatedByIP = req.CreatedByIP

		// 4. Upsert assets (при ALLOW_ONCE — атомарный INSERT ... ON CONFLICT DO NOTHING внутри транзакции)
		var outAttrs []byte
		if allowOnce {
			err = tx.QueryRow(ctx, `
				INSERT INTO assets (repository_id, component_id, asset_blob_id, path, kind, blob_size, attributes, created_at, updated_at)
				VALUES ($1, $2, $3, $4, $5, $6, $7, NOW(), NOW())
				ON CONFLICT (repository_id, path) DO NOTHING
				RETURNING id, repository_id, component_id, asset_blob_id, path, kind, blob_size, attributes, last_downloaded, created_at, updated_at
			`, repo.ID, compID, out.Blob.ID, cleanPath, req.Kind, blobInfo.Size, attrsJSON).Scan(
				&out.Asset.ID, &out.Asset.RepositoryID, &out.Asset.ComponentID, &out.Asset.AssetBlobID,
				&out.Asset.Path, &out.Asset.Kind, &out.Asset.BlobSize, &outAttrs,
				&out.Asset.LastDownloaded, &out.Asset.CreatedAt, &out.Asset.UpdatedAt,
			)
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrAssetAlreadyExists
			}
		} else {
			err = tx.QueryRow(ctx, `
				INSERT INTO assets (repository_id, component_id, asset_blob_id, path, kind, blob_size, attributes, created_at, updated_at)
				VALUES ($1, $2, $3, $4, $5, $6, $7, NOW(), NOW())
				ON CONFLICT (repository_id, path) DO UPDATE SET
					component_id = COALESCE(EXCLUDED.component_id, assets.component_id),
					asset_blob_id = EXCLUDED.asset_blob_id,
					kind = EXCLUDED.kind,
					blob_size = EXCLUDED.blob_size,
					attributes = EXCLUDED.attributes,
					updated_at = NOW()
				RETURNING id, repository_id, component_id, asset_blob_id, path, kind, blob_size, attributes, last_downloaded, created_at, updated_at
			`, repo.ID, compID, out.Blob.ID, cleanPath, req.Kind, blobInfo.Size, attrsJSON).Scan(
				&out.Asset.ID, &out.Asset.RepositoryID, &out.Asset.ComponentID, &out.Asset.AssetBlobID,
				&out.Asset.Path, &out.Asset.Kind, &out.Asset.BlobSize, &outAttrs,
				&out.Asset.LastDownloaded, &out.Asset.CreatedAt, &out.Asset.UpdatedAt,
			)
		}
		if err != nil {
			return fmt.Errorf("upsert asset: %w", err)
		}
		out.Asset.RepositoryName = repo.Name
		out.Asset.Format = repo.Format
		out.Asset.ContentType = out.Blob.ContentType
		cs := out.Blob.Checksums
		out.Asset.Checksums = &cs
		out.Asset.DownloadURL = BuildDownloadURL(c.baseURL, repo.Name, out.Asset.Path)
		out.Asset.Attributes = map[string]any{}
		_ = json.Unmarshal(outAttrs, &out.Asset.Attributes)
		return nil
	})
	if err != nil {
		// Откатываем созданный блоб при ошибке транзакции БД
		if delErr := bs.HardDelete(ctx, blobInfo.BlobID); delErr != nil && c.logger != nil {
			c.logger.Error("failed to rollback blob after transaction failure", "blob_id", blobInfo.BlobID.ID, "tx_err", err, "delete_err", delErr)
		}
		return nil, err
	}

	// Помечаем старый перезаписанный блоб в soft-delete
	if oldBlobRef != "" && oldBlobRef != blobRef {
		if oldBid, ok := parseBlobRef(oldBlobRef); ok {
			_ = bs.SoftDelete(ctx, oldBid, "asset overwritten: "+cleanPath)
		}
	}

	if c.bus != nil {
		c.bus.Publish("asset.stored", AssetEventPayload{
			RepositoryID:   repo.ID,
			RepositoryName: repo.Name,
			Format:         repo.Format,
			AssetID:        out.Asset.ID,
			ComponentID:    out.Asset.ComponentID,
			Path:           out.Asset.Path,
		})
	}
	return &out, nil
}

// LinkExistingBlob связывает уже записанный (например, через ChunkedUploader или cross-repo mount) блоб с ассетом и компонентом.
func (c *ContentService) LinkExistingBlob(ctx context.Context, repo *Repository, req PutAssetRequest, blobInfo *blobstore.BlobInfo) (*AssetWithBlob, error) {
	if err := c.db.Freeze.CheckWritable(); err != nil {
		return nil, err
	}
	cleanPath, err := NormalizeAssetPath(req.Path)
	if err != nil || cleanPath == "" {
		return nil, ErrInvalidPath
	}
	allowOnce := false
	if repo.Type == TypeHosted && !req.InternalMetadata {
		switch repo.Config.WritePolicy {
		case WritePolicyDeny, WritePolicyReadOnly:
			return nil, ErrWriteDenied
		case WritePolicyAllowOnce:
			allowOnce = true
			var exists bool
			if err := c.db.Pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM assets WHERE repository_id = $1 AND path = $2)`, repo.ID, cleanPath).Scan(&exists); err != nil {
				return nil, fmt.Errorf("check allow_once policy: %w", err)
			} else if exists {
				return nil, ErrAssetAlreadyExists
			}
		}
	}
	if !req.InternalMetadata {
		if bs, bsErr := c.blobMgr.GetByID(repo.BlobStoreID); bsErr == nil {
			if qs, qErr := bs.QuotaStatus(ctx); qErr == nil && qs != nil && qs.IsViolation {
				return nil, fmt.Errorf("%w: %s", ErrQuotaExceeded, qs.Message)
			}
		}
	}

	blobRef := FormatBlobRef(blobInfo.BlobID)
	checksumsJSON, _ := json.Marshal(blobInfo.Checksums)
	attrs := req.Attributes
	if attrs == nil {
		attrs = map[string]any{}
	}
	attrsJSON, _ := json.Marshal(attrs)
	contentType := strings.TrimSpace(req.ContentType)
	if contentType == "" {
		contentType = "application/octet-stream"
	}

	var out AssetWithBlob
	err = c.db.WithTx(ctx, func(tx pgx.Tx) error {
		var compID *uuid.UUID
		if req.Component != nil && req.Component.Name != "" {
			cAttrs := req.Component.Attributes
			if cAttrs == nil {
				cAttrs = map[string]any{}
			}
			cAttrsJSON, _ := json.Marshal(cAttrs)
			normVer := req.Component.NormalizedVersion
			if normVer == "" {
				normVer = req.Component.Version
			}
			baseVer := req.Component.BaseVersion
			if baseVer == "" {
				baseVer = req.Component.Version
			}
			var cid uuid.UUID
			err := tx.QueryRow(ctx, `
				INSERT INTO components (
					repository_id, format, namespace, name, version, normalized_version,
					base_version, kind, prerelease, attributes, entity_version, created_at, updated_at
				)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, 1, NOW(), NOW())
				ON CONFLICT (repository_id, namespace, name, version) DO UPDATE SET
					kind = COALESCE(NULLIF(EXCLUDED.kind, ''), components.kind),
					attributes = components.attributes || EXCLUDED.attributes,
					entity_version = components.entity_version + 1,
					updated_at = NOW()
				RETURNING id
			`, repo.ID, repo.Format, req.Component.Namespace, req.Component.Name, req.Component.Version,
				normVer, baseVer, req.Component.Kind, req.Component.Prerelease, cAttrsJSON,
			).Scan(&cid)
			if err != nil {
				return fmt.Errorf("upsert component: %w", err)
			}
			compID = &cid
		}

		var ipVal any
		if strings.TrimSpace(req.CreatedByIP) != "" {
			ipVal = req.CreatedByIP
		}
		err := tx.QueryRow(ctx, `
			INSERT INTO asset_blobs (blob_store_id, blob_ref, blob_size, content_type, checksums, created_by, created_by_ip, created_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
			ON CONFLICT (blob_ref) DO UPDATE SET content_type = EXCLUDED.content_type
			RETURNING id, blob_store_id, blob_ref, blob_size, content_type, created_by, created_at
		`, repo.BlobStoreID, blobRef, blobInfo.Size, contentType, checksumsJSON, req.CreatedBy, ipVal, blobInfo.BlobID.CreatedAt.UTC()).Scan(
			&out.Blob.ID, &out.Blob.BlobStoreID, &out.Blob.BlobRef, &out.Blob.BlobSize,
			&out.Blob.ContentType, &out.Blob.CreatedBy, &out.Blob.CreatedAt,
		)
		if err != nil {
			return fmt.Errorf("upsert asset_blob: %w", err)
		}
		out.Blob.Checksums = blobInfo.Checksums
		out.Blob.CreatedByIP = req.CreatedByIP

		var outAttrs []byte
		if allowOnce {
			err = tx.QueryRow(ctx, `
				INSERT INTO assets (repository_id, component_id, asset_blob_id, path, kind, blob_size, attributes, created_at, updated_at)
				VALUES ($1, $2, $3, $4, $5, $6, $7, NOW(), NOW())
				ON CONFLICT (repository_id, path) DO NOTHING
				RETURNING id, repository_id, component_id, asset_blob_id, path, kind, blob_size, attributes, last_downloaded, created_at, updated_at
			`, repo.ID, compID, out.Blob.ID, cleanPath, req.Kind, blobInfo.Size, attrsJSON).Scan(
				&out.Asset.ID, &out.Asset.RepositoryID, &out.Asset.ComponentID, &out.Asset.AssetBlobID,
				&out.Asset.Path, &out.Asset.Kind, &out.Asset.BlobSize, &outAttrs,
				&out.Asset.LastDownloaded, &out.Asset.CreatedAt, &out.Asset.UpdatedAt,
			)
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrAssetAlreadyExists
			}
		} else {
			err = tx.QueryRow(ctx, `
				INSERT INTO assets (repository_id, component_id, asset_blob_id, path, kind, blob_size, attributes, created_at, updated_at)
				VALUES ($1, $2, $3, $4, $5, $6, $7, NOW(), NOW())
				ON CONFLICT (repository_id, path) DO UPDATE SET
					component_id = COALESCE(EXCLUDED.component_id, assets.component_id),
					asset_blob_id = EXCLUDED.asset_blob_id,
					kind = EXCLUDED.kind,
					blob_size = EXCLUDED.blob_size,
					attributes = EXCLUDED.attributes,
					updated_at = NOW()
				RETURNING id, repository_id, component_id, asset_blob_id, path, kind, blob_size, attributes, last_downloaded, created_at, updated_at
			`, repo.ID, compID, out.Blob.ID, cleanPath, req.Kind, blobInfo.Size, attrsJSON).Scan(
				&out.Asset.ID, &out.Asset.RepositoryID, &out.Asset.ComponentID, &out.Asset.AssetBlobID,
				&out.Asset.Path, &out.Asset.Kind, &out.Asset.BlobSize, &outAttrs,
				&out.Asset.LastDownloaded, &out.Asset.CreatedAt, &out.Asset.UpdatedAt,
			)
		}
		if err != nil {
			return fmt.Errorf("upsert asset: %w", err)
		}
		out.Asset.RepositoryName = repo.Name
		out.Asset.Format = repo.Format
		out.Asset.ContentType = out.Blob.ContentType
		cs := out.Blob.Checksums
		out.Asset.Checksums = &cs
		out.Asset.DownloadURL = BuildDownloadURL(c.baseURL, repo.Name, out.Asset.Path)
		out.Asset.Attributes = map[string]any{}
		_ = json.Unmarshal(outAttrs, &out.Asset.Attributes)
		return nil
	})
	if err != nil {
		return nil, err
	}
	if c.bus != nil {
		c.bus.Publish("asset.stored", AssetEventPayload{
			RepositoryID:   repo.ID,
			RepositoryName: repo.Name,
			Format:         repo.Format,
			AssetID:        out.Asset.ID,
			ComponentID:    out.Asset.ComponentID,
			Path:           out.Asset.Path,
		})
	}
	return &out, nil
}

// FindAssetBySHA256 ищет ассет в репозитории по его SHA-256 хэшу (используется для OCI blobs и cross-repo mount).
func (c *ContentService) FindAssetBySHA256(ctx context.Context, repoID uuid.UUID, sha256Hex string) (*AssetWithBlob, error) {
	row := c.db.Pool.QueryRow(ctx, selectAssetWithBlobBase+`
		WHERE a.repository_id = $1 AND ab.checksums->>'sha256' = $2
		LIMIT 1
	`, repoID, strings.ToLower(strings.TrimPrefix(sha256Hex, "sha256:")))
	return c.scanAssetWithBlob(row)
}

// ParseBlobRef экспортирует разбор blob_ref в blobstore.BlobID (для OCI cross-repo mount).
func ParseBlobRef(ref string) (blobstore.BlobID, bool) {
	return parseBlobRef(ref)
}

// UpdateAssetAttributes обновляет JSONB-атрибуты существующего ассета (например, last_verified при 304 Not Modified).
func (c *ContentService) UpdateAssetAttributes(ctx context.Context, assetID uuid.UUID, patch map[string]any) error {
	patchJSON, _ := json.Marshal(patch)
	_, err := c.db.Pool.Exec(ctx, `
		UPDATE assets
		SET attributes = attributes || $2::jsonb, updated_at = NOW()
		WHERE id = $1
	`, assetID, patchJSON)
	return err
}

func (c *ContentService) scanAssetWithBlob(row rowScanner) (*AssetWithBlob, error) {
	var (
		out         AssetWithBlob
		attrsRaw    []byte
		checksumRaw []byte
		ipStr       *string
	)
	err := row.Scan(
		&out.Asset.ID, &out.Asset.RepositoryID, &out.Asset.RepositoryName, &out.Asset.Format,
		&out.Asset.ComponentID, &out.Asset.AssetBlobID, &out.Asset.Path, &out.Asset.Kind,
		&out.Asset.BlobSize, &attrsRaw, &out.Asset.LastDownloaded, &out.Asset.CreatedAt, &out.Asset.UpdatedAt,
		&out.Blob.ID, &out.Blob.BlobStoreID, &out.Blob.BlobRef, &out.Blob.BlobSize,
		&out.Blob.ContentType, &checksumRaw, &out.Blob.CreatedBy, &ipStr, &out.Blob.CreatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrAssetNotFound
		}
		return nil, err
	}
	out.Asset.Attributes = map[string]any{}
	_ = json.Unmarshal(attrsRaw, &out.Asset.Attributes)
	_ = json.Unmarshal(checksumRaw, &out.Blob.Checksums)
	if ipStr != nil {
		out.Blob.CreatedByIP = *ipStr
	}
	out.Asset.ContentType = out.Blob.ContentType
	cs := out.Blob.Checksums
	out.Asset.Checksums = &cs
	out.Asset.DownloadURL = BuildDownloadURL(c.baseURL, out.Asset.RepositoryName, out.Asset.Path)
	return &out, nil
}

const selectAssetWithBlobBase = `
	SELECT a.id, a.repository_id, r.name, r.format, a.component_id, a.asset_blob_id,
	       a.path, a.kind, a.blob_size, a.attributes, a.last_downloaded, a.created_at, a.updated_at,
	       ab.id, ab.blob_store_id, ab.blob_ref, ab.blob_size, ab.content_type, ab.checksums,
	       ab.created_by, ab.created_by_ip::text, ab.created_at
	FROM assets a
	JOIN repositories r ON r.id = a.repository_id
	JOIN asset_blobs ab ON ab.id = a.asset_blob_id
`

func (c *ContentService) GetAssetByPath(ctx context.Context, repoID uuid.UUID, assetPath string) (*AssetWithBlob, error) {
	clean, err := NormalizeAssetPath(assetPath)
	if err != nil {
		return nil, err
	}
	row := c.db.Pool.QueryRow(ctx, selectAssetWithBlobBase+` WHERE a.repository_id = $1 AND a.path = $2`, repoID, clean)
	return c.scanAssetWithBlob(row)
}

func (c *ContentService) GetAssetByID(ctx context.Context, assetID uuid.UUID) (*AssetWithBlob, error) {
	row := c.db.Pool.QueryRow(ctx, selectAssetWithBlobBase+` WHERE a.id = $1`, assetID)
	return c.scanAssetWithBlob(row)
}

func (c *ContentService) OpenAssetBlob(ctx context.Context, ab *AssetWithBlob) (io.ReadCloser, *blobstore.BlobInfo, error) {
	st, err := c.blobMgr.GetByID(ab.Blob.BlobStoreID)
	if err != nil {
		return nil, nil, err
	}
	bid, ok := parseBlobRef(ab.Blob.BlobRef)
	if !ok {
		return nil, nil, blobstore.ErrNotFound
	}
	return st.Open(ctx, bid)
}

func (c *ContentService) OpenAssetBlobRange(ctx context.Context, ab *AssetWithBlob, offset, length int64) (io.ReadCloser, *blobstore.BlobInfo, error) {
	st, err := c.blobMgr.GetByID(ab.Blob.BlobStoreID)
	if err != nil {
		return nil, nil, err
	}
	bid, ok := parseBlobRef(ab.Blob.BlobRef)
	if !ok {
		return nil, nil, blobstore.ErrNotFound
	}
	return st.OpenRange(ctx, bid, offset, length)
}

// ListAssetsByRepo возвращает список ассетов репозитория (опционально с фильтром по kind и prefix).
func (c *ContentService) ListAssetsByRepo(ctx context.Context, repoID uuid.UUID, kind, prefix string) ([]AssetWithBlob, error) {
	escapedPrefix := ""
	if prefix != "" {
		escapedPrefix = escapeLikePrefix(prefix)
	}
	rows, err := c.db.Pool.Query(ctx, selectAssetWithBlobBase+`
		WHERE a.repository_id = $1
		  AND ($2 = '' OR a.kind = $2)
		  AND ($3 = '' OR a.path LIKE $3 || '%' ESCAPE '\')
		ORDER BY a.path ASC
	`, repoID, kind, escapedPrefix)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []AssetWithBlob
	for rows.Next() {
		item, err := c.scanAssetWithBlob(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *item)
	}
	return out, rows.Err()
}

// ListComponents возвращает компоненты репозитория с привязанными ассетами.
func (c *ContentService) ListComponents(ctx context.Context, repoID uuid.UUID, limit, offset int) ([]Component, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	if offset < 0 {
		offset = 0
	}
	rows, err := c.db.Pool.Query(ctx, `
		SELECT c.id, c.repository_id, r.name, c.format, c.namespace, c.name, c.version,
		       c.normalized_version, c.base_version, c.kind, c.prerelease, c.attributes,
		       c.entity_version, c.created_at, c.updated_at
		FROM components c
		JOIN repositories r ON r.id = c.repository_id
		WHERE c.repository_id = $1
		ORDER BY c.name ASC, c.version DESC
		LIMIT $2 OFFSET $3
	`, repoID, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []Component
	compIDs := make([]uuid.UUID, 0)
	for rows.Next() {
		var (
			comp     Component
			attrsRaw []byte
		)
		if err := rows.Scan(
			&comp.ID, &comp.RepositoryID, &comp.RepositoryName, &comp.Format,
			&comp.Namespace, &comp.Name, &comp.Version, &comp.NormalizedVersion,
			&comp.BaseVersion, &comp.Kind, &comp.Prerelease, &attrsRaw,
			&comp.EntityVersion, &comp.CreatedAt, &comp.UpdatedAt,
		); err != nil {
			return nil, err
		}
		comp.Attributes = map[string]any{}
		_ = json.Unmarshal(attrsRaw, &comp.Attributes)
		comp.Assets = []Asset{}
		list = append(list, comp)
		compIDs = append(compIDs, comp.ID)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(compIDs) == 0 {
		return []Component{}, nil
	}

	// Подгружаем ассеты одним запросом
	aRows, err := c.db.Pool.Query(ctx, selectAssetWithBlobBase+` WHERE a.component_id = ANY($1) ORDER BY a.path ASC`, compIDs)
	if err != nil {
		return nil, fmt.Errorf("list component assets: %w", err)
	}
	defer aRows.Close()
	byComp := make(map[uuid.UUID][]Asset, len(compIDs))
	for aRows.Next() {
		ab, scanErr := c.scanAssetWithBlob(aRows)
		if scanErr != nil {
			return nil, fmt.Errorf("scan component asset: %w", scanErr)
		}
		if ab.Asset.ComponentID != nil {
			byComp[*ab.Asset.ComponentID] = append(byComp[*ab.Asset.ComponentID], ab.Asset)
		}
	}
	if err := aRows.Err(); err != nil {
		return nil, fmt.Errorf("iterate component assets: %w", err)
	}
	for i := range list {
		if assets, ok := byComp[list[i].ID]; ok {
			list[i].Assets = assets
		}
	}
	return list, nil
}

// GetComponent возвращает один компонент со всеми его ассетами.
func (c *ContentService) GetComponent(ctx context.Context, componentID uuid.UUID) (*Component, error) {
	var (
		comp     Component
		attrsRaw []byte
	)
	err := c.db.Pool.QueryRow(ctx, `
		SELECT c.id, c.repository_id, r.name, c.format, c.namespace, c.name, c.version,
		       c.normalized_version, c.base_version, c.kind, c.prerelease, c.attributes,
		       c.entity_version, c.created_at, c.updated_at
		FROM components c
		JOIN repositories r ON r.id = c.repository_id
		WHERE c.id = $1
	`, componentID).Scan(
		&comp.ID, &comp.RepositoryID, &comp.RepositoryName, &comp.Format,
		&comp.Namespace, &comp.Name, &comp.Version, &comp.NormalizedVersion,
		&comp.BaseVersion, &comp.Kind, &comp.Prerelease, &attrsRaw,
		&comp.EntityVersion, &comp.CreatedAt, &comp.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrComponentNotFound
		}
		return nil, err
	}
	comp.Attributes = map[string]any{}
	_ = json.Unmarshal(attrsRaw, &comp.Attributes)
	comp.Assets = []Asset{}

	aRows, err := c.db.Pool.Query(ctx, selectAssetWithBlobBase+` WHERE a.component_id = $1 ORDER BY a.path ASC`, comp.ID)
	if err != nil {
		return nil, fmt.Errorf("list assets for component %s: %w", comp.ID, err)
	}
	defer aRows.Close()
	for aRows.Next() {
		ab, scanErr := c.scanAssetWithBlob(aRows)
		if scanErr != nil {
			return nil, fmt.Errorf("scan asset for component %s: %w", comp.ID, scanErr)
		}
		comp.Assets = append(comp.Assets, ab.Asset)
	}
	if err := aRows.Err(); err != nil {
		return nil, fmt.Errorf("iterate assets for component %s: %w", comp.ID, err)
	}
	return &comp, nil
}

// DeleteAsset удаляет ассет по пути, подчищает осиротевший компонент и переводит блоб в soft-delete.
func (c *ContentService) DeleteAsset(ctx context.Context, repo *Repository, assetPath string) error {
	if err := c.db.Freeze.CheckWritable(); err != nil {
		return err
	}
	ab, err := c.GetAssetByPath(ctx, repo.ID, assetPath)
	if err != nil {
		return err
	}
	return c.deleteAssetInternal(ctx, ab)
}

func (c *ContentService) DeleteAssetByID(ctx context.Context, assetID uuid.UUID) (*AssetWithBlob, error) {
	if err := c.db.Freeze.CheckWritable(); err != nil {
		return nil, err
	}
	ab, err := c.GetAssetByID(ctx, assetID)
	if err != nil {
		return nil, err
	}
	if err := c.deleteAssetInternal(ctx, ab); err != nil {
		return nil, err
	}
	return ab, nil
}

func (c *ContentService) deleteAssetInternal(ctx context.Context, ab *AssetWithBlob) error {
	err := c.db.WithTx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM assets WHERE id = $1`, ab.Asset.ID); err != nil {
			return err
		}
		// Если у компонента больше нет ассетов — удаляем компонент (каскадно удалит search_index)
		if ab.Asset.ComponentID != nil {
			var rem int
			if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM assets WHERE component_id = $1`, *ab.Asset.ComponentID).Scan(&rem); err == nil && rem == 0 {
				_, _ = tx.Exec(ctx, `DELETE FROM components WHERE id = $1`, *ab.Asset.ComponentID)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}

	// Помечаем блоб в soft-delete, если он нигде не используется
	var stillUsed bool
	_ = c.db.Pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM assets WHERE asset_blob_id = $1)`, ab.Blob.ID).Scan(&stillUsed)
	if !stillUsed {
		if st, err := c.blobMgr.GetByID(ab.Blob.BlobStoreID); err == nil {
			if bid, ok := parseBlobRef(ab.Blob.BlobRef); ok {
				_ = st.SoftDelete(ctx, bid, "asset deleted: "+ab.Asset.Path)
			}
		}
	}

	if c.bus != nil {
		c.bus.Publish("asset.deleted", AssetEventPayload{
			RepositoryID:   ab.Asset.RepositoryID,
			RepositoryName: ab.Asset.RepositoryName,
			Format:         ab.Asset.Format,
			AssetID:        ab.Asset.ID,
			ComponentID:    ab.Asset.ComponentID,
			Path:           ab.Asset.Path,
		})
	}
	return nil
}

// DeleteComponent удаляет компонент и все его ассеты.
func (c *ContentService) DeleteComponent(ctx context.Context, componentID uuid.UUID) (*Component, error) {
	if err := c.db.Freeze.CheckWritable(); err != nil {
		return nil, err
	}
	comp, err := c.GetComponent(ctx, componentID)
	if err != nil {
		return nil, err
	}
	for _, a := range comp.Assets {
		_, _ = c.DeleteAssetByID(ctx, a.ID)
	}
	_, _ = c.db.Pool.Exec(ctx, `DELETE FROM components WHERE id = $1`, componentID)
	return comp, nil
}

// TouchLastDownloaded ставит обновление last_downloaded в неблокирующую очередь батчинга.
func (c *ContentService) TouchLastDownloaded(assetID uuid.UUID) {
	c.dlMu.Lock()
	if !c.dlClosed {
		c.dlBatch[assetID] = time.Now().UTC()
	}
	c.dlMu.Unlock()
}

func (c *ContentService) downloadFlushLoop() {
	defer close(c.dlDone)
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()

	flush := func() {
		c.dlMu.Lock()
		if len(c.dlBatch) == 0 {
			c.dlMu.Unlock()
			return
		}
		snapshot := c.dlBatch
		c.dlBatch = make(map[uuid.UUID]time.Time)
		c.dlMu.Unlock()

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		for id, ts := range snapshot {
			_, _ = c.db.Pool.Exec(ctx, `UPDATE assets SET last_downloaded = $2 WHERE id = $1`, id, ts)
		}
	}

	for {
		select {
		case <-c.dlStop:
			flush()
			return
		case <-ticker.C:
			flush()
		}
	}
}

// DefaultMaxArtifactBytes ограничивает максимальный размер одиночного артефакта при загрузке и проксировании (4 GiB).
const DefaultMaxArtifactBytes int64 = 4 << 30

type limitedUploadReader struct {
	r         io.Reader
	remaining int64
}

func (l *limitedUploadReader) Read(p []byte) (int, error) {
	if l.remaining <= 0 {
		var probe [1]byte
		n, err := l.r.Read(probe[:])
		if n > 0 {
			return 0, ErrPayloadTooLarge
		}
		if err != nil {
			return 0, err
		}
		return 0, io.EOF
	}
	if int64(len(p)) > l.remaining {
		p = p[:l.remaining]
	}
	n, err := l.r.Read(p)
	l.remaining -= int64(n)
	return n, err
}

// NewLimitedUploadReader ограничивает чтение из r пределом maxBytes, возвращая ErrPayloadTooLarge при превышении.
func NewLimitedUploadReader(r io.Reader, maxBytes int64) io.Reader {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxArtifactBytes
	}
	return &limitedUploadReader{r: r, remaining: maxBytes}
}
