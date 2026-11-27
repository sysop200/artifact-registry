package selector

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"artifact-registry/internal/database"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

var (
	ErrSelectorNotFound = errors.New("Content Selector не найден")
	ErrSelectorExists   = errors.New("Content Selector с таким именем уже существует")
)

// ContentSelector — модель таблицы content_selectors.
type ContentSelector struct {
	ID          uuid.UUID `json:"id"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	Expression  string    `json:"expression"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// PreviewItem — строка предпросмотра совпавших ассетов.
type PreviewItem struct {
	AssetID        uuid.UUID `json:"asset_id"`
	RepositoryName string    `json:"repository_name"`
	Format         string    `json:"format"`
	Path           string    `json:"path"`
	ComponentName  string    `json:"component_name,omitempty"`
	Version        string    `json:"version,omitempty"`
	BlobSize       int64     `json:"blob_size"`
}

// SelectorPreviewResult — ответ /api/v1/content-selectors/preview.
type SelectorPreviewResult struct {
	CompiledSQL string        `json:"compiled_sql"`
	TotalCount  int           `json:"total_count"`
	Items       []PreviewItem `json:"items"`
}

// Service управляет Content Selectors и выполняет предпросмотр CSEL по PostgreSQL.
type Service struct {
	db *database.DB
}

func NewService(db *database.DB) *Service {
	return &Service{db: db}
}

func (s *Service) List(ctx context.Context) ([]ContentSelector, error) {
	rows, err := s.db.Pool.Query(ctx, `
		SELECT id, name, description, expression, created_at, updated_at
		FROM content_selectors
		ORDER BY name ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []ContentSelector
	for rows.Next() {
		var cs ContentSelector
		if err := rows.Scan(&cs.ID, &cs.Name, &cs.Description, &cs.Expression, &cs.CreatedAt, &cs.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, cs)
	}
	if out == nil {
		out = []ContentSelector{}
	}
	return out, rows.Err()
}

func (s *Service) Get(ctx context.Context, name string) (*ContentSelector, error) {
	var cs ContentSelector
	err := s.db.Pool.QueryRow(ctx, `
		SELECT id, name, description, expression, created_at, updated_at
		FROM content_selectors WHERE name = $1
	`, name).Scan(&cs.ID, &cs.Name, &cs.Description, &cs.Expression, &cs.CreatedAt, &cs.UpdatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrSelectorNotFound
		}
		return nil, err
	}
	return &cs, nil
}

func (s *Service) Create(ctx context.Context, name, description, expression string) (*ContentSelector, error) {
	if err := s.db.Freeze.CheckWritable(); err != nil {
		return nil, err
	}
	name = strings.TrimSpace(name)
	expression = strings.TrimSpace(expression)
	if name == "" {
		return nil, fmt.Errorf("имя Content Selector обязательно")
	}
	if _, err := Parse(expression); err != nil {
		return nil, err
	}
	var cs ContentSelector
	err := s.db.Pool.QueryRow(ctx, `
		INSERT INTO content_selectors (name, description, expression, created_at, updated_at)
		VALUES ($1, $2, $3, NOW(), NOW())
		RETURNING id, name, description, expression, created_at, updated_at
	`, name, description, expression).Scan(&cs.ID, &cs.Name, &cs.Description, &cs.Expression, &cs.CreatedAt, &cs.UpdatedAt)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return nil, ErrSelectorExists
		}
		return nil, err
	}
	return &cs, nil
}

func (s *Service) Update(ctx context.Context, name, description, expression string) (*ContentSelector, error) {
	if err := s.db.Freeze.CheckWritable(); err != nil {
		return nil, err
	}
	expression = strings.TrimSpace(expression)
	if _, err := Parse(expression); err != nil {
		return nil, err
	}
	var cs ContentSelector
	err := s.db.Pool.QueryRow(ctx, `
		UPDATE content_selectors
		SET description = $2, expression = $3, updated_at = NOW()
		WHERE name = $1
		RETURNING id, name, description, expression, created_at, updated_at
	`, name, description, expression).Scan(&cs.ID, &cs.Name, &cs.Description, &cs.Expression, &cs.CreatedAt, &cs.UpdatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrSelectorNotFound
		}
		return nil, err
	}
	return &cs, nil
}

func (s *Service) Delete(ctx context.Context, name string) error {
	if err := s.db.Freeze.CheckWritable(); err != nil {
		return err
	}
	tag, err := s.db.Pool.Exec(ctx, `DELETE FROM content_selectors WHERE name = $1`, name)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrSelectorNotFound
	}
	return nil
}

// Preview выполняет скомпилированное CSEL-выражение по таблицам assets/components/repositories.
func (s *Service) Preview(ctx context.Context, expression, repoName string, limit int) (*SelectorPreviewResult, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	whereSQL, args, err := CompileToSQL(expression, 1)
	if err != nil {
		return nil, err
	}

	fullWhere := whereSQL
	if strings.TrimSpace(repoName) != "" {
		args = append(args, strings.TrimSpace(repoName))
		fullWhere = fmt.Sprintf("(%s) AND r.name = $%d", whereSQL, len(args))
	}

	var total int
	countQ := fmt.Sprintf(`
		SELECT COUNT(*)
		FROM assets a
		JOIN repositories r ON r.id = a.repository_id
		LEFT JOIN components c ON c.id = a.component_id
		WHERE %s
	`, fullWhere)
	if err := s.db.Pool.QueryRow(ctx, countQ, args...).Scan(&total); err != nil {
		return nil, fmt.Errorf("count preview: %w", err)
	}

	args = append(args, limit)
	listQ := fmt.Sprintf(`
		SELECT a.id, r.name, r.format, a.path, COALESCE(c.name, ''), COALESCE(c.version, ''), a.blob_size
		FROM assets a
		JOIN repositories r ON r.id = a.repository_id
		LEFT JOIN components c ON c.id = a.component_id
		WHERE %s
		ORDER BY a.updated_at DESC, a.path ASC
		LIMIT $%d
	`, fullWhere, len(args))

	rows, err := s.db.Pool.Query(ctx, listQ, args...)
	if err != nil {
		return nil, fmt.Errorf("query preview: %w", err)
	}
	defer rows.Close()

	var items []PreviewItem
	for rows.Next() {
		var it PreviewItem
		if err := rows.Scan(&it.AssetID, &it.RepositoryName, &it.Format, &it.Path, &it.ComponentName, &it.Version, &it.BlobSize); err != nil {
			return nil, err
		}
		items = append(items, it)
	}
	if items == nil {
		items = []PreviewItem{}
	}
	return &SelectorPreviewResult{
		CompiledSQL: whereSQL,
		TotalCount:  total,
		Items:       items,
	}, rows.Err()
}
