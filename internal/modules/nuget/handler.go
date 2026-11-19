package nuget

import (
	"archive/zip"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"artifact-registry/internal/domain"
	"artifact-registry/internal/infrastructure/database"
	"artifact-registry/internal/infrastructure/storage"
	"artifact-registry/internal/security/audit"
	"artifact-registry/internal/security/auth"
	"artifact-registry/internal/security/rbac"
	"artifact-registry/internal/transport/http/middleware"
	"artifact-registry/pkg/singleflight"

	"github.com/google/uuid"
)

const (
	maxNuGetUploadSize = 512 << 20 // Максимальный размер .nupkg пакета (512 МБ)
	maxNuspecXMLSize   = 1 << 20   // Максимальный размер .nuspec файла внутри архива (1 МБ)
)

var (
	validNuGetIDRegex      = regexp.MustCompile(`^[a-zA-Z0-9._-]+$`)
	validNuGetVersionRegex = regexp.MustCompile(`^[a-zA-Z0-9._+-]+$`)
)

// Handler реализует NuGet Server API v3 (Hosted и Proxy режимы).
type Handler struct {
	db         *database.PostgresDB
	blobStore  storage.BlobStore
	enforcer   *rbac.Enforcer
	auditLog   *audit.Logger
	httpClient *http.Client
	sfGroup    *singleflight.Group[string]

	// Кэш разрешенного PackageBaseAddress для upstream-репозиториев NuGet
	upstreamBaseMu    sync.RWMutex
	upstreamBaseCache map[string]string
}

// NewHandler инициализирует обработчик NuGet-реестра.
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
		sfGroup:           singleflight.NewGroup[string](),
		upstreamBaseCache: make(map[string]string),
	}
}

// resolveActor извлекает субъекта из контекста или проверяет заголовок X-NuGet-ApiKey (PAT).
func (h *Handler) resolveActor(r *http.Request) *domain.Actor {
	actor := middleware.GetActor(r.Context())
	if !actor.IsAnonymous {
		return actor
	}

	apiKey := strings.TrimSpace(r.Header.Get("X-NuGet-ApiKey"))
	if apiKey != "" {
		tokenHash := auth.HashToken(apiKey)
		if resolved, err := h.db.GetActorByTokenHash(r.Context(), tokenHash); err == nil {
			return resolved
		}
	}
	return actor
}

// ServeHTTP маршрутизирует запросы по префиксу /nuget/{repoKey}/...
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	trimmed := strings.TrimPrefix(r.URL.Path, "/nuget/")
	slashIdx := strings.IndexByte(trimmed, '/')
	if slashIdx <= 0 {
		http.Error(w, "репозиторий nuget не указан в пути", http.StatusNotFound)
		return
	}

	repoKey := trimmed[:slashIdx]
	rest := trimmed[slashIdx+1:]

	repo, err := h.db.GetRepositoryByKey(r.Context(), repoKey)
	if err != nil || repo.Format != "nuget" {
		http.Error(w, "nuget-репозиторий не найден", http.StatusNotFound)
		return
	}

	// 1. NuGet V3 Service Index: GET /nuget/{repoKey}/v3/index.json
	if rest == "v3/index.json" {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "метод не поддерживается", http.StatusMethodNotAllowed)
			return
		}
		h.handleServiceIndex(w, r, repo)
		return
	}

	// 2. Публикация пакета: PUT /nuget/{repoKey}/api/v2/package
	if rest == "api/v2/package" || rest == "api/v2/package/" {
		if r.Method != http.MethodPut {
			http.Error(w, "метод не поддерживается", http.StatusMethodNotAllowed)
			return
		}
		h.handlePushPackage(w, r, repo)
		return
	}

	// 3. Ресурсы PackageBaseAddress/3.0.0: /nuget/{repoKey}/v3-flatcontainer/...
	if strings.HasPrefix(rest, "v3-flatcontainer/") {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "метод не поддерживается", http.StatusMethodNotAllowed)
			return
		}
		flatTail := strings.TrimPrefix(rest, "v3-flatcontainer/")
		h.handleFlatContainer(w, r, repo, flatTail)
		return
	}

	http.Error(w, "неподдерживаемый эндпоинт NuGet API", http.StatusNotFound)
}

