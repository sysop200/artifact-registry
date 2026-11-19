package pypi

import (
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/url"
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
)

var (
	pep503NormalizeRegex   = regexp.MustCompile(`[-_.]+`)
	validPEP503NameRegex   = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`)
	validPyPIFilenameRegex = regexp.MustCompile(`^[a-zA-Z0-9._-]+\.(whl|tar\.gz|zip|egg)$`)
	validSHA256HexRegex    = regexp.MustCompile(`^[a-f0-9]{64}$`)
	// Извлечение ссылок на дистрибутивы из HTML-индекса upstream PyPI (PEP 503)
	upstreamAnchorRegex = regexp.MustCompile(`(?i)<a\s+([^>]*?)href="([^"]+)"([^>]*)>([^<]+)</a>`)
	requiresPyAttrRegex = regexp.MustCompile(`(?i)data-requires-python="([^"]*)"`)
)

// upstreamFileRef хранит информацию о файле пакета, обнаруженном в индексе upstream PyPI.
type upstreamFileRef struct {
	DownloadURL    string
	SHA256         string
	RequiresPython string
}

// Handler реализует протокол PyPI (PEP 503 / PEP 691 + Legacy Upload) в режимах Hosted и Proxy.
type Handler struct {
	db         *database.PostgresDB
	blobStore  storage.BlobStore
	enforcer   *rbac.Enforcer
	auditLog   *audit.Logger
	httpClient *http.Client
	sfGroup    *singleflight.Group[string]

	// Кэш прямых URL для скачивания файлов из upstream (ключ: "repoKey:normName:filename")
	upstreamURLMu    sync.RWMutex
	upstreamURLCache map[string]upstreamFileRef
}

// NewHandler инициализирует обработчик репозиториев PyPI.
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
		sfGroup:          singleflight.NewGroup[string](),
		upstreamURLCache: make(map[string]upstreamFileRef),
	}
}

// NormalizePEP503Name приводит имя Python-пакета к каноническому виду согласно PEP 503.
func NormalizePEP503Name(name string) string {
	lower := strings.ToLower(strings.TrimSpace(name))
	return pep503NormalizeRegex.ReplaceAllString(lower, "-")
}

// ServeHTTP маршрутизирует запросы по префиксу /pypi/{repoKey}/...
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	trimmed := strings.TrimPrefix(r.URL.Path, "/pypi/")
	slashIdx := strings.IndexByte(trimmed, '/')
	if slashIdx <= 0 {
		http.Error(w, "репозиторий pypi не указан в пути", http.StatusNotFound)
		return
	}

	repoKey := trimmed[:slashIdx]
	rest := trimmed[slashIdx+1:]

	repo, err := h.db.GetRepositoryByKey(r.Context(), repoKey)
	if err != nil || repo.Format != "pypi" {
		http.Error(w, "pypi-репозиторий не найден", http.StatusNotFound)
		return
	}

	// 1. Загрузка пакета через twine upload / uv publish: POST /pypi/{repoKey}/
	if (rest == "" || rest == "legacy/") && r.Method == http.MethodPost {
		h.handleUploadPackage(w, r, repo)
		return
	}

	// 2. Корневой Simple Index: GET /pypi/{repoKey}/simple/
	if rest == "simple" || rest == "simple/" {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "метод не поддерживается", http.StatusMethodNotAllowed)
			return
		}
		h.handleSimpleRoot(w, r, repo)
		return
	}

	// 3. Индекс конкретного пакета: GET /pypi/{repoKey}/simple/{pkgName}/
	if strings.HasPrefix(rest, "simple/") {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "метод не поддерживается", http.StatusMethodNotAllowed)
			return
		}
		rawPkg := strings.Trim(strings.TrimPrefix(rest, "simple/"), "/")
		normPkg := NormalizePEP503Name(rawPkg)
		if !validPEP503NameRegex.MatchString(normPkg) {
			http.Error(w, "некорректное имя пакета PyPI", http.StatusBadRequest)
			return
		}
		h.handleSimpleProject(w, r, repo, normPkg)
		return
	}

	// 4. Скачивание файла дистрибутива: GET /pypi/{repoKey}/packages/{normPkg}/{filename}
	if strings.HasPrefix(rest, "packages/") {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "метод не поддерживается", http.StatusMethodNotAllowed)
			return
		}
		pkgTail := strings.TrimPrefix(rest, "packages/")
		parts := strings.Split(pkgTail, "/")
		if len(parts) != 2 {
			http.Error(w, "некорректный путь к файлу пакета", http.StatusBadRequest)
			return
		}
		normPkg := NormalizePEP503Name(parts[0])
		filename := parts[1]
		if !validPEP503NameRegex.MatchString(normPkg) || !validPyPIFilenameRegex.MatchString(filename) {
			http.Error(w, "некорректное имя пакета или файла дистрибутива", http.StatusBadRequest)
			return
		}
		h.handleDownloadFile(w, r, repo, normPkg, filename)
		return
	}

	http.Error(w, "неподдерживаемый эндпоинт PyPI", http.StatusNotFound)
}

