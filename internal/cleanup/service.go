package cleanup

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"artifact-registry/internal/database"
	"artifact-registry/internal/repository"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

var (
	ErrPolicyNotFound = errors.New("политика очистки не найдена")
	ErrPolicyExists   = errors.New("политика очистки с таким именем уже существует")
	ErrInvalidPolicy  = errors.New("некорректные критерии политики очистки")
)

// Criteria описывает критерии отбора ассетов на удаление (ТЗ §4.5).
type Criteria struct {
	LastBlobUpdatedDays int    `json:"last_blob_updated_days,omitempty"`
	LastDownloadedDays  int    `json:"last_downloaded_days,omitempty"`
	ReleaseType         string `json:"release_type,omitempty"` // "" | "ALL" | "RELEASES" | "PRERELEASES"
	AssetRegex          string `json:"asset_regex,omitempty"`
	RetainLastN         int    `json:"retain_last_n,omitempty"`
}

// Policy — модель таблицы cleanup_policies.
type Policy struct {
	ID           uuid.UUID `json:"id"`
	Name         string    `json:"name"`
	Notes        string    `json:"notes"`
	Format       string    `json:"format"` // "ALL" или конкретный формат
	Criteria     Criteria  `json:"criteria"`
	Repositories []string  `json:"repositories"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// Candidate описывает ассет, попадающий под удаление политикой очистки.
type Candidate struct {
	AssetID        uuid.UUID  `json:"asset_id"`
	RepositoryName string     `json:"repository_name"`
	Format         string     `json:"format"`
	Path           string     `json:"path"`
	ComponentName  string     `json:"component_name,omitempty"`
	Version        string     `json:"version,omitempty"`
	BlobSize       int64      `json:"blob_size"`
	UpdatedAt      time.Time  `json:"updated_at"`
	LastDownloaded *time.Time `json:"last_downloaded,omitempty"`
	Reason         string     `json:"reason"`
}

// CleanupPreviewResult — результат предпросмотра политики очистки.
type CleanupPreviewResult struct {
	TotalAssets      int         `json:"total_assets"`
	ReclaimableBytes int64       `json:"reclaimable_bytes"`
	Items            []Candidate `json:"items"`
}

// Service управляет политиками очистки, Preview, CSV Dry-Run и выполнением очистки репозитория.
type Service struct {
	db     *database.DB
	repoRT *repository.PluginRuntime
}

func NewService(db *database.DB, repoRT *repository.PluginRuntime) *Service {
	return &Service{db: db, repoRT: repoRT}
}

func validateCriteria(c Criteria) error {
	if c.LastBlobUpdatedDays < 0 || c.LastDownloadedDays < 0 || c.RetainLastN < 0 {
		return fmt.Errorf("%w: числовые пороги не могут быть отрицательными", ErrInvalidPolicy)
	}
	switch strings.ToUpper(c.ReleaseType) {
	case "", "ALL", "RELEASES", "PRERELEASES":
	default:
		return fmt.Errorf("%w: release_type должен быть ALL, RELEASES или PRERELEASES", ErrInvalidPolicy)
	}
	if strings.TrimSpace(c.AssetRegex) != "" {
		if _, err := regexp.Compile(c.AssetRegex); err != nil {
			return fmt.Errorf("%w: некорректное regex %q: %v", ErrInvalidPolicy, c.AssetRegex, err)
		}
	}
	return nil
}

func (s *Service) List(ctx context.Context) ([]Policy, error) {
	rows, err := s.db.Pool.Query(ctx, `
		SELECT p.id, p.name, p.notes, p.format, p.criteria, p.created_at, p.updated_at,
		       COALESCE(ARRAY_AGG(r.name ORDER BY r.name) FILTER (WHERE r.name IS NOT NULL), '{}')
		FROM cleanup_policies p
		LEFT JOIN repository_cleanup_policies rcp ON rcp.policy_id = p.id
		LEFT JOIN repositories r ON r.id = rcp.repository_id
		GROUP BY p.id
		ORDER BY p.name ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Policy
	for rows.Next() {
		var (
			p   Policy
			raw []byte
		)
		if err := rows.Scan(&p.ID, &p.Name, &p.Notes, &p.Format, &raw, &p.CreatedAt, &p.UpdatedAt, &p.Repositories); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(raw, &p.Criteria)
		if p.Repositories == nil {
			p.Repositories = []string{}
		}
		out = append(out, p)
	}
	if out == nil {
		out = []Policy{}
	}
	return out, rows.Err()
}