// handleServiceIndex возвращает JSON-описание ресурсов NuGet V3 для клиента dotnet/nuget.
func (h *Handler) handleServiceIndex(w http.ResponseWriter, r *http.Request, repo *domain.Repository) {
	actor := h.resolveActor(r)
	if err := h.enforcer.Authorize(actor, rbac.PermRead, repo); err != nil {
		w.Header().Set("WWW-Authenticate", `Basic realm="Artifact Registry NuGet"`)
		http.Error(w, err.Error(), http.StatusUnauthorized)
		return
	}

	baseURL := resolveBaseRequestURL(r)
	repoPrefix := fmt.Sprintf("%s/nuget/%s", baseURL, repo.Key)

	resources := []map[string]string{
		{
			"@id":     repoPrefix + "/v3-flatcontainer/",
			"@type":   "PackageBaseAddress/3.0.0",
			"comment": "Базовый адрес для скачивания .nupkg пакетов и списков версий",
		},
	}

	if repo.Type == domain.RepoTypeHosted {
		resources = append(resources, map[string]string{
			"@id":     repoPrefix + "/api/v2/package",
			"@type":   "PackagePublish/2.0.0",
			"comment": "Эндпоинт публикации пакетов NuGet (dotnet nuget push)",
		})
	}

	indexDoc := map[string]any{
		"version":   "3.0.0",
		"resources": resources,
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(indexDoc)
}

// nuspecXML отражает структуру корневого файла .nuspec внутри архива .nupkg.
type nuspecXML struct {
	XMLName  xml.Name `xml:"package"`
	Metadata struct {
		ID      string `xml:"id"`
		Version string `xml:"version"`
	} `xml:"metadata"`
}

// handlePushPackage принимает .nupkg пакет (multipart или raw-поток), извлекает .nuspec и сохраняет в БД и BlobStore.
func (h *Handler) handlePushPackage(w http.ResponseWriter, r *http.Request, repo *domain.Repository) {
	if repo.Type != domain.RepoTypeHosted {
		http.Error(w, "публикация разрешена только в hosted-репозиторий", http.StatusMethodNotAllowed)
		return
	}

	actor := h.resolveActor(r)
	if err := h.enforcer.Authorize(actor, rbac.PermWrite, repo); err != nil {
		w.Header().Set("WWW-Authenticate", `Basic realm="Artifact Registry NuGet"`)
		http.Error(w, err.Error(), http.StatusUnauthorized)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxNuGetUploadSize)

	// Записываем входящий пакет во временный файл на диске для безопасного случайного доступа archive/zip
	tmpFile, err := os.CreateTemp("", "nuget-upload-*.nupkg")
	if err != nil {
		http.Error(w, "ошибка создания временного файла", http.StatusInternalServerError)
		return
	}
	tmpName := tmpFile.Name()
	defer func() {
		_ = tmpFile.Close()
		_ = os.Remove(tmpName) // #nosec G703 -- Имя файла сгенерировано системным вызовом os.CreateTemp
	}()

	contentType := r.Header.Get("Content-Type")
	var writtenBytes int64

	if strings.HasPrefix(contentType, "multipart/form-data") {
		mr, mrErr := r.MultipartReader()
		if mrErr != nil {
			http.Error(w, "ошибка инициализации multipart-потока", http.StatusBadRequest)
			return
		}
		foundPart := false
		for {
			part, pErr := mr.NextPart()
			if errors.Is(pErr, io.EOF) {
				break
			}
			if pErr != nil {
				http.Error(w, "ошибка чтения multipart-запроса", http.StatusBadRequest)
				return
			}
			if part.FormName() == "package" || part.FileName() != "" {
				writtenBytes, err = io.Copy(tmpFile, part)
				_ = part.Close()
				if err != nil {
					http.Error(w, "ошибка записи тела пакета", http.StatusBadRequest)
					return
				}
				foundPart = true
				break
			}
			_ = part.Close()
		}
		if !foundPart {
			http.Error(w, "файл пакета не найден в multipart-запросе", http.StatusBadRequest)
			return
		}
	} else {
		writtenBytes, err = io.Copy(tmpFile, r.Body)
		if err != nil {
			http.Error(w, "ошибка чтения тела пакета", http.StatusBadRequest)
			return
		}
	}

	if writtenBytes == 0 {
		http.Error(w, "пустой файл пакета", http.StatusBadRequest)
		return
	}

	// Читаем .nuspec из ZIP-архива .nupkg
	origID, origVersion, rawNuspec, err := extractNuspecMetadata(tmpFile, writtenBytes)
	if err != nil {
		http.Error(w, fmt.Sprintf("некорректный пакет .nupkg: %v", err), http.StatusBadRequest)
		return
	}

	normID := strings.ToLower(strings.TrimSpace(origID))
	normVersion := strings.ToLower(strings.TrimSpace(origVersion))

	if !validNuGetIDRegex.MatchString(normID) || !validNuGetVersionRegex.MatchString(normVersion) {
		http.Error(w, "некорректный идентификатор или версия пакета в .nuspec", http.StatusBadRequest)
		return
	}

	// Перемещаем указатель в начало временного файла и сохраняем блоб в CAS BlobStore
	if _, err := tmpFile.Seek(0, io.SeekStart); err != nil {
		http.Error(w, "ошибка позиционирования файла", http.StatusInternalServerError)
		return
	}

	sha256Hex, md5Hex, sizeBytes, err := h.blobStore.Put(r.Context(), tmpFile, "")
	if err != nil {
		http.Error(w, "ошибка сохранения пакета в хранилище", http.StatusInternalServerError)
		return
	}

	pkgRecord := &database.NuGetPackage{
		RepositoryID:      repo.ID,
		NormalizedID:      normID,
		OriginalID:        origID,
		NormalizedVersion: normVersion,
		OriginalVersion:   origVersion,
		NuspecXML:         rawNuspec,
		BlobSHA256:        sha256Hex,
		SizeBytes:         sizeBytes,
	}

	if err := h.db.SaveNuGetPackage(r.Context(), pkgRecord, repo.IsImmutable); err != nil {
		if errors.Is(err, domain.ErrArtifactAlreadyExists) {
			http.Error(w, fmt.Sprintf("пакет %s %s уже существует (репозиторий immutable)", origID, origVersion), http.StatusConflict)
			return
		}
		http.Error(w, "ошибка сохранения метаданных NuGet в БД", http.StatusInternalServerError)
		return
	}

	art := &domain.Artifact{
		ID:          uuid.New(),
		SHA256:      sha256Hex,
		MD5:         md5Hex,
		SizeBytes:   sizeBytes,
		StoragePath: sha256Hex,
	}
	logicalPath := fmt.Sprintf("v3-flatcontainer/%s/%s/%s.%s.nupkg", normID, normVersion, normID, normVersion)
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

	w.WriteHeader(http.StatusCreated)
}

// extractNuspecMetadata безопасно извлекает и парсит корневой .nuspec из ZIP-архива .nupkg.
func extractNuspecMetadata(f io.ReaderAt, size int64) (string, string, string, error) {
	zr, err := zip.NewReader(f, size)
	if err != nil {
		return "", "", "", fmt.Errorf("ошибка открытия ZIP: %w", err)
	}

	for _, entry := range zr.File {
		// Защита от Zip-Slip и вложенных директорий: .nuspec в NuGet всегда лежит в корне архива
		if strings.Contains(entry.Name, "/") || strings.Contains(entry.Name, "\\") || strings.Contains(entry.Name, "..") {
			continue
		}
		if strings.HasSuffix(strings.ToLower(entry.Name), ".nuspec") {
			rc, err := entry.Open()
			if err != nil {
				return "", "", "", fmt.Errorf("ошибка чтения .nuspec: %w", err)
			}
			xmlBytes, readErr := io.ReadAll(io.LimitReader(rc, maxNuspecXMLSize))
			_ = rc.Close()
			if readErr != nil {
				return "", "", "", fmt.Errorf("ошибка чтения содержимого .nuspec: %w", readErr)
			}

			var spec nuspecXML
			if err := xml.Unmarshal(xmlBytes, &spec); err != nil {
				return "", "", "", fmt.Errorf("ошибка парсинга XML .nuspec: %w", err)
			}
			if spec.Metadata.ID == "" || spec.Metadata.Version == "" {
				return "", "", "", errors.New("в .nuspec отсутствуют теги id или version")
			}
			return spec.Metadata.ID, spec.Metadata.Version, string(xmlBytes), nil
		}
	}

	return "", "", "", errors.New("файл .nuspec не найден внутри архива .nupkg")
}

// handleFlatContainer обрабатывает запросы /v3-flatcontainer/{id}/index.json, .nupkg и .nuspec.
func (h *Handler) handleFlatContainer(w http.ResponseWriter, r *http.Request, repo *domain.Repository, flatTail string) {
	actor := h.resolveActor(r)
	if err := h.enforcer.Authorize(actor, rbac.PermRead, repo); err != nil {
		w.Header().Set("WWW-Authenticate", `Basic realm="Artifact Registry NuGet"`)
		http.Error(w, err.Error(), http.StatusUnauthorized)
		return
	}

	parts := strings.Split(flatTail, "/")
	if len(parts) < 2 {
		http.Error(w, "некорректный путь flatcontainer", http.StatusBadRequest)
		return
	}

	normID := strings.ToLower(parts[0])
	if !validNuGetIDRegex.MatchString(normID) {
		http.Error(w, "некорректный идентификатор пакета NuGet", http.StatusBadRequest)
		return
	}

	// Запрос списка версий: {id}/index.json
	if len(parts) == 2 && parts[1] == "index.json" {
		h.handleVersionsIndex(w, r, repo, normID)
		return
	}

	// Запрос конкретного файла версии: {id}/{version}/{filename}
	if len(parts) == 3 {
		normVersion := strings.ToLower(parts[1])
		filename := strings.ToLower(parts[2])
		if !validNuGetVersionRegex.MatchString(normVersion) {
			http.Error(w, "некорректная версия пакета NuGet", http.StatusBadRequest)
			return
		}

		expectedNupkg := fmt.Sprintf("%s.%s.nupkg", normID, normVersion)
		expectedNuspec := fmt.Sprintf("%s.nuspec", normID)

		if filename == expectedNupkg {
			h.handleDownloadNupkg(w, r, repo, actor, normID, normVersion, filename)
			return
		}
		if filename == expectedNuspec {
			h.handleDownloadNuspec(w, r, repo, normID, normVersion)
			return
		}
	}

	http.Error(w, "запрашиваемый ресурс flatcontainer не найден", http.StatusNotFound)
}

func (h *Handler) handleVersionsIndex(w http.ResponseWriter, r *http.Request, repo *domain.Repository, normID string) {
	if repo.Type == domain.RepoTypeProxy {
		baseAddr, err := h.resolveUpstreamPackageBaseAddress(r.Context(), repo)
		if err != nil {
			http.Error(w, fmt.Sprintf("ошибка получения upstream PackageBaseAddress: %v", err), http.StatusBadGateway)
			return
		}

		targetURL, err := buildSafeNuGetURL(baseAddr, normID, "index.json")
		if err != nil {
			http.Error(w, "некорректный upstream URL", http.StatusBadGateway)
			return
		}

		upReq, err := http.NewRequestWithContext(r.Context(), http.MethodGet, targetURL, nil) // #nosec G107 G704 -- URL провалидирован через validNuGetIDRegex
		if err != nil {
			http.Error(w, "ошибка формирования запроса к upstream", http.StatusInternalServerError)
			return
		}

		upResp, err := h.httpClient.Do(upReq) // #nosec G107 G704 -- Запрос к настроенному upstream NuGet
		if err != nil {
			http.Error(w, "upstream-реестр NuGet недоступен", http.StatusBadGateway)
			return
		}
		defer func() { _ = upResp.Body.Close() }()

		if upResp.StatusCode == http.StatusNotFound {
			http.Error(w, "пакет не найден в upstream", http.StatusNotFound)
			return
		}
		if upResp.StatusCode != http.StatusOK {
			http.Error(w, fmt.Sprintf("upstream вернул статус %d", upResp.StatusCode), http.StatusBadGateway)
			return
		}

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = io.Copy(w, io.LimitReader(upResp.Body, 8*1024*1024))
		return
	}

	versions, err := h.db.ListNuGetVersions(r.Context(), repo.ID, normID)
	if err != nil {
		http.Error(w, "ошибка чтения списка версий", http.StatusInternalServerError)
		return
	}
	if len(versions) == 0 {
		http.Error(w, "пакет не найден", http.StatusNotFound)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string][]string{"versions": versions})
}

