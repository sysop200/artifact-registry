package maven

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"

	"artifact-registry/internal/domain"
	"artifact-registry/internal/infrastructure/database"
	"artifact-registry/internal/infrastructure/storage"
	"artifact-registry/internal/security/audit"
	"artifact-registry/internal/security/rbac"
	"artifact-registry/internal/transport/http/middleware"
	"artifact-registry/pkg/singleflight"

	"github.com/google/uuid"
)

const (
	maxMavenUploadSize    = 512 << 20 // Максимальный размер одного файла Maven (512 МБ)
	mavenMetadataCacheTTL = 5 * time.Minute
)

var validMavenSegmentRegex = regexp.MustCompile(`^[a-zA-Z0-9._+-]+$`)

// Handler реализует протокол репозитория Maven 2/3 (Hosted и Proxy режимы).
type Handler struct {
	db         *database.PostgresDB
	blobStore  storage.BlobStore
	enforcer   *rbac.Enforcer
	auditLog   *audit.Logger
	httpClient *http.Client
	sfGroup    *singleflight.Group[string]
}

// NewHandler инициализирует обработчик Maven-репозиториев.
func NewHandler(
	db *database.PostgresDB,
	blobStore storage.BlobStore,
	enforcer *rbac.Enforcer,
	auditLog *audit.Logger,
) *Handler {
	return &Handler{
		db:        db,
		blobStore: blobStore,
		enforcer:  enforcer,
		auditLog:  auditLog,
		httpClient: &http.Client{
			Timeout: 5 * time.Minute,
		},
		sfGroup: singleflight.NewGroup[string](),
	}
}

// ServeHTTP маршрутизирует запросы по префиксу /maven/{repoKey}/{artifactPath...}
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	trimmed := strings.TrimPrefix(r.URL.Path, "/maven/")
	slashIdx := strings.IndexByte(trimmed, '/')
	if slashIdx <= 0 {
		http.Error(w, "репозиторий maven не указан в пути", http.StatusNotFound)
		return
	}

	repoKey := trimmed[:slashIdx]
	rawArtifactPath := trimmed[slashIdx+1:]

	repo, err := h.db.GetRepositoryByKey(r.Context(), repoKey)
	if err != nil || repo.Format != "maven" {
		http.Error(w, "maven-репозиторий не найден", http.StatusNotFound)
		return
	}

	cleanPath, ok := validateAndCleanMavenPath(rawArtifactPath)
	if !ok {
		http.Error(w, "некорректный путь артефакта Maven", http.StatusBadRequest)
		return
	}

	switch r.Method {
	case http.MethodPut:
		h.handleUpload(w, r, repo, cleanPath)
	case http.MethodGet, http.MethodHead:
		h.handleDownload(w, r, repo, cleanPath)
	default:
		http.Error(w, "метод не поддерживается", http.StatusMethodNotAllowed)
	}
}

// validateAndCleanMavenPath проверяет каждый сегмент пути Maven на отсутствие Path Traversal и запрещенных символов.
func validateAndCleanMavenPath(rawPath string) (string, bool) {
	if rawPath == "" || strings.HasSuffix(rawPath, "/") {
		return "", false
	}
	segments := strings.Split(rawPath, "/")
	for _, seg := range segments {
		if seg == "" || seg == "." || seg == ".." || !validMavenSegmentRegex.MatchString(seg) {
			return "", false
		}
	}
	return strings.Join(segments, "/"), true
}

// isMutableMavenPath определяет, является ли файл изменяемым (SNAPSHOT-сборка или индекс maven-metadata.xml).
func isMutableMavenPath(artifactPath string) bool {
	base := path.Base(artifactPath)
	if strings.HasPrefix(base, "maven-metadata.xml") {
		return true
	}
	return strings.Contains(artifactPath, "-SNAPSHOT/") || strings.Contains(base, "-SNAPSHOT")
}