func (s *Service) Create(ctx context.Context, name, notes, format string, criteria Criteria, repoNames []string) (*Policy, error) {
	if err := s.db.Freeze.CheckWritable(); err != nil {
		return nil, err
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, fmt.Errorf("%w: имя политики обязательно", ErrInvalidPolicy)
	}
	if strings.TrimSpace(format) == "" {
		format = "ALL"
	}
	if err := validateCriteria(criteria); err != nil {
		return nil, err
	}
	cJSON, _ := json.Marshal(criteria)

	var p Policy
	err := s.db.WithTx(ctx, func(tx pgx.Tx) error {
		var outRaw []byte
		err := tx.QueryRow(ctx, `
			INSERT INTO cleanup_policies (name, notes, format, criteria, created_at, updated_at)
			VALUES ($1, $2, $3, $4, NOW(), NOW())
			RETURNING id, name, notes, format, criteria, created_at, updated_at
		`, name, notes, format, cJSON).Scan(&p.ID, &p.Name, &p.Notes, &p.Format, &outRaw, &p.CreatedAt, &p.UpdatedAt)
		if err != nil {
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && pgErr.Code == "23505" {
				return ErrPolicyExists
			}
			return err
		}
		_ = json.Unmarshal(outRaw, &p.Criteria)
		return attachReposTx(ctx, tx, p.ID, repoNames)
	})
	if err != nil {
		return nil, err
	}
	p.Repositories = repoNames
	if p.Repositories == nil {
		p.Repositories = []string{}
	}
	return &p, nil
}