const maxPyPIUploadSize = 512 << 20 // Максимальный размер загружаемого дистрибутива PyPI (512 МБ)

// handleUploadPackage обрабатывает публикацию пакета (`twine upload`) в Hosted-репозиторий потоково без буферизации в памяти.
func (h *Handler) handleUploadPackage(w http.ResponseWriter, r *http.Request, repo *domain.Repository) {
	if repo.Type != domain.RepoTypeHosted {
		http.Error(w, "публикация разрешена только в hosted-репозиторий", http.StatusMethodNotAllowed)
		return
	}

	actor := middleware.GetActor(r.Context())
	if err := h.enforcer.Authorize(actor, rbac.PermWrite, repo); err != nil {
		w.Header().Set("WWW-Authenticate", `Basic realm="Artifact Registry PyPI"`)
		http.Error(w, err.Error(), http.StatusUnauthorized)
		return
	}

	// Жестко ограничиваем общий размер тела HTTP-запроса для защиты от DoS (CWE-400)
	r.Body = http.MaxBytesReader(w, r.Body, maxPyPIUploadSize)

	mr, err := r.MultipartReader()
	if err != nil {
		http.Error(w, "ошибка инициализации потокового разбора multipart-запроса", http.StatusBadRequest)
		return
	}

	var (
		rawName        string
		version        string
		requiresPython string
		expectedSHA256 string
		filename       string
		sha256Hex      string
		md5Hex         string
		sizeBytes      int64
		fileUploaded   bool
	)

	// Потоково читаем поля формы и бинарный файл дистрибутива
	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			http.Error(w, "ошибка чтения multipart-потока или превышен лимит размера (512 МБ)", http.StatusBadRequest)
			return
		}

		fieldName := part.FormName()
		if fieldName == "content" {
			filename = part.FileName()
			if !validPyPIFilenameRegex.MatchString(filename) {
				_ = part.Close()
				http.Error(w, "недопустимое имя или расширение файла дистрибутива", http.StatusBadRequest)
				return
			}

			// Сохраняем файл в BlobStore сразу из сетевого потока
			sha256Hex, md5Hex, sizeBytes, err = h.blobStore.Put(r.Context(), part, "")
			_ = part.Close()
			if err != nil {
				http.Error(w, "ошибка сохранения файла в хранилище", http.StatusInternalServerError)
				return
			}
			fileUploaded = true
			continue
		}

		// Текстовые поля метаданных ограничиваем 64 КБ на поле
		valBytes, readErr := io.ReadAll(io.LimitReader(part, 64*1024))
		_ = part.Close()
		if readErr != nil {
			http.Error(w, "ошибка чтения поля метаданных", http.StatusBadRequest)
			return
		}

		val := strings.TrimSpace(string(valBytes))
		switch fieldName {
		case "name":
			rawName = val
		case "version":
			version = val
		case "requires_python":
			requiresPython = val
		case "sha256_digest":
			expectedSHA256 = strings.ToLower(val)
		}
	}

	if !fileUploaded {
		http.Error(w, "отсутствует файл пакета в поле content", http.StatusBadRequest)
		return
	}

	normName := NormalizePEP503Name(rawName)
	if !validPEP503NameRegex.MatchString(normName) || version == "" {
		http.Error(w, "отсутствуют обязательные метаданные name или version", http.StatusBadRequest)
		return
	}

	if expectedSHA256 != "" {
		if !validSHA256HexRegex.MatchString(expectedSHA256) {
			http.Error(w, "некорректный формат sha256_digest", http.StatusBadRequest)
			return
		}
		if sha256Hex != expectedSHA256 {
			http.Error(w, "контрольная сумма загруженного файла не совпадает с sha256_digest", http.StatusBadRequest)
			return
		}
	}

	pkgRecord := &database.PyPIPackageFile{
		RepositoryID:   repo.ID,
		NormalizedName: normName,
		RawName:        rawName,
		Version:        version,
		Filename:       filename,
		RequiresPython: requiresPython,
		BlobSHA256:     sha256Hex,
		SizeBytes:      sizeBytes,
	}

	if err := h.db.SavePyPIPackageFile(r.Context(), pkgRecord, repo.IsImmutable); err != nil {
		if errors.Is(err, domain.ErrArtifactAlreadyExists) {
			http.Error(w, fmt.Sprintf("файл %s уже существует (репозиторий immutable)", filename), http.StatusConflict)
			return
		}
		http.Error(w, "ошибка сохранения метаданных пакета в БД", http.StatusInternalServerError)
		return
	}

	art := &domain.Artifact{
		ID:          uuid.New(),
		SHA256:      sha256Hex,
		MD5:         md5Hex,
		SizeBytes:   sizeBytes,
		StoragePath: sha256Hex,
	}
	logicalPath := fmt.Sprintf("packages/%s/%s", normName, filename)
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

	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("OK"))
}