// handleUpload обрабатывает загрузку артефакта или контрольной суммы (`mvn deploy`) в Hosted-репозиторий.
func (h *Handler) handleUpload(w http.ResponseWriter, r *http.Request, repo *domain.Repository, artifactPath string) {
	if repo.Type != domain.RepoTypeHosted {
		http.Error(w, "публикация разрешена только в hosted-репозиторий", http.StatusMethodNotAllowed)
		return
	}

	actor := middleware.GetActor(r.Context())
	if err := h.enforcer.Authorize(actor, rbac.PermWrite, repo); err != nil {
		w.Header().Set("WWW-Authenticate", `Basic realm="Artifact Registry Maven"`)
		http.Error(w, err.Error(), http.StatusUnauthorized)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxMavenUploadSize)

	sha256Hex, md5Hex, sizeBytes, err := h.blobStore.Put(r.Context(), r.Body, "")
	if err != nil {
		http.Error(w, "ошибка сохранения файла Maven в хранилище", http.StatusInternalServerError)
		return
	}

	mvnRec := &database.MavenArtifact{
		RepositoryID: repo.ID,
		ArtifactPath: artifactPath,
		IsSnapshot:   isMutableMavenPath(artifactPath),
		BlobSHA256:   sha256Hex,
		BlobMD5:      md5Hex,
		SizeBytes:    sizeBytes,
	}

	if err := h.db.SaveMavenArtifact(r.Context(), mvnRec, repo.IsImmutable); err != nil {
		if errors.Is(err, domain.ErrArtifactAlreadyExists) {
			http.Error(w, fmt.Sprintf("артефакт %s уже существует (релиз immutable)", artifactPath), http.StatusConflict)
			return
		}
		http.Error(w, "ошибка сохранения метаданных Maven в БД", http.StatusInternalServerError)
		return
	}

	art := &domain.Artifact{
		ID:          uuid.New(),
		SHA256:      sha256Hex,
		MD5:         md5Hex,
		SizeBytes:   sizeBytes,
		StoragePath: sha256Hex,
	}
	_ = h.db.LinkArtifactToRepository(r.Context(), repo.ID, artifactPath, art)

	h.auditLog.Log(domain.AuditEvent{
		ActorID:        actor.UserID,
		ActorUsername:  actor.Username,
		Action:         domain.AuditActionUpload,
		RepositoryKey:  repo.Key,
		ArtifactSHA256: sha256Hex,
		Path:           artifactPath,
		ClientIP:       extractClientIP(r),
		UserAgent:      r.UserAgent(),
	})

	w.WriteHeader(http.StatusCreated)
}

// handleDownload отдает артефакт Maven, его метаданные или автоматически сгенерированную контрольную сумму (.sha256/.md5).
func (h *Handler) handleDownload(w http.ResponseWriter, r *http.Request, repo *domain.Repository, artifactPath string) {
	actor := middleware.GetActor(r.Context())
	if err := h.enforcer.Authorize(actor, rbac.PermRead, repo); err != nil {
		w.Header().Set("WWW-Authenticate", `Basic realm="Artifact Registry Maven"`)
		http.Error(w, err.Error(), http.StatusUnauthorized)
		return
	}

	mvnRec, err := h.db.GetMavenArtifact(r.Context(), repo.ID, artifactPath)

	// Для изменяемых метаданных в Proxy-репозитории проверяем TTL кэша
	needProxyFetch := err != nil
	if err == nil && repo.Type == domain.RepoTypeProxy && isMutableMavenPath(artifactPath) {
		if time.Since(mvnRec.UpdatedAt) > mavenMetadataCacheTTL {
			needProxyFetch = true
		}
	}

	if needProxyFetch && repo.Type == domain.RepoTypeProxy {
		fetched, fetchErr := h.fetchFromUpstream(r.Context(), repo, artifactPath)
		if fetchErr == nil {
			mvnRec = fetched
			err = nil
		} else if mvnRec != nil && !errors.Is(fetchErr, domain.ErrArtifactNotFound) {
			// Graceful fallback на кэшированную копию при недоступности апстрима
			err = nil
		} else {
			err = fetchErr
		}
	}

	// Если запрошен виртуальный файл контрольной суммы (.sha256 или .md5), отдаем его из метаданных базового артефакта
	if err != nil && errors.Is(err, domain.ErrArtifactNotFound) {
		if h.tryServeComputedChecksum(w, r, repo, artifactPath) {
			return
		}
		http.Error(w, "артефакт Maven не найден", http.StatusNotFound)
		return
	}
	if err != nil {
		http.Error(w, fmt.Sprintf("ошибка получения артефакта Maven: %v", err), http.StatusBadGateway)
		return
	}

	stream, size, err := h.blobStore.Get(r.Context(), mvnRec.BlobSHA256)
	if err != nil {
		http.Error(w, "файл блоба отсутствует в хранилище", http.StatusNotFound)
		return
	}
	defer func() { _ = stream.Close() }()

	contentType := detectMavenContentType(artifactPath)
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	w.Header().Set("X-Checksum-Sha256", mvnRec.BlobSHA256)
	w.Header().Set("X-Checksum-Md5", mvnRec.BlobMD5)
	if strings.HasSuffix(artifactPath, ".xml") {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	}
	w.WriteHeader(http.StatusOK)

	if r.Method == http.MethodGet {
		_, _ = io.Copy(w, stream)
		h.auditLog.Log(domain.AuditEvent{
			ActorID:        actor.UserID,
			ActorUsername:  actor.Username,
			Action:         domain.AuditActionDownload,
			RepositoryKey:  repo.Key,
			ArtifactSHA256: mvnRec.BlobSHA256,
			Path:           artifactPath,
			ClientIP:       extractClientIP(r),
			UserAgent:      r.UserAgent(),
		})
	}
}