func (h *Handler) handleDownloadNupkg(w http.ResponseWriter, r *http.Request, repo *domain.Repository, actor *domain.Actor, normID, normVersion, filename string) {
	pkg, err := h.db.GetNuGetPackage(r.Context(), repo.ID, normID, normVersion)
	if err != nil && repo.Type == domain.RepoTypeProxy {
		sfKey := fmt.Sprintf("nuget-pkg:%s:%s:%s", repo.Key, normID, normVersion)
		_, sfErr := h.sfGroup.Do(sfKey, func() (string, error) {
			if existing, _ := h.db.GetNuGetPackage(r.Context(), repo.ID, normID, normVersion); existing != nil {
				return existing.BlobSHA256, nil
			}

			baseAddr, bErr := h.resolveUpstreamPackageBaseAddress(r.Context(), repo)
			if bErr != nil {
				return "", bErr
			}

			targetURL, uErr := buildSafeNuGetURL(baseAddr, normID, normVersion, filename)
			if uErr != nil {
				return "", uErr
			}

			upReq, reqErr := http.NewRequestWithContext(r.Context(), http.MethodGet, targetURL, nil) // #nosec G107 G704 -- URL провалидирован
			if reqErr != nil {
				return "", reqErr
			}

			upResp, doErr := h.httpClient.Do(upReq) // #nosec G107 G704 -- Скачивание .nupkg из upstream NuGet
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

			sha256Hex, md5Hex, sizeBytes, putErr := h.blobStore.Put(r.Context(), upResp.Body, "")
			if putErr != nil {
				return "", putErr
			}

			cachedPkg := &database.NuGetPackage{
				RepositoryID:      repo.ID,
				NormalizedID:      normID,
				OriginalID:        normID,
				NormalizedVersion: normVersion,
				OriginalVersion:   normVersion,
				BlobSHA256:        sha256Hex,
				SizeBytes:         sizeBytes,
			}
			if dbErr := h.db.SaveNuGetPackage(r.Context(), cachedPkg, false); dbErr != nil {
				return "", dbErr
			}

			art := &domain.Artifact{
				ID:          uuid.New(),
				SHA256:      sha256Hex,
				MD5:         md5Hex,
				SizeBytes:   sizeBytes,
				StoragePath: sha256Hex,
			}
			logicalPath := fmt.Sprintf("v3-flatcontainer/%s/%s/%s", normID, normVersion, filename)
			_ = h.db.LinkArtifactToRepository(r.Context(), repo.ID, logicalPath, art)

			return sha256Hex, nil
		})

		if sfErr != nil {
			if errors.Is(sfErr, domain.ErrArtifactNotFound) {
				http.Error(w, "пакет не найден в upstream", http.StatusNotFound)
				return
			}
			http.Error(w, fmt.Sprintf("ошибка кэширования .nupkg из upstream: %v", sfErr), http.StatusBadGateway)
			return
		}

		pkg, err = h.db.GetNuGetPackage(r.Context(), repo.ID, normID, normVersion)
	}

	if err != nil {
		if errors.Is(err, domain.ErrArtifactNotFound) {
			http.Error(w, "пакет не найден", http.StatusNotFound)
			return
		}
		http.Error(w, "ошибка поиска пакета", http.StatusInternalServerError)
		return
	}

	stream, size, err := h.blobStore.Get(r.Context(), pkg.BlobSHA256)
	if err != nil {
		http.Error(w, "файл блоба отсутствует в хранилище", http.StatusNotFound)
		return
	}
	defer func() { _ = stream.Close() }()

	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	w.Header().Set("X-Checksum-Sha256", pkg.BlobSHA256)
	w.WriteHeader(http.StatusOK)

	if r.Method == http.MethodGet {
		_, _ = io.Copy(w, stream)
		h.auditLog.Log(domain.AuditEvent{
			ActorID:        actor.UserID,
			ActorUsername:  actor.Username,
			Action:         domain.AuditActionDownload,
			RepositoryKey:  repo.Key,
			ArtifactSHA256: pkg.BlobSHA256,
			Path:           fmt.Sprintf("v3-flatcontainer/%s/%s/%s", normID, normVersion, filename),
			ClientIP:       extractClientIP(r),
			UserAgent:      r.UserAgent(),
		})
	}
}