// handleSimpleRoot формирует корневую страницу /pypi/{repoKey}/simple/ со списком проектов.
func (h *Handler) handleSimpleRoot(w http.ResponseWriter, r *http.Request, repo *domain.Repository) {
	actor := middleware.GetActor(r.Context())
	if err := h.enforcer.Authorize(actor, rbac.PermRead, repo); err != nil {
		w.Header().Set("WWW-Authenticate", `Basic realm="Artifact Registry PyPI"`)
		http.Error(w, err.Error(), http.StatusUnauthorized)
		return
	}

	projects, err := h.db.ListPyPIProjects(r.Context(), repo.ID)
	if err != nil {
		http.Error(w, "ошибка чтения списка проектов", http.StatusInternalServerError)
		return
	}

	if wantsPEP691JSON(r) {
		type pep691Proj struct {
			Name string `json:"name"`
		}
		items := make([]pep691Proj, 0, len(projects))
		for _, p := range projects {
			items = append(items, pep691Proj{Name: p})
		}
		w.Header().Set("Content-Type", "application/vnd.pypi.simple.v1+json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"meta":     map[string]string{"api-version": "1.0"},
			"projects": items,
		})
		return
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	var sb strings.Builder
	sb.WriteString("<!DOCTYPE html><html><head><meta name=\"pypi:repository-version\" content=\"1.0\"><title>Simple Index</title></head><body>\n")
	for _, p := range projects {
		escaped := html.EscapeString(p)
		fmt.Fprintf(&sb, "<a href=\"/pypi/%s/simple/%s/\">%s</a><br/>\n", html.EscapeString(repo.Key), escaped, escaped)
	}
	sb.WriteString("</body></html>")
	_, _ = w.Write([]byte(sb.String()))
}

// handleSimpleProject формирует индекс файлов конкретного пакета (PEP 503 HTML или PEP 691 JSON).
func (h *Handler) handleSimpleProject(w http.ResponseWriter, r *http.Request, repo *domain.Repository, normPkg string) {
	actor := middleware.GetActor(r.Context())
	if err := h.enforcer.Authorize(actor, rbac.PermRead, repo); err != nil {
		w.Header().Set("WWW-Authenticate", `Basic realm="Artifact Registry PyPI"`)
		http.Error(w, err.Error(), http.StatusUnauthorized)
		return
	}

	if repo.Type == domain.RepoTypeProxy {
		h.proxySimpleProject(w, r, repo, normPkg)
		return
	}

	files, err := h.db.ListPyPIPackageFiles(r.Context(), repo.ID, normPkg)
	if err != nil {
		http.Error(w, "ошибка чтения файлов пакета", http.StatusInternalServerError)
		return
	}
	if len(files) == 0 {
		http.Error(w, "пакет не найден", http.StatusNotFound)
		return
	}

	h.renderProjectIndex(w, r, repo.Key, normPkg, files)
}

