package search

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"artifact-registry/internal/blobstore"
	"artifact-registry/internal/database"
	"artifact-registry/internal/events"
	"artifact-registry/internal/repository"
	"artifact-registry/internal/security"

	"github.com/google/uuid"
)

// Query задаёт параметры поиска компонентов и ассетов.
type Query struct {
	Q                 string
	Repository        string
	Format            string
	Namespace         string
	Name              string
	Version           string
	MD5               string
	SHA1              string
	SHA256            string
	SHA512            string
	Limit             int
	ContinuationToken string
}

// ComponentSearchItem — элемент выдачи /api/v1/search.
type ComponentSearchItem struct {
	ID             uuid.UUID          `json:"id"`
	RepositoryID   uuid.UUID          `json:"repository_id"`
	RepositoryName string             `json:"repository_name"`
	Format         string             `json:"format"`
	Namespace      string             `json:"namespace"`
	Name           string             `json:"name"`
	Version        string             `json:"version"`
	Prerelease     bool               `json:"prerelease"`
	Attributes     map[string]any     `json:"attributes"`
	Assets         []repository.Asset `json:"assets"`
	LastModified   time.Time          `json:"last_modified"`
}

// ComponentSearchResult — ответ /api/v1/search с курсорной пагинацией.
type ComponentSearchResult struct {
	Items             []ComponentSearchItem `json:"items"`
	ContinuationToken string                `json:"continuation_token,omitempty"`
}

// AssetSearchResult — ответ /api/v1/search/assets с курсорной пагинацией.
type AssetSearchResult struct {
	Items             []repository.Asset `json:"items"`
	ContinuationToken string             `json:"continuation_token,omitempty"`
}

// Service отвечает за асинхронную индексацию search_index и полнотекстовый поиск PostgreSQL (TSVECTOR + pg_trgm).
type Service struct {
	db      *database.DB
	repoMgr *repository.Manager
	baseURL string
	logger  *slog.Logger

	mu      sync.Mutex
	pending map[uuid.UUID]struct{}
	stopCh  chan struct{}
	doneCh  chan struct{}
	closed  bool
}

func NewService(db *database.DB, repoMgr *repository.Manager, bus *events.Bus, baseURL string, logger *slog.Logger) *Service {
	s := &Service{
		db:      db,
		repoMgr: repoMgr,
		baseURL: strings.TrimRight(baseURL, "/"),
		logger:  logger,
		pending: make(map[uuid.UUID]struct{}),
		stopCh:  make(chan struct{}),
		doneCh:  make(chan struct{}),
	}
	if bus != nil {
		bus.Subscribe("asset.stored", func(ev events.Event) {
			if p, ok := ev.Payload.(repository.AssetEventPayload); ok && p.ComponentID != nil {
				s.enqueue(*p.ComponentID)
			}
		})
		bus.Subscribe("asset.deleted", func(ev events.Event) {
			if p, ok := ev.Payload.(repository.AssetEventPayload); ok && p.ComponentID != nil {
				s.enqueue(*p.ComponentID)
			}
		})
	}
	go s.indexLoop()
	return s
}

func (s *Service) Close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	close(s.stopCh)
	s.mu.Unlock()
	<-s.doneCh
}

func (s *Service) enqueue(componentID uuid.UUID) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.pending[componentID] = struct{}{}
	shouldFlush := len(s.pending) >= 50
	s.mu.Unlock()
	if shouldFlush {
		s.flushNow()
	}
}

func (s *Service) indexLoop() {
	defer close(s.doneCh)
	ticker := time.NewTicker(400 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-s.stopCh:
			s.flushNow()
			return
		case <-ticker.C:
			s.flushNow()
		}
	}
}

func (s *Service) flushNow() {
	s.mu.Lock()
	if len(s.pending) == 0 {
		s.mu.Unlock()
		return
	}
	ids := make([]uuid.UUID, 0, len(s.pending))
	for id := range s.pending {
		ids = append(ids, id)
	}
	s.pending = make(map[uuid.UUID]struct{})
	s.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	for _, id := range ids {
		if err := s.IndexComponent(ctx, id); err != nil {
			s.logger.Warn("search index component failed", "component_id", id, "error", err)
		}
	}
}

