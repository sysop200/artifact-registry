package docker

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"artifact-registry/internal/domain"
	"artifact-registry/internal/infrastructure/database"
	"artifact-registry/internal/infrastructure/storage"
	"artifact-registry/internal/security/audit"
	"artifact-registry/internal/security/rbac"
	"artifact-registry/internal/transport/http/middleware"

	"github.com/google/uuid"
)

var (
	validDigestRegex = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)
	validUUIDRegex   = regexp.MustCompile(`^[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$`)
)

// Handler реализует OCI / Docker Registry V2 API (Hosted и Proxy режимы).
type Handler struct {
	db         *database.PostgresDB
	blobStore  storage.BlobStore
	engine     *domain.RepositoryEngine
	enforcer   *rbac.Enforcer
	auditLog   *audit.Logger
	uploadRoot *os.Root
	proxy      *UpstreamProxy
}

// NewHandler инициализирует обработчик OCI-реестра и изолированную директорию временных загрузок.
func NewHandler(
	db *database.PostgresDB,
	blobStore storage.BlobStore,
	engine *domain.RepositoryEngine,
	enforcer *rbac.Enforcer,
	auditLog *audit.Logger,
	uploadDir string,
) (*Handler, error) {
	cleanDir := filepath.Clean(uploadDir)
	if err := os.MkdirAll(cleanDir, 0750); err != nil {
		return nil, fmt.Errorf("create oci upload directory: %w", err)
	}
	root, err := os.OpenRoot(cleanDir)
	if err != nil {
		return nil, fmt.Errorf("open oci upload root: %w", err)
	}

	return &Handler{
		db:         db,
		blobStore:  blobStore,
		engine:     engine,
		enforcer:   enforcer,
		auditLog:   auditLog,
		uploadRoot: root,
		proxy:      NewUpstreamProxy(db, blobStore),
	}, nil
}

// Close закрывает файловый дескриптор директории загрузок.
func (h *Handler) Close() error {
	if h.uploadRoot != nil {
		return h.uploadRoot.Close()
	}
	return nil
}

// ServeHTTP маршрутизирует все запросы по префиксу /v2/.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Docker-Distribution-API-Version", "registry/2.0")

	// Проверка базового эндпоинта GET /v2/ (Handshake клиента)
	if r.URL.Path == "/v2/" || r.URL.Path == "/v2" {
		h.handleBaseCheck(w, r)
		return
	}

	// Разбор пути вида: /v2/{repoKey}/{imageName}/(blobs|manifests)/...
	trimmed := strings.TrimPrefix(r.URL.Path, "/v2/")
	slashIdx := strings.IndexByte(trimmed, '/')
	if slashIdx <= 0 {
		writeOCIError(w, http.StatusNotFound, "NAME_UNKNOWN", "репозиторий не указан в пути")
		return
	}

	repoKey := trimmed[:slashIdx]
	rest := trimmed[slashIdx+1:]

	repo, err := h.db.GetRepositoryByKey(r.Context(), repoKey)
	if err != nil || repo.Format != "docker" {
		writeOCIError(w, http.StatusNotFound, "NAME_UNKNOWN", "docker-репозиторий не найден")
		return
	}

	if idx := strings.LastIndex(rest, "/blobs/uploads"); idx > 0 {
		imageName := rest[:idx]
		uploadTail := strings.TrimPrefix(rest[idx+len("/blobs/uploads"):], "/")
		h.handleBlobUploads(w, r, repo, imageName, uploadTail)
		return
	}

	if idx := strings.LastIndex(rest, "/blobs/"); idx > 0 {
		imageName := rest[:idx]
		digest := rest[idx+len("/blobs/"):]
		h.handleBlobs(w, r, repo, imageName, digest)
		return
	}

	if idx := strings.LastIndex(rest, "/manifests/"); idx > 0 {
		imageName := rest[:idx]
		reference := rest[idx+len("/manifests/"):]
		h.handleManifests(w, r, repo, imageName, reference)
		return
	}

	writeOCIError(w, http.StatusNotFound, "UNSUPPORTED", "неподдерживаемый эндпоинт OCI API")
}