// proxySimpleProject получает индекс пакета из upstream PyPI и переписывает ссылки на наш реестр.
func (h *Handler) proxySimpleProject(w http.ResponseWriter, r *http.Request, repo *domain.Repository, normPkg string) {
	targetURL, err := buildSafePyPIURL(repo.UpstreamURL, normPkg+"/")
	if err != nil {
		http.Error(w, "некорректный upstream URL", http.StatusBadGateway)
		return
	}

	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, targetURL, nil) // #nosec G107 G704 -- Базовый URL задан администратором, имя пакета провалидировано по PEP 503
	if err != nil {
		http.Error(w, "ошибка формирования upstream-запроса", http.StatusInternalServerError)
		return
	}
	req.Header.Set("Accept", "text/html")

	resp, err := h.httpClient.Do(req) // #nosec G107 G704 -- Запрос к настроенному upstream PyPI
	if err != nil {
		// Fallback на локально закэшированные файлы, если upstream недоступен
		if localFiles, dbErr := h.db.ListPyPIPackageFiles(r.Context(), repo.ID, normPkg); dbErr == nil && len(localFiles) > 0 {
			h.renderProjectIndex(w, r, repo.Key, normPkg, localFiles)
			return
		}
		http.Error(w, "upstream-реестр PyPI недоступен", http.StatusBadGateway)
		return
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusNotFound {
		http.Error(w, "пакет не найден в upstream", http.StatusNotFound)
		return
	}
	if resp.StatusCode != http.StatusOK {
		http.Error(w, fmt.Sprintf("upstream вернул статус %d", resp.StatusCode), http.StatusBadGateway)
		return
	}

	bodyBytes, err := io.ReadAll(io.LimitReader(resp.Body, 16*1024*1024))
	if err != nil {
		http.Error(w, "ошибка чтения индекса из upstream", http.StatusBadGateway)
		return
	}

	baseUpstream, _ := url.Parse(targetURL)
	matches := upstreamAnchorRegex.FindAllStringSubmatch(string(bodyBytes), -1)

	var virtualFiles []database.PyPIPackageFile
	h.upstreamURLMu.Lock()
	for _, m := range matches {
		if len(m) < 5 {
			continue
		}
		attrs := m[1] + " " + m[3]
		rawHref := html.UnescapeString(m[2])
		filename := strings.TrimSpace(m[4])

		if !validPyPIFilenameRegex.MatchString(filename) {
			continue
		}

		// Извлекаем фрагмент #sha256=... из ссылки upstream
		var sha256Hex string
		if hashIdx := strings.Index(rawHref, "#sha256="); hashIdx >= 0 {
			candidate := strings.ToLower(rawHref[hashIdx+len("#sha256="):])
			if validSHA256HexRegex.MatchString(candidate) {
				sha256Hex = candidate
			}
			rawHref = rawHref[:hashIdx]
		}

		// Разрешаем относительный или абсолютный URL скачивания файла в upstream
		resolvedURL := rawHref
		if parsedHref, pErr := url.Parse(rawHref); pErr == nil && baseUpstream != nil {
			resolvedURL = baseUpstream.ResolveReference(parsedHref).String()
		}

		var reqPy string
		if pyMatch := requiresPyAttrRegex.FindStringSubmatch(attrs); len(pyMatch) == 2 {
			reqPy = html.UnescapeString(pyMatch[1])
		}

		cacheKey := fmt.Sprintf("%s:%s:%s", repo.Key, normPkg, filename)
		h.upstreamURLCache[cacheKey] = upstreamFileRef{
			DownloadURL:    resolvedURL,
			SHA256:         sha256Hex,
			RequiresPython: reqPy,
		}

		virtualFiles = append(virtualFiles, database.PyPIPackageFile{
			NormalizedName: normPkg,
			Filename:       filename,
			RequiresPython: reqPy,
			BlobSHA256:     sha256Hex,
		})
	}
	h.upstreamURLMu.Unlock()

	if len(virtualFiles) == 0 {
		http.Error(w, "дистрибутивы пакета не найдены", http.StatusNotFound)
		return
	}

	h.renderProjectIndex(w, r, repo.Key, normPkg, virtualFiles)
}