// IndexComponent пересчитывает запись search_index для указанного компонента.
func (s *Service) IndexComponent(ctx context.Context, componentID uuid.UUID) error {
	_, err := s.db.Pool.Exec(ctx, `
		WITH agg AS (
			SELECT
				c.id AS component_id,
				c.repository_id,
				r.name AS repository_name,
				c.format,
				c.namespace,
				c.name,
				c.version,
				c.normalized_version,
				c.prerelease,
				c.attributes,
				c.entity_version,
				c.updated_at,
				COALESCE(STRING_AGG(
					COALESCE(ab.checksums->>'md5', '') || ' ' ||
					COALESCE(ab.checksums->>'sha1', '') || ' ' ||
					COALESCE(ab.checksums->>'sha256', '') || ' ' ||
					COALESCE(ab.checksums->>'sha512', ''), ' '
				), '') AS checksums_text,
				COALESCE(STRING_AGG(a.path, ' '), '') AS paths_text
			FROM components c
			JOIN repositories r ON r.id = c.repository_id
			LEFT JOIN assets a ON a.component_id = c.id
			LEFT JOIN asset_blobs ab ON ab.id = a.asset_blob_id
			WHERE c.id = $1
			GROUP BY c.id, r.name
		)
		INSERT INTO search_index (
			component_id, repository_id, repository_name, format, namespace, name, version,
			normalized_version, prerelease, checksums_text, paths_text, format_attrs,
			search_vector, entity_version, last_modified
		)
		SELECT
			component_id, repository_id, repository_name, format, namespace, name, version,
			normalized_version, prerelease, checksums_text, paths_text, attributes,
			setweight(to_tsvector('simple', COALESCE(name, '')), 'A') ||
			setweight(to_tsvector('simple', COALESCE(namespace, '') || ' ' || COALESCE(version, '')), 'B') ||
			setweight(to_tsvector('simple', COALESCE(paths_text, '') || ' ' || COALESCE(checksums_text, '') || ' ' || COALESCE(attributes::text, '')), 'C'),
			entity_version,
			updated_at
		FROM agg
		ON CONFLICT (component_id) DO UPDATE SET
			repository_name = EXCLUDED.repository_name,
			format = EXCLUDED.format,
			namespace = EXCLUDED.namespace,
			name = EXCLUDED.name,
			version = EXCLUDED.version,
			normalized_version = EXCLUDED.normalized_version,
			prerelease = EXCLUDED.prerelease,
			checksums_text = EXCLUDED.checksums_text,
			paths_text = EXCLUDED.paths_text,
			format_attrs = EXCLUDED.format_attrs,
			search_vector = EXCLUDED.search_vector,
			entity_version = EXCLUDED.entity_version,
			last_modified = EXCLUDED.last_modified
	`, componentID)
	return err
}

