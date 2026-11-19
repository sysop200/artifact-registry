package helm

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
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
	"sync"
	"time"

	"artifact-registry/internal/domain"
	"artifact-registry/internal/infrastructure/database"
	"artifact-registry/internal/infrastructure/storage"
	"artifact-registry/internal/security/audit"
	"artifact-registry/internal/security/rbac"
	"artifact-registry/internal/transport/http/middleware"
	"artifact-registry/pkg/singleflight"

	"github.com/google/uuid"
	"gopkg.in/yaml.v3"
)

const (
	maxHelmChartUploadSize = 256 << 20 // Максимальный размер архива чарта Helm (256 МБ)
	maxChartYAMLSize       = 512 << 10 // Максимальный размер Chart.yaml внутри архива (512 КБ)
)

var (
	validHelmNameRegex     = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`)
	validHelmVersionRegex  = regexp.MustCompile(`^[a-zA-Z0-9._+-]+$`)
	validHelmFilenameRegex = regexp.MustCompile(`^[a-zA-Z0-9._+-]+\.tgz$`)
	validSHA256HexRegex    = regexp.MustCompile(`^[a-f0-9]{64}$`)
)

// upstreamChartRef хранит ссылку на архив чарта во внешнем Helm-репозитории.
type upstreamChartRef struct {
	DownloadURL  string
	DigestSHA256 string
	ChartName    string
	Version      string
	AppVersion   string
	Description  string
}

// Handler реализует протокол Helm Chart Repository (Hosted и Proxy режимы).
type Handler struct {
	db         *database.PostgresDB
	blobStore  storage.BlobStore
	enforcer   *rbac.Enforcer
	auditLog   *audit.Logger
	httpClient *http.Client
	sfGroup    *singleflight.Group[string]

	// Кэш URL скачивания чартов из upstream (ключ: "repoKey:filename")
	upstreamCacheMu sync.RWMutex
	upstreamCharts  map[string]upstreamChartRef
}

// NewHandler инициализирует обработчик репозиториев Helm.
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
		sfGroup:        singleflight.NewGroup[string](),
		upstreamCharts: make(map[string]upstreamChartRef),
	}
}

// ServeHTTP маршрутизирует запросы по префиксу /helm/{repoKey}/...
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	trimmed := strings.TrimPrefix(r.URL.Path, "/helm/")
	slashIdx := strings.IndexByte(trimmed, '/')
	if slashIdx <= 0 {
		http.Error(w, "репозиторий helm не указан в пути", http.StatusNotFound)
		return
	}

	repoKey := trimmed[:slashIdx]
	rest := trimmed[slashIdx+1:]

	repo, err := h.db.GetRepositoryByKey(r.Context(), repoKey)
	if err != nil || repo.Format != "helm" {
		http.Error(w, "helm-репозиторий не найден", http.StatusNotFound)
		return
	}

	// 1. Индекс репозитория: GET /helm/{repoKey}/index.yaml
	if rest == "index.yaml" {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "метод не поддерживается", http.StatusMethodNotAllowed)
			return
		}
		h.handleIndexYAML(w, r, repo)
		return
	}

	// 2. Загрузка чарта (ChartMuseum API / curl): POST /helm/{repoKey}/api/charts или /charts
	if (rest == "api/charts" || rest == "charts") && r.Method == http.MethodPost {
		h.handleUploadChart(w, r, repo)
		return
	}

	// 3. Скачивание архива чарта: GET /helm/{repoKey}/charts/{filename}.tgz
	if strings.HasPrefix(rest, "charts/") {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "метод не поддерживается", http.StatusMethodNotAllowed)
			return
		}
		filename := strings.TrimPrefix(rest, "charts/")
		if !validHelmFilenameRegex.MatchString(filename) {
			http.Error(w, "некорректное имя файла чарта Helm", http.StatusBadRequest)
			return
		}
		h.handleDownloadChart(w, r, repo, filename)
		return
	}

	http.Error(w, "неподдерживаемый эндпоинт Helm API", http.StatusNotFound)
}

// chartMetadataYAML описывает поля файла Chart.yaml внутри архива .tgz.
type chartMetadataYAML struct {
	Name        string `yaml:"name"`
	Version     string `yaml:"version"`
	AppVersion  string `yaml:"appVersion"`
	Description string `yaml:"description"`
}

// helmIndexDoc описывает структуру файла index.yaml репозитория Helm.
type helmIndexDoc struct {
	APIVersion string                      `yaml:"apiVersion"`
	Entries    map[string][]helmIndexEntry `yaml:"entries"`
	Generated  string                      `yaml:"generated"`
}

type helmIndexEntry struct {
	Name        string   `yaml:"name"`
	Version     string   `yaml:"version"`
	AppVersion  string   `yaml:"appVersion,omitempty"`
	Description string   `yaml:"description,omitempty"`
	Digest      string   `yaml:"digest,omitempty"`
	Created     string   `yaml:"created,omitempty"`
	URLs        []string `yaml:"urls"`
}

// handleUploadChart принимает .tgz архив чарта, извлекает Chart.yaml и регистрирует его в хранилище.
func (h *Handler) handleUploadChart(w http.ResponseWriter, r *http.Request, repo *domain.Repository) {
	if repo.Type != domain.RepoTypeHosted {
		http.Error(w, "публикация разрешена только в hosted-репозиторий", http.StatusMethodNotAllowed)
		return
	}

	actor := middleware.GetActor(r.Context())
	if err := h.enforcer.Authorize(actor, rbac.PermWrite, repo); err != nil {
		w.Header().Set("WWW-Authenticate", `Basic realm="Artifact Registry Helm"`)
		http.Error(w, err.Error(), http.StatusUnauthorized)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxHelmChartUploadSize)

	var rawTgz []byte
	var err error

	contentType := r.Header.Get("Content-Type")
	if strings.HasPrefix(contentType, "multipart/form-data") {
		mr, mrErr := r.MultipartReader()
		if mrErr != nil {
			http.Error(w, "ошибка инициализации multipart-потока", http.StatusBadRequest)
			return
		}
		foundChart := false
		for {
			part, pErr := mr.NextPart()
			if errors.Is(pErr, io.EOF) {
				break
			}
			if pErr != nil {
				http.Error(w, "ошибка чтения multipart-запроса", http.StatusBadRequest)
				return
			}
			if part.FormName() == "chart" || part.FileName() != "" {
				rawTgz, err = io.ReadAll(part)
				_ = part.Close()
				if err != nil {
					http.Error(w, "ошибка чтения архива чарта", http.StatusBadRequest)
					return
				}
				foundChart = true
				break
			}
			_ = part.Close()
		}
		if !foundChart {
			http.Error(w, "файл чарта (поле chart) не найден в запросе", http.StatusBadRequest)
			return
		}
	} else {
		rawTgz, err = io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, "ошибка чтения тела чарта", http.StatusBadRequest)
			return
		}
	}

	if len(rawTgz) == 0 {
		http.Error(w, "пустой архив чарта", http.StatusBadRequest)
		return
	}

	// Безопасно извлекаем и парсим Chart.yaml из .tgz
	meta, err := extractChartYAML(rawTgz)
	if err != nil {
		http.Error(w, fmt.Sprintf("некорректный архив чарта Helm: %v", err), http.StatusBadRequest)
		return
	}

	if !validHelmNameRegex.MatchString(meta.Name) || !validHelmVersionRegex.MatchString(meta.Version) {
		http.Error(w, "некорректное имя или версия чарта в Chart.yaml", http.StatusBadRequest)
		return
	}

	sha256Hex, md5Hex, sizeBytes, err := h.blobStore.Put(r.Context(), bytes.NewReader(rawTgz), "")
	if err != nil {
		http.Error(w, "ошибка сохранения архива чарта в хранилище", http.StatusInternalServerError)
		return
	}

	filename := fmt.Sprintf("%s-%s.tgz", meta.Name, meta.Version)
	chartRecord := &database.HelmChart{
		RepositoryID: repo.ID,
		ChartName:    meta.Name,
		Version:      meta.Version,
		AppVersion:   meta.AppVersion,
		Description:  meta.Description,
		Filename:     filename,
		DigestSHA256: sha256Hex,
		SizeBytes:    sizeBytes,
	}

	if err := h.db.SaveHelmChart(r.Context(), chartRecord, repo.IsImmutable); err != nil {
		if errors.Is(err, domain.ErrArtifactAlreadyExists) {
			http.Error(w, fmt.Sprintf("чарт %s-%s уже существует (репозиторий immutable)", meta.Name, meta.Version), http.StatusConflict)
			return
		}
		http.Error(w, "ошибка сохранения метаданных чарта в БД", http.StatusInternalServerError)
		return
	}

	art := &domain.Artifact{
		ID:          uuid.New(),
		SHA256:      sha256Hex,
		MD5:         md5Hex,
		SizeBytes:   sizeBytes,
		StoragePath: sha256Hex,
	}
	logicalPath := fmt.Sprintf("charts/%s", filename)
	_ = h.db.LinkArtifactToRepository(r.Context(), repo.ID, logicalPath, art)

	h.auditLog.Log(domain.AuditEvent{
		ActorID:        actor.UserID,
		ActorUsername:  actor.Username,
		Action:         domain.AuditActionUpload,
		RepositoryKey:  repo.Key,
		ArtifactSHA256: sha256Hex,
		Path:           logicalPath,
		ClientIP:       extractClientIP(r),
		UserAgent:      r.UserAgent(),
	})

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_, _ = w.Write([]byte(`{"saved":true}`))
}

// extractChartYAML безопасно извлекает корневой Chart.yaml из .tar.gz архива.
func extractChartYAML(tgzBytes []byte) (*chartMetadataYAML, error) {
	gzr, err := gzip.NewReader(bytes.NewReader(tgzBytes))
	if err != nil {
		return nil, fmt.Errorf("ошибка распаковки gzip: %w", err)
	}
	defer func() { _ = gzr.Close() }()

	tr := tar.NewReader(gzr)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("ошибка чтения tar: %w", err)
		}

		// Защита от Tar-Slip (Path Traversal): отклоняем пути с ".."
		cleanName := path.Clean(hdr.Name)
		if strings.HasPrefix(cleanName, "../") || strings.Contains(cleanName, "/../") || strings.HasPrefix(cleanName, "/") {
			continue
		}

		// В Helm-архиве Chart.yaml находится на глубине 1: "{chartName}/Chart.yaml"
		parts := strings.Split(cleanName, "/")
		if len(parts) == 2 && parts[1] == "Chart.yaml" && hdr.Typeflag == tar.TypeReg {
			yamlBytes, readErr := io.ReadAll(io.LimitReader(tr, maxChartYAMLSize))
			if readErr != nil {
				return nil, fmt.Errorf("ошибка чтения Chart.yaml: %w", readErr)
			}

			var meta chartMetadataYAML
			if err := yaml.Unmarshal(yamlBytes, &meta); err != nil {
				return nil, fmt.Errorf("ошибка парсинга Chart.yaml: %w", err)
			}
			if meta.Name == "" || meta.Version == "" {
				return nil, errors.New("в Chart.yaml отсутствуют обязательные поля name или version")
			}
			return &meta, nil
		}
	}

	return nil, errors.New("файл Chart.yaml не найден в архиве чарта")
}

// handleIndexYAML формирует или проксирует файл index.yaml для клиента helm.
func (h *Handler) handleIndexYAML(w http.ResponseWriter, r *http.Request, repo *domain.Repository) {
	actor := middleware.GetActor(r.Context())
	if err := h.enforcer.Authorize(actor, rbac.PermRead, repo); err != nil {
		w.Header().Set("WWW-Authenticate", `Basic realm="Artifact Registry Helm"`)
		http.Error(w, err.Error(), http.StatusUnauthorized)
		return
	}

	if repo.Type == domain.RepoTypeProxy {
		h.proxyIndexYAML(w, r, repo)
		return
	}

	charts, err := h.db.ListHelmCharts(r.Context(), repo.ID)
	if err != nil {
		http.Error(w, "ошибка чтения списка чартов", http.StatusInternalServerError)
		return
	}

	entries := make(map[string][]helmIndexEntry)
	for _, c := range charts {
		entries[c.ChartName] = append(entries[c.ChartName], helmIndexEntry{
			Name:        c.ChartName,
			Version:     c.Version,
			AppVersion:  c.AppVersion,
			Description: c.Description,
			Digest:      c.DigestSHA256,
			Created:     c.CreatedAt.UTC().Format(time.RFC3339),
			URLs:        []string{fmt.Sprintf("charts/%s", c.Filename)},
		})
	}

	doc := helmIndexDoc{
		APIVersion: "v1",
		Entries:    entries,
		Generated:  time.Now().UTC().Format(time.RFC3339),
	}

	outBytes, err := yaml.Marshal(&doc)
	if err != nil {
		http.Error(w, "ошибка сериализации index.yaml", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/x-yaml; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = w.Write(outBytes) // #nosec G705 -- YAML-документ сформирован структурированным сериализатором yaml.Marshal
	}
}

// proxyIndexYAML загружает index.yaml из upstream и переписывает ссылки urls на локальный репозиторий.
func (h *Handler) proxyIndexYAML(w http.ResponseWriter, r *http.Request, repo *domain.Repository) {
	targetURL, err := buildSafeHelmURL(repo.UpstreamURL, "index.yaml")
	if err != nil {
		http.Error(w, "некорректный upstream URL", http.StatusBadGateway)
		return
	}

	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, targetURL, nil) // #nosec G107 G704 -- Базовый URL задан администратором
	if err != nil {
		http.Error(w, "ошибка формирования upstream-запроса", http.StatusInternalServerError)
		return
	}

	resp, err := h.httpClient.Do(req) // #nosec G107 G704 -- Запрос index.yaml из upstream Helm
	if err != nil {
		http.Error(w, "upstream-репозиторий Helm недоступен", http.StatusBadGateway)
		return
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		http.Error(w, fmt.Sprintf("upstream вернул статус %d", resp.StatusCode), http.StatusBadGateway)
		return
	}

	bodyBytes, err := io.ReadAll(io.LimitReader(resp.Body, 32*1024*1024))
	if err != nil {
		http.Error(w, "ошибка чтения index.yaml из upstream", http.StatusBadGateway)
		return
	}

	var doc helmIndexDoc
	if err := yaml.Unmarshal(bodyBytes, &doc); err != nil {
		http.Error(w, "ошибка разбора index.yaml от upstream", http.StatusBadGateway)
		return
	}

	baseUpstream, _ := url.Parse(strings.TrimRight(repo.UpstreamURL, "/") + "/")

	h.upstreamCacheMu.Lock()
	for chartName, versions := range doc.Entries {
		for i := range versions {
			if len(versions[i].URLs) == 0 {
				continue
			}
			origURL := versions[i].URLs[0]
			resolvedURL := origURL
			if parsedHref, pErr := url.Parse(origURL); pErr == nil && baseUpstream != nil {
				resolvedURL = baseUpstream.ResolveReference(parsedHref).String()
			}

			filename := path.Base(resolvedURL)
			if !validHelmFilenameRegex.MatchString(filename) {
				filename = fmt.Sprintf("%s-%s.tgz", chartName, versions[i].Version)
			}

			digest := strings.ToLower(strings.TrimPrefix(versions[i].Digest, "sha256:"))
			if !validSHA256HexRegex.MatchString(digest) {
				digest = ""
			}

			cacheKey := fmt.Sprintf("%s:%s", repo.Key, filename)
			h.upstreamCharts[cacheKey] = upstreamChartRef{
				DownloadURL:  resolvedURL,
				DigestSHA256: digest,
				ChartName:    chartName,
				Version:      versions[i].Version,
				AppVersion:   versions[i].AppVersion,
				Description:  versions[i].Description,
			}

			// Подменяем URL в index.yaml на относительный путь локального кэша
			versions[i].URLs = []string{fmt.Sprintf("charts/%s", filename)}
		}
	}
	h.upstreamCacheMu.Unlock()

	rewrittenYAML, err := yaml.Marshal(&doc)
	if err != nil {
		http.Error(w, "ошибка сериализации проксированного index.yaml", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/x-yaml; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = w.Write(rewrittenYAML) // #nosec G705 -- Документ пересобран через yaml.Marshal с типом application/x-yaml
	}
}

// handleDownloadChart отдает архив чарта .tgz (из локального хранилища или кэшируя из upstream).
func (h *Handler) handleDownloadChart(w http.ResponseWriter, r *http.Request, repo *domain.Repository, filename string) {
	actor := middleware.GetActor(r.Context())
	if err := h.enforcer.Authorize(actor, rbac.PermRead, repo); err != nil {
		w.Header().Set("WWW-Authenticate", `Basic realm="Artifact Registry Helm"`)
		http.Error(w, err.Error(), http.StatusUnauthorized)
		return
	}

	chartRec, err := h.db.GetHelmChartByFilename(r.Context(), repo.ID, filename)
	if err != nil && repo.Type == domain.RepoTypeProxy {
		sfKey := fmt.Sprintf("helm-chart:%s:%s", repo.Key, filename)
		_, sfErr := h.sfGroup.Do(sfKey, func() (string, error) {
			if existing, _ := h.db.GetHelmChartByFilename(r.Context(), repo.ID, filename); existing != nil {
				return existing.DigestSHA256, nil
			}

			cacheKey := fmt.Sprintf("%s:%s", repo.Key, filename)
			h.upstreamCacheMu.RLock()
			ref, ok := h.upstreamCharts[cacheKey]
			h.upstreamCacheMu.RUnlock()

			if !ok || ref.DownloadURL == "" {
				return "", domain.ErrArtifactNotFound
			}

			parsedDL, pErr := url.Parse(ref.DownloadURL)
			if pErr != nil || (parsedDL.Scheme != "http" && parsedDL.Scheme != "https") {
				return "", errors.New("invalid upstream chart url")
			}

			upReq, reqErr := http.NewRequestWithContext(r.Context(), http.MethodGet, parsedDL.String(), nil) // #nosec G107 G704 -- URL извлечен из index.yaml доверенного upstream Helm
			if reqErr != nil {
				return "", reqErr
			}

			upResp, doErr := h.httpClient.Do(upReq) // #nosec G107 G704 -- Скачивание .tgz чарта из upstream Helm
			if doErr != nil {
				return "", doErr
			}
			defer func() { _ = upResp.Body.Close() }()

			if upResp.StatusCode == http.StatusNotFound {
				return "", domain.ErrArtifactNotFound
			}
			if upResp.StatusCode != http.StatusOK {
				return "", fmt.Errorf("upstream returned status %d", upResp.StatusCode)
			}

			// Сохраняем в BlobStore с проверкой SHA-256 digest из index.yaml
			sha256Hex, md5Hex, sizeBytes, putErr := h.blobStore.Put(r.Context(), upResp.Body, ref.DigestSHA256)
			if putErr != nil {
				return "", putErr
			}

			savedChart := &database.HelmChart{
				RepositoryID: repo.ID,
				ChartName:    ref.ChartName,
				Version:      ref.Version,
				AppVersion:   ref.AppVersion,
				Description:  ref.Description,
				Filename:     filename,
				DigestSHA256: sha256Hex,
				SizeBytes:    sizeBytes,
			}
			if dbErr := h.db.SaveHelmChart(r.Context(), savedChart, false); dbErr != nil {
				return "", dbErr
			}

			art := &domain.Artifact{
				ID:          uuid.New(),
				SHA256:      sha256Hex,
				MD5:         md5Hex,
				SizeBytes:   sizeBytes,
				StoragePath: sha256Hex,
			}
			_ = h.db.LinkArtifactToRepository(r.Context(), repo.ID, fmt.Sprintf("charts/%s", filename), art)

			return sha256Hex, nil
		})

		if sfErr != nil {
			if errors.Is(sfErr, domain.ErrArtifactNotFound) {
				http.Error(w, "чарт не найден в upstream", http.StatusNotFound)
				return
			}
			http.Error(w, fmt.Sprintf("ошибка кэширования чарта из upstream: %v", sfErr), http.StatusBadGateway)
			return
		}

		chartRec, err = h.db.GetHelmChartByFilename(r.Context(), repo.ID, filename)
	}

	if err != nil {
		if errors.Is(err, domain.ErrArtifactNotFound) {
			http.Error(w, "чарт не найден", http.StatusNotFound)
			return
		}
		http.Error(w, "ошибка поиска чарта", http.StatusInternalServerError)
		return
	}

	stream, size, err := h.blobStore.Get(r.Context(), chartRec.DigestSHA256)
	if err != nil {
		http.Error(w, "файл блоба отсутствует в хранилище", http.StatusNotFound)
		return
	}
	defer func() { _ = stream.Close() }()

	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	w.Header().Set("X-Checksum-Sha256", chartRec.DigestSHA256)
	w.WriteHeader(http.StatusOK)

	if r.Method == http.MethodGet {
		_, _ = io.Copy(w, stream)
		h.auditLog.Log(domain.AuditEvent{
			ActorID:        actor.UserID,
			ActorUsername:  actor.Username,
			Action:         domain.AuditActionDownload,
			RepositoryKey:  repo.Key,
			ArtifactSHA256: chartRec.DigestSHA256,
			Path:           fmt.Sprintf("charts/%s", filename),
			ClientIP:       extractClientIP(r),
			UserAgent:      r.UserAgent(),
		})
	}
}

func buildSafeHelmURL(rawBaseURL string, segments ...string) (string, error) {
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