// renderProjectIndex формирует ответ PEP 503 (HTML) или PEP 691 (JSON) со ссылками на локальный реестр.
func (h *Handler) renderProjectIndex(w http.ResponseWriter, r *http.Request, repoKey, normPkg string, files []database.PyPIPackageFile) {
	if wantsPEP691JSON(r) {
		type pep691File struct {
			Filename       string            `json:"filename"`
			URL            string            `json:"url"`
			Hashes         map[string]string `json:"hashes,omitempty"`
			RequiresPython string            `json:"requires-python,omitempty"`
		}
		items := make([]pep691File, 0, len(files))
		for _, f := range files {
			fileURL := fmt.Sprintf("/pypi/%s/packages/%s/%s", repoKey, normPkg, f.Filename)
			hashes := make(map[string]string)
			if f.BlobSHA256 != "" {
				hashes["sha256"] = f.BlobSHA256
			}
			items = append(items, pep691File{
				Filename:       f.Filename,
				URL:            fileURL,
				Hashes:         hashes,
				RequiresPython: f.RequiresPython,
			})
		}
		w.Header().Set("Content-Type", "application/vnd.pypi.simple.v1+json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"meta":  map[string]string{"api-version": "1.0"},
			"name":  normPkg,
			"files": items,
		})
		return
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	var sb strings.Builder
	fmt.Fprintf(&sb, "<!DOCTYPE html><html><head><meta name=\"pypi:repository-version\" content=\"1.0\"><title>Links for %s</title></head><body>\n", html.EscapeString(normPkg))
	for _, f := range files {
		href := fmt.Sprintf("/pypi/%s/packages/%s/%s", html.EscapeString(repoKey), html.EscapeString(normPkg), html.EscapeString(f.Filename))
		if f.BlobSHA256 != "" {
			href += "#sha256=" + html.EscapeString(f.BlobSHA256)
		}
		pyAttr := ""
		if f.RequiresPython != "" {
			pyAttr = fmt.Sprintf(" data-requires-python=\"%s\"", html.EscapeString(f.RequiresPython))
		}
		fmt.Fprintf(&sb, "<a href=\"%s\"%s>%s</a><br/>\n", href, pyAttr, html.EscapeString(f.Filename))
	}
	sb.WriteString("</body></html>")
	_, _ = w.Write([]byte(sb.String()))
}