func (h *Handler) handleBaseCheck(w http.ResponseWriter, r *http.Request) {
	actor := middleware.GetActor(r.Context())
	if err := h.enforcer.Authorize(actor, rbac.PermRead, nil); err != nil {
		w.Header().Set("WWW-Authenticate", `Basic realm="Artifact Registry OCI"`)
		writeOCIError(w, http.StatusUnauthorized, "UNAUTHORIZED", "требуется аутентификация")
		return
	}
	w.WriteHeader(http.StatusOK)
}

func (h *Handler) handleBlobUploads(w http.ResponseWriter, r *http.Request, repo *domain.Repository, imageName, uploadUUID string) {
	if repo.Type != domain.RepoTypeHosted {
		writeOCIError(w, http.StatusMethodNotAllowed, "UNSUPPORTED", "прямая загрузка в proxy/group репозиторий запрещена")
		return
	}

	actor := middleware.GetActor(r.Context())
	if err := h.enforcer.Authorize(actor, rbac.PermWrite, repo); err != nil {
		w.Header().Set("WWW-Authenticate", `Basic realm="Artifact Registry OCI"`)
		writeOCIError(w, http.StatusUnauthorized, "UNAUTHORIZED", err.Error())
		return
	}

	switch r.Method {
	case http.MethodPost:
		id := uuid.NewString()
		f, err := h.uploadRoot.OpenFile(id, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0640)
		if err != nil {
			writeOCIError(w, http.StatusInternalServerError, "UNKNOWN", "ошибка инициализации сессии загрузки")
			return
		}
		_ = f.Close()

		location := fmt.Sprintf("/v2/%s/%s/blobs/uploads/%s", repo.Key, imageName, id)
		w.Header().Set("Location", location)
		w.Header().Set("Range", "0-0")
		w.Header().Set("Docker-Upload-UUID", id)
		w.WriteHeader(http.StatusAccepted)

	case http.MethodPatch:
		if !validUUIDRegex.MatchString(uploadUUID) {
			writeOCIError(w, http.StatusBadRequest, "BLOB_UPLOAD_INVALID", "некорректный идентификатор загрузки")
			return
		}

		f, err := h.uploadRoot.OpenFile(uploadUUID, os.O_WRONLY|os.O_APPEND, 0640)
		if err != nil {
			writeOCIError(w, http.StatusNotFound, "BLOB_UPLOAD_UNKNOWN", "сессия загрузки не найдена")
			return
		}
		defer func() { _ = f.Close() }()

		if _, err := io.Copy(f, r.Body); err != nil {
			writeOCIError(w, http.StatusInternalServerError, "BLOB_UPLOAD_INVALID", "ошибка записи чанка слоя")
			return
		}

		stat, err := f.Stat()
		if err != nil {
			writeOCIError(w, http.StatusInternalServerError, "UNKNOWN", "ошибка чтения размера файла загрузки")
			return
		}

		endOffset := int64(0)
		if stat.Size() > 0 {
			endOffset = stat.Size() - 1
		}

		location := fmt.Sprintf("/v2/%s/%s/blobs/uploads/%s", repo.Key, imageName, uploadUUID)
		w.Header().Set("Location", location)
		w.Header().Set("Range", fmt.Sprintf("0-%d", endOffset))
		w.Header().Set("Docker-Upload-UUID", uploadUUID)
		w.WriteHeader(http.StatusAccepted)

	case http.MethodPut:
		if !validUUIDRegex.MatchString(uploadUUID) {
			writeOCIError(w, http.StatusBadRequest, "BLOB_UPLOAD_INVALID", "некорректный идентификатор загрузки")
			return
		}

		digest := r.URL.Query().Get("digest")
		if !validDigestRegex.MatchString(digest) {
			writeOCIError(w, http.StatusBadRequest, "DIGEST_INVALID", "некорректный формат sha256 дайджеста")
			return
		}
		expectedSHA256 := strings.TrimPrefix(digest, "sha256:")

		if r.Body != nil {
			fAppend, err := h.uploadRoot.OpenFile(uploadUUID, os.O_WRONLY|os.O_APPEND, 0640)
			if err != nil {
				writeOCIError(w, http.StatusNotFound, "BLOB_UPLOAD_UNKNOWN", "сессия загрузки не найдена")
				return
			}
			_, copyErr := io.Copy(fAppend, r.Body)
			_ = fAppend.Close()
			if copyErr != nil {
				writeOCIError(w, http.StatusInternalServerError, "BLOB_UPLOAD_INVALID", "ошибка чтения финального блока")
				return
			}
		}

		fRead, err := h.uploadRoot.Open(uploadUUID)
		if err != nil {
			writeOCIError(w, http.StatusNotFound, "BLOB_UPLOAD_UNKNOWN", "файл сессии загрузки не найден")
			return
		}
		defer func() {
			_ = fRead.Close()
			_ = h.uploadRoot.Remove(uploadUUID)
		}()

		sha256Hex, md5Hex, sizeBytes, err := h.blobStore.Put(r.Context(), fRead, expectedSHA256)
		if err != nil {
			if errors.Is(err, storage.ErrHashMismatch) {
				writeOCIError(w, http.StatusBadRequest, "DIGEST_INVALID", "контрольная сумма загруженного слоя не совпадает с digest")
				return
			}
			writeOCIError(w, http.StatusInternalServerError, "UNKNOWN", "ошибка сохранения слоя в хранилище")
			return
		}

		art := &domain.Artifact{
			ID:          uuid.New(),
			SHA256:      sha256Hex,
			MD5:         md5Hex,
			SizeBytes:   sizeBytes,
			StoragePath: sha256Hex,
		}
		blobLogicalPath := fmt.Sprintf("blobs/sha256:%s", sha256Hex)
		_ = h.db.LinkArtifactToRepository(r.Context(), repo.ID, blobLogicalPath, art)

		h.auditLog.Log(domain.AuditEvent{
			ActorID:        actor.UserID,
			ActorUsername:  actor.Username,
			Action:         domain.AuditActionUpload,
			RepositoryKey:  repo.Key,
			ArtifactSHA256: sha256Hex,
			Path:           fmt.Sprintf("%s/blobs/%s", imageName, digest),
			ClientIP:       extractClientIP(r),
			UserAgent:      r.UserAgent(),
		})

		location := fmt.Sprintf("/v2/%s/%s/blobs/%s", repo.Key, imageName, digest)
		w.Header().Set("Location", location)
		w.Header().Set("Docker-Content-Digest", digest)
		w.WriteHeader(http.StatusCreated)

	case http.MethodDelete:
		if validUUIDRegex.MatchString(uploadUUID) {
			_ = h.uploadRoot.Remove(uploadUUID)
		}
		w.WriteHeader(http.StatusNoContent)

	default:
		writeOCIError(w, http.StatusMethodNotAllowed, "UNSUPPORTED", "метод не поддерживается")
	}
}