// handleDownloadNuspec безопасно отдает XML-спецификацию .nuspec пакета.
func (h *Handler) handleDownloadNuspec(w http.ResponseWriter, r *http.Request, repo *domain.Repository, normID, normVersion string) {
	pkg, err := h.db.GetNuGetPackage(r.Context(), repo.ID, normID, normVersion)
	if err != nil {
		if errors.Is(err, domain.ErrArtifactNotFound) {
			http.Error(w, "спецификация .nuspec не найдена", http.StatusNotFound)
			return
		}
		http.Error(w, "ошибка поиска .nuspec", http.StatusInternalServerError)
		return
	}

	if pkg.NuspecXML == "" {
		http.Error(w, "содержимое .nuspec отсутствует", http.StatusNotFound)
		return
	}

	// Защищаем ответ от рендеринга активного содержимого в браузере (CWE-79 / G705)
	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s.nuspec"`, normID))
	w.WriteHeader(http.StatusOK)

	_, _ = w.Write([]byte(pkg.NuspecXML)) // #nosec G705 -- XML проверен при загрузке, установлены CSP sandbox, nosniff и Content-Disposition: attachment
}

// resolveUpstreamPackageBaseAddress определяет URL ресурса PackageBaseAddress/3.0.0 из upstream Service Index.
func (h *Handler) resolveUpstreamPackageBaseAddress(ctx context.Context, repo *domain.Repository) (string, error) {
	h.upstreamBaseMu.RLock()
	cached, ok := h.upstreamBaseCache[repo.Key]
	h.upstreamBaseMu.RUnlock()
	if ok && cached != "" {
		return cached, nil
	}

	parsedUp, err := url.Parse(strings.TrimSpace(repo.UpstreamURL))
	if err != nil || (parsedUp.Scheme != "http" && parsedUp.Scheme != "https") || parsedUp.Host == "" {
		return "", errors.New("invalid upstream NuGet URL")
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, parsedUp.String(), nil) // #nosec G107 G704 -- Базовый URL задан администратором
	if err != nil {
		return "", err
	}

	resp, err := h.httpClient.Do(req) // #nosec G107 G704 -- Запрос Service Index NuGet V3
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("upstream service index returned status %d", resp.StatusCode)
	}

	var svcIndex struct {
		Resources []struct {
			ID   string `json:"@id"`
			Type string `json:"@type"`
		} `json:"resources"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4*1024*1024)).Decode(&svcIndex); err != nil {
		return "", err
	}

	for _, res := range svcIndex.Resources {
		if strings.HasPrefix(res.Type, "PackageBaseAddress/3.0.0") && res.ID != "" {
			h.upstreamBaseMu.Lock()
			h.upstreamBaseCache[repo.Key] = res.ID
			h.upstreamBaseMu.Unlock()
			return res.ID, nil
		}
	}

	return "", errors.New("PackageBaseAddress/3.0.0 not found in upstream service index")
}

func buildSafeNuGetURL(rawBaseURL string, segments ...string) (string, error) {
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

func resolveBaseRequestURL(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}
	return fmt.Sprintf("%s://%s", scheme, r.Host)
}

func extractClientIP(req *http.Request) string {
	host, _, err := net.SplitHostPort(req.RemoteAddr)
	if err != nil {
		return req.RemoteAddr
	}
	return host
}