// fetchFromUpstream загружает и кэширует файл из внешнего Maven-репозитория с защитой singleflight.
func (h *Handler) fetchFromUpstream(ctx context.Context, repo *domain.Repository, artifactPath string) (*database.MavenArtifact, error) {
	sfKey := fmt.Sprintf("maven:%s:%s", repo.Key, artifactPath)
	_, err := h.sfGroup.Do(sfKey, func() (string, error) {
		targetURL, uErr := buildSafeMavenURL(repo.UpstreamURL, strings.Split(artifactPath, "/")...)
		if uErr != nil {
			return "", uErr
		}

		req, reqErr := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil) // #nosec G107 G704 -- Базовый URL задан администратором, сегменты пути прошли строгую валидацию
		if reqErr != nil {
			return "", reqErr
		}

		resp, doErr := h.httpClient.Do(req) // #nosec G107 G704 -- Скачивание артефакта из настроенного upstream Maven
		if doErr != nil {
			return "", doErr
		}
		defer func() { _ = resp.Body.Close() }()

		if resp.StatusCode == http.StatusNotFound {
			return "", domain.ErrArtifactNotFound
		}
		if resp.StatusCode != http.StatusOK {
			return "", fmt.Errorf("upstream returned status %d", resp.StatusCode)
		}

		sha256Hex, md5Hex, sizeBytes, putErr := h.blobStore.Put(ctx, resp.Body, "")
		if putErr != nil {
			return "", putErr
		}

		rec := &database.MavenArtifact{
			RepositoryID: repo.ID,
			ArtifactPath: artifactPath,
			IsSnapshot:   isMutableMavenPath(artifactPath),
			BlobSHA256:   sha256Hex,
			BlobMD5:      md5Hex,
			SizeBytes:    sizeBytes,
		}
		if dbErr := h.db.SaveMavenArtifact(ctx, rec, false); dbErr != nil {
			return "", dbErr
		}

		art := &domain.Artifact{
			ID:          uuid.New(),
			SHA256:      sha256Hex,
			MD5:         md5Hex,
			SizeBytes:   sizeBytes,
			StoragePath: sha256Hex,
		}
		_ = h.db.LinkArtifactToRepository(ctx, repo.ID, artifactPath, art)

		return sha256Hex, nil
	})
	if err != nil {
		return nil, err
	}

	return h.db.GetMavenArtifact(ctx, repo.ID, artifactPath)
}

// tryServeComputedChecksum отдает .sha256 или .md5 для существующего базового файла (.jar/.pom), если хэш-файл не загружался отдельно.
func (h *Handler) tryServeComputedChecksum(w http.ResponseWriter, r *http.Request, repo *domain.Repository, checksumPath string) bool {
	var basePath string
	var algo string

	switch {
	case strings.HasSuffix(checksumPath, ".sha256"):
		basePath = strings.TrimSuffix(checksumPath, ".sha256")
		algo = "sha256"
	case strings.HasSuffix(checksumPath, ".md5"):
		basePath = strings.TrimSuffix(checksumPath, ".md5")
		algo = "md5"
	default:
		return false
	}

	baseRec, err := h.db.GetMavenArtifact(r.Context(), repo.ID, basePath)
	if err != nil {
		return false
	}

	var checksumVal string
	if algo == "sha256" {
		checksumVal = baseRec.BlobSHA256
	} else {
		checksumVal = baseRec.BlobMD5
	}

	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Length", strconv.Itoa(len(checksumVal)))
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = w.Write([]byte(checksumVal)) // #nosec G705 -- Значение является валидированным hex-дайджестом SHA-256 или MD5
	}
	return true
}

func detectMavenContentType(artifactPath string) string {
	switch {
	case strings.HasSuffix(artifactPath, ".pom"), strings.HasSuffix(artifactPath, ".xml"):
		return "application/xml; charset=utf-8"
	case strings.HasSuffix(artifactPath, ".sha1"), strings.HasSuffix(artifactPath, ".sha256"), strings.HasSuffix(artifactPath, ".md5"):
		return "text/plain; charset=utf-8"
	case strings.HasSuffix(artifactPath, ".jar"), strings.HasSuffix(artifactPath, ".war"), strings.HasSuffix(artifactPath, ".ear"):
		return "application/java-archive"
	default:
		return "application/octet-stream"
	}
}

func buildSafeMavenURL(rawBaseURL string, segments ...string) (string, error) {
	parsedBase, err := url.Parse(strings.TrimSpace(rawBaseURL))
	if err != nil {
		return "", fmt.Errorf("invalid upstream base url: %w", err)
	}
	if parsedBase.Scheme != "http" && parsedBase.Scheme != "https" {
		return "", fmt.Errorf("unsupported upstream scheme: %s", parsedBase.Scheme)
	}
	if parsedBase.Host == "" {
		return "", errors.New("empty upstream host")
	}

	joined, err := url.JoinPath(parsedBase.Path, segments...)
	if err != nil {
		return "", err
	}
	parsedBase.Path = joined
	parsedBase.RawQuery = ""
	parsedBase.Fragment = ""
	return parsedBase.String(), nil
}

func extractClientIP(req *http.Request) string {
	host, _, err := net.SplitHostPort(req.RemoteAddr)
	if err != nil {
		return req.RemoteAddr
	}
	return host
}