// RebuildRepository полностью перестраивает search_index для всех компонентов репозитория.
func (s *Service) RebuildRepository(ctx context.Context, repoID uuid.UUID) error {
	if err := s.db.Freeze.CheckWritable(); err != nil {
		return err
	}
	if _, err := s.db.Pool.Exec(ctx, `DELETE FROM search_index WHERE repository_id = $1`, repoID); err != nil {
		return err
	}
	rows, err := s.db.Pool.Query(ctx, `SELECT id FROM components WHERE repository_id = $1`, repoID)
	if err != nil {
		return err
	}
	defer rows.Close()

	var ids []uuid.UUID
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			return err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, id := range ids {
		if err := s.IndexComponent(ctx, id); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) allowedRepositoryIDs(p *security.Principal) []uuid.UUID {
	repos := s.repoMgr.List()
	var ids []uuid.UUID
	for _, r := range repos {
		permRead := fmt.Sprintf("ar:repository-view:%s:%s:read", r.Format, r.Name)
		permBrowse := fmt.Sprintf("ar:repository-view:%s:%s:browse", r.Format, r.Name)
		if p != nil && (p.HasPermission(permRead) || p.HasPermission(permBrowse)) {
			ids = append(ids, r.ID)
		}
	}
	return ids
}

func decodeOffsetToken(tok string) int {
	if tok == "" {
		return 0
	}
	b, err := base64.RawURLEncoding.DecodeString(tok)
	if err != nil {
		return 0
	}
	n, err := strconv.Atoi(string(b))
	if err != nil || n < 0 {
		return 0
	}
	return n
}

const keysetTokenPrefix = "k:"

type componentCursor struct {
	T  string `json:"t"`
	N  string `json:"n"`
	ID string `json:"id"`
}

type assetCursor struct {
	T  string `json:"t"`
	P  string `json:"p"`
	ID string `json:"id"`
}

func encodeComponentCursor(t time.Time, name string, id uuid.UUID) string {
	raw, _ := json.Marshal(componentCursor{
		T:  t.UTC().Format(time.RFC3339Nano),
		N:  name,
		ID: id.String(),
	})
	return keysetTokenPrefix + base64.RawURLEncoding.EncodeToString(raw)
}

func decodeComponentCursor(tok string) (time.Time, string, uuid.UUID, bool) {
	if !strings.HasPrefix(tok, keysetTokenPrefix) {
		return time.Time{}, "", uuid.Nil, false
	}
	b, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(tok, keysetTokenPrefix))
	if err != nil {
		return time.Time{}, "", uuid.Nil, false
	}
	var c componentCursor
	if err := json.Unmarshal(b, &c); err != nil {
		return time.Time{}, "", uuid.Nil, false
	}
	tm, err := time.Parse(time.RFC3339Nano, c.T)
	if err != nil {
		return time.Time{}, "", uuid.Nil, false
	}
	id, err := uuid.Parse(c.ID)
	if err != nil {
		return time.Time{}, "", uuid.Nil, false
	}
	return tm, c.N, id, true
}

func encodeAssetCursor(t time.Time, path string, id uuid.UUID) string {
	raw, _ := json.Marshal(assetCursor{
		T:  t.UTC().Format(time.RFC3339Nano),
		P:  path,
		ID: id.String(),
	})
	return keysetTokenPrefix + base64.RawURLEncoding.EncodeToString(raw)
}

func decodeAssetCursor(tok string) (time.Time, string, uuid.UUID, bool) {
	if !strings.HasPrefix(tok, keysetTokenPrefix) {
		return time.Time{}, "", uuid.Nil, false
	}
	b, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(tok, keysetTokenPrefix))
	if err != nil {
		return time.Time{}, "", uuid.Nil, false
	}
	var c assetCursor
	if err := json.Unmarshal(b, &c); err != nil {
		return time.Time{}, "", uuid.Nil, false
	}
	tm, err := time.Parse(time.RFC3339Nano, c.T)
	if err != nil {
		return time.Time{}, "", uuid.Nil, false
	}
	id, err := uuid.Parse(c.ID)
	if err != nil {
		return time.Time{}, "", uuid.Nil, false
	}
	return tm, c.P, id, true
}

func encodeOffsetToken(offset int) string {
	return base64.RawURLEncoding.EncodeToString([]byte(strconv.Itoa(offset)))
}