func (h *Handler) handleBlobs(w http.ResponseWriter, r *http.Request, repo *domain.Repository, imageName, digest string) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeOCIError(w, http.StatusMethodNotAllowed, "UNSUPPORTED", "метод не поддерживается")
		return
	}

	actor := middleware.GetActor(r.Context())
	if err := h.enforcer.Authorize(actor, rbac.PermRead, repo); err != nil {
		w.Header().Set("WWW-Authenticate", `Basic realm="Artifact Registry OCI"`)
		writeOCIError(w, http.StatusUnauthorized, "UNAUTHORIZED", err.Error())
		return
	}

	if !validDigestRegex.MatchString(digest) {
		writeOCIError(w, http.StatusBadRequest, "DIGEST_INVALID", "некорректный формат digest")
		return
	}
	sha256Hex := strings.TrimPrefix(digest, "sha256:")

	// Если репозиторий работает в режиме Proxy — при отсутствии слоя скачиваем и кэшируем из upstream
	if repo.Type == domain.RepoTypeProxy {
		if err := h.proxy.FetchBlob(r.Context(), repo, imageName, digest); err != nil {
			if errors.Is(err, storage.ErrBlobNotFound) {
				writeOCIError(w, http.StatusNotFound, "BLOB_UNKNOWN", "слой образа не найден в upstream")
				return
			}
			writeOCIError(w, http.StatusBadGateway, "UNKNOWN", fmt.Sprintf("ошибка проксирования слоя: %v", err))
			return
		}
	}

	stream, size, err := h.blobStore.Get(r.Context(), sha256Hex)
	if err != nil {
		if errors.Is(err, storage.ErrBlobNotFound) {
			writeOCIError(w, http.StatusNotFound, "BLOB_UNKNOWN", "слой образа не найден")
			return
		}
		writeOCIError(w, http.StatusInternalServerError, "UNKNOWN", "ошибка чтения слоя")
		return
	}
	defer func() { _ = stream.Close() }()

	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	w.Header().Set("Docker-Content-Digest", digest)
	w.WriteHeader(http.StatusOK)

	if r.Method == http.MethodGet {
		_, _ = io.Copy(w, stream)
		h.auditLog.Log(domain.AuditEvent{
			ActorID:        actor.UserID,
			ActorUsername:  actor.Username,
			Action:         domain.AuditActionDownload,
			RepositoryKey:  repo.Key,
			ArtifactSHA256: sha256Hex,
			Path:           fmt.Sprintf("%s/blobs/%s", imageName, digest),
			ClientIP:       extractClientIP(r),
			UserAgent:      r.UserAgent(),
		})
	}
}