func (s *Service) Update(ctx context.Context, name, notes, format string, criteria Criteria, repoNames []string) (*Policy, error) {
	if err := s.db.Freeze.CheckWritable(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(format) == "" {
		format = "ALL"
	}
	if err := validateCriteria(criteria); err != nil {
		return nil, err
	}
	cJSON, _ := json.Marshal(criteria)

	var p Policy
	err := s.db.WithTx(ctx, func(tx pgx.Tx) error {
		var outRaw []byte
		err := tx.QueryRow(ctx, `
			UPDATE cleanup_policies
			SET notes = $2, format = $3, criteria = $4, updated_at = NOW()
			WHERE name = $1
			RETURNING id, name, notes, format, criteria, created_at, updated_at
		`, name, notes, format, cJSON).Scan(&p.ID, &p.Name, &p.Notes, &p.Format, &outRaw, &p.CreatedAt, &p.UpdatedAt)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrPolicyNotFound
			}
			return err
		}
		_ = json.Unmarshal(outRaw, &p.Criteria)
		if repoNames != nil {
			if _, err := tx.Exec(ctx, `DELETE FROM repository_cleanup_policies WHERE policy_id = $1`, p.ID); err != nil {
				return err
			}
			if err := attachReposTx(ctx, tx, p.ID, repoNames); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	p.Repositories = repoNames
	if p.Repositories == nil {
		p.Repositories = []string{}
	}
	return &p, nil
}

func attachReposTx(ctx context.Context, tx pgx.Tx, policyID uuid.UUID, repoNames []string) error {
	for _, rn := range repoNames {
		rn = strings.TrimSpace(rn)
		if rn == "" {
			continue
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO repository_cleanup_policies (repository_id, policy_id)
			SELECT id, $2 FROM repositories WHERE name = $1
			ON CONFLICT DO NOTHING
		`, rn, policyID); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) Delete(ctx context.Context, name string) error {
	if err := s.db.Freeze.CheckWritable(); err != nil {
		return err
	}
	tag, err := s.db.Pool.Exec(ctx, `DELETE FROM cleanup_policies WHERE name = $1`, name)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrPolicyNotFound
	}
	return nil
}

// EvaluateCandidates подбирает все ассеты репозитория, подлежащие удалению по заданным критериям.
func (s *Service) EvaluateCandidates(ctx context.Context, repo *repository.Repository, c Criteria) ([]Candidate, error) {
	if err := validateCriteria(c); err != nil {
		return nil, err
	}
	var pathRe *regexp.Regexp
	if strings.TrimSpace(c.AssetRegex) != "" {
		pathRe, _ = regexp.Compile(c.AssetRegex)
	}

	rows, err := s.db.Pool.Query(ctx, `
		SELECT a.id, a.path, a.kind, a.blob_size, a.updated_at, a.last_downloaded,
		       COALESCE(c.namespace, ''), COALESCE(c.name, ''), COALESCE(c.version, ''), COALESCE(c.prerelease, FALSE)
		FROM assets a
		LEFT JOIN components c ON c.id = a.component_id
		WHERE a.repository_id = $1
		ORDER BY a.updated_at DESC
	`, repo.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	type rowRec struct {
		assetID        uuid.UUID
		path           string
		kind           string
		blobSize       int64
		updatedAt      time.Time
		lastDownloaded *time.Time
		namespace      string
		compName       string
		version        string
		prerelease     bool
	}

	var all []rowRec
	for rows.Next() {
		var r rowRec
		if err := rows.Scan(&r.assetID, &r.path, &r.kind, &r.blobSize, &r.updatedAt, &r.lastDownloaded, &r.namespace, &r.compName, &r.version, &r.prerelease); err != nil {
			return nil, err
		}
		// Не трогаем системные индексные метаданные (Packages, repodata, etc.)
		if strings.HasSuffix(r.kind, "_metadata") {
			continue
		}
		all = append(all, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// Вычисляем множество защищённых версий для retain_last_n
	protected := make(map[uuid.UUID]bool)
	if c.RetainLastN > 0 {
		byComp := make(map[string][]rowRec)
		for _, r := range all {
			key := r.namespace + "|" + r.compName
			if r.compName == "" {
				key = r.path
			}
			byComp[key] = append(byComp[key], r)
		}
		for _, grp := range byComp {
			sort.Slice(grp, func(i, j int) bool { return grp[i].updatedAt.After(grp[j].updatedAt) })
			seenVers := make(map[string]bool)
			for _, item := range grp {
				vKey := item.version
				if vKey == "" {
					vKey = item.assetID.String()
				}
				if !seenVers[vKey] && len(seenVers) >= c.RetainLastN {
					continue
				}
				seenVers[vKey] = true
				protected[item.assetID] = true
			}
		}
	}

	now := time.Now().UTC()
	var matched []Candidate
	for _, r := range all {
		if protected[r.assetID] {
			continue
		}
		var reasons []string

		if c.ReleaseType == "RELEASES" && r.prerelease {
			continue
		}
		if c.ReleaseType == "PRERELEASES" && !r.prerelease {
			continue
		}
		if pathRe != nil {
			if !pathRe.MatchString(r.path) {
				continue
			}
			reasons = append(reasons, "path~="+c.AssetRegex)
		}
		if c.LastBlobUpdatedDays > 0 {
			cutoff := now.Add(-time.Duration(c.LastBlobUpdatedDays) * 24 * time.Hour)
			if r.updatedAt.After(cutoff) {
				continue
			}
			reasons = append(reasons, fmt.Sprintf("updated>%dd", c.LastBlobUpdatedDays))
		}
		if c.LastDownloadedDays > 0 {
			cutoff := now.Add(-time.Duration(c.LastDownloadedDays) * 24 * time.Hour)
			refTime := r.updatedAt
			if r.lastDownloaded != nil {
				refTime = *r.lastDownloaded
			}
			if refTime.After(cutoff) {
				continue
			}
			reasons = append(reasons, fmt.Sprintf("unused>%dd", c.LastDownloadedDays))
		}
		if c.RetainLastN > 0 {
			reasons = append(reasons, fmt.Sprintf("outside retain(%d)", c.RetainLastN))
		}
		if len(reasons) == 0 {
			// Ни одного активного критерия — пропускаем ради безопасности
			continue
		}

		matched = append(matched, Candidate{
			AssetID:        r.assetID,
			RepositoryName: repo.Name,
			Format:         repo.Format,
			Path:           r.path,
			ComponentName:  r.compName,
			Version:        r.version,
			BlobSize:       r.blobSize,
			UpdatedAt:      r.updatedAt,
			LastDownloaded: r.lastDownloaded,
			Reason:         strings.Join(reasons, ", "),
		})
	}
	return matched, nil
}

// Preview возвращает список кандидатов и объём освобождаемого места без удаления.
func (s *Service) Preview(ctx context.Context, repoName string, criteria Criteria, limit int) (*CleanupPreviewResult, error) {
	repo, err := s.repoRT.Manager.Get(repoName)
	if err != nil {
		return nil, err
	}
	cands, err := s.EvaluateCandidates(ctx, repo, criteria)
	if err != nil {
		return nil, err
	}
	var totalBytes int64
	for _, c := range cands {
		totalBytes += c.BlobSize
	}
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	shown := cands
	if len(shown) > limit {
		shown = shown[:limit]
	}
	if shown == nil {
		shown = []Candidate{}
	}
	return &CleanupPreviewResult{
		TotalAssets:      len(cands),
		ReclaimableBytes: totalBytes,
		Items:            shown,
	}, nil
}

// DryRunCSV формирует CSV-отчёт предпросмотра очистки.
func (s *Service) DryRunCSV(ctx context.Context, repoName string, criteria Criteria) ([]byte, error) {
	repo, err := s.repoRT.Manager.Get(repoName)
	if err != nil {
		return nil, err
	}
	cands, err := s.EvaluateCandidates(ctx, repo, criteria)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	_ = w.Write([]string{"repository", "format", "path", "component", "version", "size_bytes", "updated_at", "last_downloaded", "reason"})
	for _, c := range cands {
		dl := ""
		if c.LastDownloaded != nil {
			dl = c.LastDownloaded.UTC().Format(time.RFC3339)
		}
		_ = w.Write([]string{
			c.RepositoryName,
			c.Format,
			c.Path,
			c.ComponentName,
			c.Version,
			strconv.FormatInt(c.BlobSize, 10),
			c.UpdatedAt.UTC().Format(time.RFC3339),
			dl,
			c.Reason,
		})
	}
	w.Flush()
	return buf.Bytes(), w.Error()
}

// ExecuteForRepository применяет все привязанные к репозиторию политики очистки.
func (s *Service) ExecuteForRepository(ctx context.Context, repo *repository.Repository, logf func(string, ...any)) (deleted int, reclaimed int64, err error) {
	rows, err := s.db.Pool.Query(ctx, `
		SELECT p.name, p.format, p.criteria
		FROM cleanup_policies p
		JOIN repository_cleanup_policies rcp ON rcp.policy_id = p.id
		WHERE rcp.repository_id = $1
	`, repo.ID)
	if err != nil {
		return 0, 0, err
	}
	defer rows.Close()

	type attached struct {
		name     string
		format   string
		criteria Criteria
	}
	var policies []attached
	for rows.Next() {
		var (
			a   attached
			raw []byte
		)
		if err := rows.Scan(&a.name, &a.format, &raw); err != nil {
			return 0, 0, err
		}
		_ = json.Unmarshal(raw, &a.criteria)
		if a.format == "ALL" || strings.EqualFold(a.format, repo.Format) {
			policies = append(policies, a)
		}
	}
	if err := rows.Err(); err != nil {
		return 0, 0, err
	}

	deletedIDs := make(map[uuid.UUID]bool)
	for _, pol := range policies {
		cands, err := s.EvaluateCandidates(ctx, repo, pol.criteria)
		if err != nil {
			return deleted, reclaimed, err
		}
		for _, c := range cands {
			if deletedIDs[c.AssetID] {
				continue
			}
			if _, delErr := s.repoRT.Content.DeleteAssetByID(ctx, c.AssetID); delErr == nil {
				deletedIDs[c.AssetID] = true
				deleted++
				reclaimed += c.BlobSize
				if logf != nil {
					logf("cleanup[%s]: удалён %s/%s (%d Б, %s)", pol.name, repo.Name, c.Path, c.BlobSize, c.Reason)
				}
			}
		}
	}
	if deleted > 0 {
		if plug, ok := s.repoRT.Manager.Registry().Get(repo.Format); ok {
			_ = plug.RebuildIndex(ctx, repo, s.repoRT)
		}
	}
	return deleted, reclaimed, nil
}