// SearchComponents выполняет полнотекстовый и атрибутный поиск компонентов с RBAC-фильтрацией в SQL.
func (s *Service) SearchComponents(ctx context.Context, p *security.Principal, q Query) (*ComponentSearchResult, error) {
	s.flushNow()

	allowed := s.allowedRepositoryIDs(p)
	if len(allowed) == 0 {
		return &ComponentSearchResult{Items: []ComponentSearchItem{}}, nil
	}

	limit := q.Limit
	if limit <= 0 || limit > 100 {
		limit = 30
	}
	curT, curName, curID, hasKeyset := decodeComponentCursor(q.ContinuationToken)
	offset := 0
	if !hasKeyset {
		offset = decodeOffsetToken(q.ContinuationToken)
	}

	args := []any{allowed}
	where := []string{"si.repository_id = ANY($1)"}
	addArg := func(v any) string {
		args = append(args, v)
		return fmt.Sprintf("$%d", len(args))
	}

	if v := strings.TrimSpace(q.Repository); v != "" {
		where = append(where, "si.repository_name = "+addArg(v))
	}
	if v := strings.TrimSpace(q.Format); v != "" {
		where = append(where, "si.format = "+addArg(strings.ToLower(v)))
	}
	if v := strings.TrimSpace(q.Namespace); v != "" {
		where = append(where, "si.namespace ILIKE "+addArg("%"+v+"%"))
	}
	if v := strings.TrimSpace(q.Name); v != "" {
		where = append(where, "si.name ILIKE "+addArg("%"+v+"%"))
	}
	if v := strings.TrimSpace(q.Version); v != "" {
		where = append(where, "si.version ILIKE "+addArg("%"+v+"%"))
	}
	for _, hashVal := range []string{q.MD5, q.SHA1, q.SHA256, q.SHA512} {
		if hv := strings.TrimSpace(hashVal); hv != "" {
			where = append(where, "si.checksums_text ILIKE "+addArg("%"+hv+"%"))
		}
	}
	if v := strings.TrimSpace(q.Q); v != "" {
		phQ := addArg(v)
		phLike := addArg("%" + v + "%")
		where = append(where, fmt.Sprintf(
			"(si.search_vector @@ websearch_to_tsquery('simple', %s) OR si.name ILIKE %s OR si.namespace ILIKE %s OR si.paths_text ILIKE %s OR si.checksums_text ILIKE %s)",
			phQ, phLike, phLike, phLike, phLike,
		))
	}

	if hasKeyset {
		phT := addArg(curT)
		phN := addArg(curName)
		phID := addArg(curID)
		where = append(where, fmt.Sprintf(
			"(si.last_modified < %s OR (si.last_modified = %s AND (si.name > %s OR (si.name = %s AND si.component_id > %s))))",
			phT, phT, phN, phN, phID,
		))
	}

	phLimit := addArg(limit + 1)
	offsetClause := ""
	if !hasKeyset && offset > 0 {
		offsetClause = " OFFSET " + addArg(offset)
	}

	sqlQuery := fmt.Sprintf(`
		SELECT si.component_id, si.repository_id, si.repository_name, si.format,
		       si.namespace, si.name, si.version, si.prerelease, si.format_attrs, si.last_modified
		FROM search_index si
		WHERE %s
		ORDER BY si.last_modified DESC, si.name ASC, si.component_id ASC
		LIMIT %s%s
	`, strings.Join(where, " AND "), phLimit, offsetClause)

	rows, err := s.db.Pool.Query(ctx, sqlQuery, args...)
	if err != nil {
		return nil, fmt.Errorf("search components: %w", err)
	}
	defer rows.Close()

	var items []ComponentSearchItem
	var compIDs []uuid.UUID
	for rows.Next() {
		var (
			it       ComponentSearchItem
			attrsRaw []byte
		)
		if err := rows.Scan(
			&it.ID, &it.RepositoryID, &it.RepositoryName, &it.Format,
			&it.Namespace, &it.Name, &it.Version, &it.Prerelease, &attrsRaw, &it.LastModified,
		); err != nil {
			return nil, err
		}
		it.Attributes = map[string]any{}
		_ = json.Unmarshal(attrsRaw, &it.Attributes)
		it.Assets = []repository.Asset{}
		items = append(items, it)
		compIDs = append(compIDs, it.ID)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	var nextTok string
	if len(items) > limit {
		items = items[:limit]
		compIDs = compIDs[:limit]
		last := items[limit-1]
		nextTok = encodeComponentCursor(last.LastModified, last.Name, last.ID)
	}

	if len(compIDs) > 0 {
		aRows, err := s.db.Pool.Query(ctx, `
			SELECT a.id, a.repository_id, r.name, r.format, a.component_id, a.asset_blob_id,
			       a.path, a.kind, a.blob_size, ab.content_type, ab.checksums, a.attributes,
			       a.last_downloaded, a.created_at, a.updated_at
			FROM assets a
			JOIN repositories r ON r.id = a.repository_id
			JOIN asset_blobs ab ON ab.id = a.asset_blob_id
			WHERE a.component_id = ANY($1)
			ORDER BY a.path ASC
		`, compIDs)
		if err != nil {
			return nil, fmt.Errorf("search component assets: %w", err)
		}
		defer aRows.Close()
		byComp := make(map[uuid.UUID][]repository.Asset)
		for aRows.Next() {
			var (
				a       repository.Asset
				csRaw   []byte
				attrRaw []byte
			)
			if err := aRows.Scan(
				&a.ID, &a.RepositoryID, &a.RepositoryName, &a.Format, &a.ComponentID, &a.AssetBlobID,
				&a.Path, &a.Kind, &a.BlobSize, &a.ContentType, &csRaw, &attrRaw,
				&a.LastDownloaded, &a.CreatedAt, &a.UpdatedAt,
			); err != nil {
				return nil, fmt.Errorf("scan search component asset: %w", err)
			}
			if a.ComponentID != nil {
				var cs blobstore.Checksums
				_ = json.Unmarshal(csRaw, &cs)
				a.Checksums = &cs
				a.Attributes = map[string]any{}
				_ = json.Unmarshal(attrRaw, &a.Attributes)
				a.DownloadURL = repository.BuildDownloadURL(s.baseURL, a.RepositoryName, a.Path)
				byComp[*a.ComponentID] = append(byComp[*a.ComponentID], a)
			}
		}
		if err := aRows.Err(); err != nil {
			return nil, fmt.Errorf("iterate search component assets: %w", err)
		}
		for i := range items {
			if al, ok := byComp[items[i].ID]; ok {
				items[i].Assets = al
			}
		}
	}

	if items == nil {
		items = []ComponentSearchItem{}
	}
	return &ComponentSearchResult{
		Items:             items,
		ContinuationToken: nextTok,
	}, nil
}

// SearchAssets выполняет поиск непосредственно по ассетам (включая хэши, путь и координаты).
func (s *Service) SearchAssets(ctx context.Context, p *security.Principal, q Query) (*AssetSearchResult, error) {
	allowed := s.allowedRepositoryIDs(p)
	if len(allowed) == 0 {
		return &AssetSearchResult{Items: []repository.Asset{}}, nil
	}

	limit := q.Limit
	if limit <= 0 || limit > 100 {
		limit = 30
	}
	curT, curPath, curID, hasKeyset := decodeAssetCursor(q.ContinuationToken)
	offset := 0
	if !hasKeyset {
		offset = decodeOffsetToken(q.ContinuationToken)
	}

	args := []any{allowed}
	where := []string{"a.repository_id = ANY($1)"}
	addArg := func(v any) string {
		args = append(args, v)
		return fmt.Sprintf("$%d", len(args))
	}

	if v := strings.TrimSpace(q.Repository); v != "" {
		where = append(where, "r.name = "+addArg(v))
	}
	if v := strings.TrimSpace(q.Format); v != "" {
		where = append(where, "r.format = "+addArg(strings.ToLower(v)))
	}
	if v := strings.TrimSpace(q.Namespace); v != "" {
		where = append(where, "COALESCE(c.namespace, '') ILIKE "+addArg("%"+v+"%"))
	}
	if v := strings.TrimSpace(q.Name); v != "" {
		ph := addArg("%" + v + "%")
		where = append(where, fmt.Sprintf("(COALESCE(c.name, '') ILIKE %s OR a.path ILIKE %s)", ph, ph))
	}
	if v := strings.TrimSpace(q.Version); v != "" {
		where = append(where, "COALESCE(c.version, '') ILIKE "+addArg("%"+v+"%"))
	}
	if v := strings.TrimSpace(q.MD5); v != "" {
		where = append(where, "ab.checksums->>'md5' = "+addArg(strings.ToLower(v)))
	}
	if v := strings.TrimSpace(q.SHA1); v != "" {
		where = append(where, "ab.checksums->>'sha1' = "+addArg(strings.ToLower(v)))
	}
	if v := strings.TrimSpace(q.SHA256); v != "" {
		where = append(where, "ab.checksums->>'sha256' = "+addArg(strings.ToLower(v)))
	}
	if v := strings.TrimSpace(q.SHA512); v != "" {
		where = append(where, "ab.checksums->>'sha512' = "+addArg(strings.ToLower(v)))
	}
	if v := strings.TrimSpace(q.Q); v != "" {
		ph := addArg("%" + v + "%")
		where = append(where, fmt.Sprintf(
			"(a.path ILIKE %s OR COALESCE(c.name, '') ILIKE %s OR COALESCE(c.version, '') ILIKE %s OR ab.checksums::text ILIKE %s)",
			ph, ph, ph, ph,
		))
	}

	if hasKeyset {
		phT := addArg(curT)
		phP := addArg(curPath)
		phID := addArg(curID)
		where = append(where, fmt.Sprintf(
			"(a.updated_at < %s OR (a.updated_at = %s AND (a.path > %s OR (a.path = %s AND a.id > %s))))",
			phT, phT, phP, phP, phID,
		))
	}

	phLimit := addArg(limit + 1)
	offsetClause := ""
	if !hasKeyset && offset > 0 {
		offsetClause = " OFFSET " + addArg(offset)
	}

	sqlQuery := fmt.Sprintf(`
		SELECT a.id, a.repository_id, r.name, r.format, a.component_id, a.asset_blob_id,
		       a.path, a.kind, a.blob_size, ab.content_type, ab.checksums, a.attributes,
		       a.last_downloaded, a.created_at, a.updated_at
		FROM assets a
		JOIN repositories r ON r.id = a.repository_id
		JOIN asset_blobs ab ON ab.id = a.asset_blob_id
		LEFT JOIN components c ON c.id = a.component_id
		WHERE %s
		ORDER BY a.updated_at DESC, a.path ASC, a.id ASC
		LIMIT %s%s
	`, strings.Join(where, " AND "), phLimit, offsetClause)

	rows, err := s.db.Pool.Query(ctx, sqlQuery, args...)
	if err != nil {
		return nil, fmt.Errorf("search assets: %w", err)
	}
	defer rows.Close()

	var items []repository.Asset
	for rows.Next() {
		var (
			a       repository.Asset
			csRaw   []byte
			attrRaw []byte
		)
		if err := rows.Scan(
			&a.ID, &a.RepositoryID, &a.RepositoryName, &a.Format, &a.ComponentID, &a.AssetBlobID,
			&a.Path, &a.Kind, &a.BlobSize, &a.ContentType, &csRaw, &attrRaw,
			&a.LastDownloaded, &a.CreatedAt, &a.UpdatedAt,
		); err != nil {
			return nil, err
		}
		var cs blobstore.Checksums
		_ = json.Unmarshal(csRaw, &cs)
		a.Checksums = &cs
		a.Attributes = map[string]any{}
		_ = json.Unmarshal(attrRaw, &a.Attributes)
		a.DownloadURL = repository.BuildDownloadURL(s.baseURL, a.RepositoryName, a.Path)
		items = append(items, a)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	var nextTok string
	if len(items) > limit {
		items = items[:limit]
		last := items[limit-1]
		nextTok = encodeAssetCursor(last.UpdatedAt, last.Path, last.ID)
	}
	if items == nil {
		items = []repository.Asset{}
	}
	return &AssetSearchResult{
		Items:             items,
		ContinuationToken: nextTok,
	}, nil
}