func (h *Handler) handleManifests(w http.ResponseWriter, r *http.Request, repo *domain.Repository, imageName, reference string) {
	actor := middleware.GetActor(r.Context())

	switch r.Method {
	case http.MethodPut:
		if repo.Type != domain.RepoTypeHosted {
			writeOCIError(w, http.StatusMethodNotAllowed, "UNSUPPORTED", "прямая загрузка манифеста в proxy/group репозиторий запрещена")
			return
		}

		if err := h.enforcer.Authorize(actor, rbac.PermWrite, repo); err != nil {
			w.Header().Set("WWW-Authenticate", `Basic realm="Artifact Registry OCI"`)
			writeOCIError(w, http.StatusUnauthorized, "UNAUTHORIZED", err.Error())
			return
		}

		mediaType := r.Header.Get("Content-Type")
		if mediaType == "" {
			mediaType = "application/vnd.oci.image.manifest.v1+json"
		}

		limitedReader := io.LimitReader(r.Body, 4*1024*1024)
		sha256Hex, md5Hex, sizeBytes, err := h.blobStore.Put(r.Context(), limitedReader, "")
		if err != nil {
			writeOCIError(w, http.StatusInternalServerError, "MANIFEST_INVALID", "ошибка сохранения манифеста")
			return
		}

		digest := "sha256:" + sha256Hex
		manifestRecord := &database.OCIManifest{
			RepositoryID: repo.ID,
			ImageName:    imageName,
			Reference:    reference,
			Digest:       digest,
			MediaType:    mediaType,
			SizeBytes:    sizeBytes,
			BlobSHA256:   sha256Hex,
		}

		if err := h.db.SaveOCIManifest(r.Context(), manifestRecord, repo.IsImmutable); err != nil {
			if errors.Is(err, domain.ErrArtifactAlreadyExists) {
				writeOCIError(w, http.StatusConflict, "DENIED", "перезапись тега запрещена политикой immutability")
				return
			}
			writeOCIError(w, http.StatusInternalServerError, "UNKNOWN", "ошибка регистрации манифеста в БД")
			return
		}

		art := &domain.Artifact{
			ID:          uuid.New(),
			SHA256:      sha256Hex,
			MD5:         md5Hex,
			SizeBytes:   sizeBytes,
			StoragePath: sha256Hex,
		}
		_ = h.db.LinkArtifactToRepository(r.Context(), repo.ID, fmt.Sprintf("manifests/%s/%s", imageName, reference), art)

		h.auditLog.Log(domain.AuditEvent{
			ActorID:        actor.UserID,
			ActorUsername:  actor.Username,
			Action:         domain.AuditActionUpload,
			RepositoryKey:  repo.Key,
			ArtifactSHA256: sha256Hex,
			Path:           fmt.Sprintf("%s:%s", imageName, reference),
			ClientIP:       extractClientIP(r),
			UserAgent:      r.UserAgent(),
		})

		location := fmt.Sprintf("/v2/%s/%s/manifests/%s", repo.Key, imageName, digest)
		w.Header().Set("Location", location)
		w.Header().Set("Docker-Content-Digest", digest)
		w.WriteHeader(http.StatusCreated)

	case http.MethodGet, http.MethodHead:
		if err := h.enforcer.Authorize(actor, rbac.PermRead, repo); err != nil {
			w.Header().Set("WWW-Authenticate", `Basic realm="Artifact Registry OCI"`)
			writeOCIError(w, http.StatusUnauthorized, "UNAUTHORIZED", err.Error())
			return
		}

		var manifest *database.OCIManifest
		var err error

		if repo.Type == domain.RepoTypeProxy {
			manifest, err = h.proxy.FetchManifest(r.Context(), repo, imageName, reference, r.Header.Values("Accept"))
		} else {
			manifest, err = h.db.GetOCIManifest(r.Context(), repo.ID, imageName, reference)
		}

		if err != nil {
			if errors.Is(err, domain.ErrArtifactNotFound) {
				writeOCIError(w, http.StatusNotFound, "MANIFEST_UNKNOWN", "манифест образа не найден")
				return
			}
			writeOCIError(w, http.StatusBadGateway, "UNKNOWN", fmt.Sprintf("ошибка получения манифеста: %v", err))
			return
		}

		stream, size, err := h.blobStore.Get(r.Context(), manifest.BlobSHA256)
		if err != nil {
			writeOCIError(w, http.StatusNotFound, "MANIFEST_UNKNOWN", "тело манифеста отсутствует в хранилище")
			return
		}
		defer func() { _ = stream.Close() }()

		w.Header().Set("Content-Type", manifest.MediaType)
		w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
		w.Header().Set("Docker-Content-Digest", manifest.Digest)
		w.WriteHeader(http.StatusOK)

		if r.Method == http.MethodGet {
			_, _ = io.Copy(w, stream)
			h.auditLog.Log(domain.AuditEvent{
				ActorID:        actor.UserID,
				ActorUsername:  actor.Username,
				Action:         domain.AuditActionDownload,
				RepositoryKey:  repo.Key,
				ArtifactSHA256: manifest.BlobSHA256,
				Path:           fmt.Sprintf("%s:%s", imageName, reference),
				ClientIP:       extractClientIP(r),
				UserAgent:      r.UserAgent(),
			})
		}

	default:
		writeOCIError(w, http.StatusMethodNotAllowed, "UNSUPPORTED", "метод не поддерживается")
	}
}

type ociErrorResponse struct {
	Errors []ociErrorItem `json:"errors"`
}

type ociErrorItem struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func writeOCIError(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(ociErrorResponse{
		Errors: []ociErrorItem{{Code: code, Message: message}},
	})
}

func extractClientIP(req *http.Request) string {
	host, _, err := net.SplitHostPort(req.RemoteAddr)
	if err != nil {
		return req.RemoteAddr
	}
	return host
}