// handleDownloadFile отдает .whl / .tar.gz файл (из локального хранилища или кэшируя из upstream).
func (h *Handler) handleDownloadFile(w http.ResponseWriter, r *http.Request, repo *domain.Repository, normPkg, filename string) {
	actor := middleware.GetActor(r.Context())
	if err := h.enforcer.Authorize(actor, rbac.PermRead, repo); err != nil {
		w.Header().Set("WWW-Authenticate", `Basic realm="Artifact Registry PyPI"`)
		http.Error(w, err.Error(), http.StatusUnauthorized)
		return
	}

	pkgFile, err := h.db.GetPyPIPackageFile(r.Context(), repo.ID, normPkg, filename)
	if err != nil && repo.Type == domain.RepoTypeProxy {
		// Промах кэша: скачиваем из upstream с дедупликацией через singleflight
		sfKey := fmt.Sprintf("pypi-file:%s:%s:%s", repo.Key, normPkg, filename)
		_, sfErr := h.sfGroup.Do(sfKey, func() (string, error) {
			if existing, _ := h.db.GetPyPIPackageFile(r.Context(), repo.ID, normPkg, filename); existing != nil {
				return existing.BlobSHA256, nil
			}

			cacheKey := fmt.Sprintf("%s:%s:%s", repo.Key, normPkg, filename)
			h.upstreamURLMu.RLock()
			ref, ok := h.upstreamURLCache[cacheKey]
			h.upstreamURLMu.RUnlock()

			if !ok || ref.DownloadURL == "" {
				return "", domain.ErrArtifactNotFound
			}

			parsedDL, pErr := url.Parse(ref.DownloadURL)
			if pErr != nil || (parsedDL.Scheme != "http" && parsedDL.Scheme != "https") {
				return "", errors.New("invalid upstream package download url")
			}

			upReq, reqErr := http.NewRequestWithContext(r.Context(), http.MethodGet, parsedDL.String(), nil) // #nosec G107 G704 -- URL извлечен из индекса доверенного upstream PyPI
			if reqErr != nil {
				return "", reqErr
			}

			upResp, doErr := h.httpClient.Do(upReq) // #nosec G107 G704 -- Скачивание пакета из настроенного upstream PyPI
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

			// Сохраняем в BlobStore с проверкой SHA-256, если хэш был указан в индексе upstream
			sha256Hex, md5Hex, sizeBytes, putErr := h.blobStore.Put(r.Context(), upResp.Body, ref.SHA256)
			if putErr != nil {
				return "", putErr
			}

			savedMeta := &database.PyPIPackageFile{
				RepositoryID:   repo.ID,
				NormalizedName: normPkg,
				RawName:        normPkg,
				Version:        extractVersionFromFilename(filename),
				Filename:       filename,
				RequiresPython: ref.RequiresPython,
				BlobSHA256:     sha256Hex,
				SizeBytes:      sizeBytes,
			}
			if dbErr := h.db.SavePyPIPackageFile(r.Context(), savedMeta, false); dbErr != nil {
				return "", dbErr
			}

			art := &domain.Artifact{
				ID:          uuid.New(),
				SHA256:      sha256Hex,
				MD5:         md5Hex,
				SizeBytes:   sizeBytes,
				StoragePath: sha256Hex,
			}
			_ = h.db.LinkArtifactToRepository(r.Context(), repo.ID, fmt.Sprintf("packages/%s/%s", normPkg, filename), art)

			return sha256Hex, nil
		})

		if sfErr != nil {
			if errors.Is(sfErr, domain.ErrArtifactNotFound) {
				http.Error(w, "файл пакета не найден в upstream", http.StatusNotFound)
				return
			}
			http.Error(w, fmt.Sprintf("ошибка кэширования пакета из upstream: %v", sfErr), http.StatusBadGateway)
			return
		}

		pkgFile, err = h.db.GetPyPIPackageFile(r.Context(), repo.ID, normPkg, filename)
	}

	if err != nil {
		if errors.Is(err, domain.ErrArtifactNotFound) {
			http.Error(w, "файл пакета не найден", http.StatusNotFound)
			return
		}
		http.Error(w, "ошибка поиска файла пакета", http.StatusInternalServerError)
		return
	}

	stream, size, err := h.blobStore.Get(r.Context(), pkgFile.BlobSHA256)
	if err != nil {
		http.Error(w, "файл блоба отсутствует в хранилище", http.StatusNotFound)
		return
	}
	defer func() { _ = stream.Close() }()

	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	w.Header().Set("X-Checksum-Sha256", pkgFile.BlobSHA256)
	w.WriteHeader(http.StatusOK)

	if r.Method == http.MethodGet {
		_, _ = io.Copy(w, stream)
		h.auditLog.Log(domain.AuditEvent{
			ActorID:        actor.UserID,
			ActorUsername:  actor.Username,
			Action:         domain.AuditActionDownload,
			RepositoryKey:  repo.Key,
			ArtifactSHA256: pkgFile.BlobSHA256,
			Path:           fmt.Sprintf("packages/%s/%s", normPkg, filename),
			ClientIP:       extractClientIP(r),
			UserAgent:      r.UserAgent(),
		})
	}
}

func buildSafePyPIURL(rawBaseURL string, segments ...string) (string, error) {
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
	// Сохраняем завершающий слеш для PEP 503 Simple API
	if len(segments) > 0 && strings.HasSuffix(segments[len(segments)-1], "/") && !strings.HasSuffix(joined, "/") {
		joined += "/"
	}
	parsedBase.Path = joined
	parsedBase.RawQuery = ""
	parsedBase.Fragment = ""
	return parsedBase.String(), nil
}

func wantsPEP691JSON(r *http.Request) bool {
	return strings.Contains(r.Header.Get("Accept"), "application/vnd.pypi.simple.v1+json")
}

func extractVersionFromFilename(filename string) string {
	parts := strings.Split(filename, "-")
	if len(parts) >= 2 {
		return parts[1]
	}
	return "unknown"
}

func extractClientIP(req *http.Request) string {
	host, _, err := net.SplitHostPort(req.RemoteAddr)
	if err != nil {
		return req.RemoteAddr
	}
	return host
}
