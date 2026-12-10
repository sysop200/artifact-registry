package oci

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"

	"artifact-registry/internal/blobstore"
	"artifact-registry/internal/database"
	"artifact-registry/internal/repository"

	"golang.org/x/sync/singleflight"
)

const (
	kvCategoryUploads     = "oci_uploads"
	kvCategoryReferrers   = "oci_referrers"
	maxOCIBlobUploadBytes = int64(4) << 30 // 4 GiB max per blob upload
)

type uploadSession struct {
	UploadID  string `json:"upload_id"`
	ImageName string `json:"image_name"`
	Offset    int64  `json:"offset"`
}

type referrerRecord struct {
	MediaType    string            `json:"mediaType"`
	ArtifactType string            `json:"artifactType,omitempty"`
	Digest       string            `json:"digest"`
	Size         int64             `json:"size"`
	Annotations  map[string]string `json:"annotations,omitempty"`
}

// Handler реализует единый Docker Registry HTTP API v2 + OCI Distribution Specification v1.1.
// Если pinnedRepo != "", все запросы маршрутизируются напрямую в этот репозиторий (выделенный порт);
// если pinnedRepo == "", первый сегмент <name> определяет имя oci-репозитория (Path-routing).
type Handler struct {
	rt          *repository.PluginRuntime
	db          *database.DB
	pinnedRepo  string
	sf          singleflight.Group
	uploadMu    sync.Mutex
	uploadLocks map[string]*sync.Mutex
}

func NewHandler(rt *repository.PluginRuntime, db *database.DB, pinnedRepo string) *Handler {
	return &Handler{
		rt:          rt,
		db:          db,
		pinnedRepo:  pinnedRepo,
		uploadLocks: make(map[string]*sync.Mutex),
	}
}

func (h *Handler) lockUpload(uploadID string) func() {
	h.uploadMu.Lock()
	if h.uploadLocks == nil {
		h.uploadLocks = make(map[string]*sync.Mutex)
	}
	m, ok := h.uploadLocks[uploadID]
	if !ok {
		m = &sync.Mutex{}
		h.uploadLocks[uploadID] = m
	}
	h.uploadMu.Unlock()
	m.Lock()
	return m.Unlock
}

func (h *Handler) releaseUploadLock(uploadID string) {
	h.uploadMu.Lock()
	delete(h.uploadLocks, uploadID)
	h.uploadMu.Unlock()
}

func writeOCIError(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Docker-Distribution-Api-Version", "registry/2.0")
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"errors": []map[string]string{
			{"code": code, "message": message},
		},
	})
}

func (h *Handler) splitRepoAndImage(fullName string) (repoName, imageName string) {
	fullName = strings.Trim(fullName, "/")
	if h.pinnedRepo != "" {
		return h.pinnedRepo, fullName
	}
	repoName, imageName, ok := strings.Cut(fullName, "/")
	if !ok {
		return repoName, ""
	}
	return repoName, imageName
}

// ServeHTTP обрабатывает все запросы /v2 и /v2/*.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Docker-Distribution-Api-Version", "registry/2.0")

	p := r.URL.Path
	if p == "/v2/token" {
		h.HandleToken(w, r)
		return
	}

	// 1. Базовая проверка версии: GET /v2/
	if p == "/v2" || p == "/v2/" {
		auth, err := h.authenticateRequest(r.Context(), r)
		if err != nil || auth == nil {
			var pinned *repository.Repository
			if h.pinnedRepo != "" {
				pinned, _ = h.rt.Manager.Get(h.pinnedRepo)
			}
			h.writeAuthChallenge(w, r, pinned, "")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("{}"))
		return
	}

	if !strings.HasPrefix(p, "/v2/") {
		http.NotFound(w, r)
		return
	}
	tail := strings.TrimPrefix(p, "/v2/")

	// 2. Каталог: GET /v2/_catalog
	if tail == "_catalog" && r.Method == http.MethodGet {
		h.handleCatalog(w, r)
		return
	}

	// 3. Разбор OCI маршрута: <name>/(manifests|blobs|tags|referrers)/...
	fullName, section, sub, ok := parseOCIPath(tail)
	if !ok || fullName == "" {
		writeOCIError(w, http.StatusNotFound, "NAME_UNKNOWN", "unsupported OCI registry route")
		return
	}

	repoName, imageName := h.splitRepoAndImage(fullName)
	if repoName == "" || imageName == "" {
		writeOCIError(w, http.StatusBadRequest, "NAME_INVALID", "для Path-routing требуется формат <repo-name>/<image-name>")
		return
	}

	repo, err := h.rt.Manager.Get(repoName)
	if err != nil || repo.Format != FormatName {
		writeOCIError(w, http.StatusNotFound, "NAME_UNKNOWN", "OCI-репозиторий не найден: "+repoName)
		return
	}

	// Определяем требуемое действие OCI (pull / push / delete)
	ociAction := "pull"
	switch r.Method {
	case http.MethodPost, http.MethodPut, http.MethodPatch:
		ociAction = "push"
	case http.MethodDelete:
		ociAction = "delete"
	}

	auth, err := h.authenticateRequest(r.Context(), r)
	if err != nil || !auth.hasRepoAccess(repoName, fullName, ociAction) {
		scope := fmt.Sprintf("repository:%s:%s", fullName, ociAction)
		if ociAction == "push" {
			scope = fmt.Sprintf("repository:%s:pull,push", fullName)
		}
		h.writeAuthChallenge(w, r, repo, scope)
		return
	}

	if !repo.Online {
		writeOCIError(w, http.StatusServiceUnavailable, "UNAVAILABLE", "repository is offline")
		return
	}
	if (ociAction == "push" || ociAction == "delete") && h.db.Freeze.IsFrozen() {
		writeOCIError(w, http.StatusServiceUnavailable, "DENIED", "system is in read-only (frozen) mode")
		return
	}

	switch section {
	case "blobs":
		if sub == "uploads" || sub == "uploads/" || strings.HasPrefix(sub, "uploads/") {
			if repo.Type != repository.TypeHosted {
				writeOCIError(w, http.StatusMethodNotAllowed, "UNSUPPORTED", "push is not supported for proxy repository")
				return
			}
			uploadID := strings.Trim(strings.TrimPrefix(sub, "uploads"), "/")
			h.handleBlobUploads(w, r, repo, fullName, imageName, uploadID, auth.Username)
			return
		}
		h.handleBlobs(w, r, repo, imageName, sub)

	case "manifests":
		h.handleManifests(w, r, repo, fullName, imageName, sub, auth.Username)

	case "tags":
		if sub == "list" && r.Method == http.MethodGet {
			h.handleTagsList(w, r, repo, fullName, imageName)
			return
		}
		writeOCIError(w, http.StatusNotFound, "UNSUPPORTED", "unknown tags endpoint")

	case "referrers":
		if r.Method == http.MethodGet {
			h.handleReferrers(w, r, repo, imageName, sub)
			return
		}
		writeOCIError(w, http.StatusMethodNotAllowed, "UNSUPPORTED", "method not allowed")
	}
}

func parseOCIPath(tail string) (fullName, section, sub string, ok bool) {
	markers := []string{"/blobs/", "/manifests/", "/tags/", "/referrers/"}
	bestIdx := -1
	bestMarker := ""
	for _, m := range markers {
		if idx := strings.LastIndex(tail, m); idx > bestIdx {
			bestIdx = idx
			bestMarker = m
		}
	}
	if bestIdx <= 0 {
		return "", "", "", false
	}
	fullName = tail[:bestIdx]
	section = strings.Trim(bestMarker, "/")
	sub = tail[bestIdx+len(bestMarker):]
	return fullName, section, sub, true
}

// --- Blob Uploads (Chunked / Monolithic / Cross-Repo Mount) ---

func (h *Handler) handleBlobUploads(w http.ResponseWriter, r *http.Request, repo *repository.Repository, fullName, imageName, uploadID, username string) {
	bs, err := h.rt.BlobMgr.GetByID(repo.BlobStoreID)
	if err != nil {
		writeOCIError(w, http.StatusInternalServerError, "UNKNOWN", err.Error())
		return
	}
	uploader, ok := bs.(blobstore.ChunkedUploader)
	if !ok {
		writeOCIError(w, http.StatusInternalServerError, "UNSUPPORTED", "blobstore does not support chunked uploads")
		return
	}

	switch r.Method {
	case http.MethodPost:
		// 1. Cross-repo blob mount: POST /v2/<name>/blobs/uploads/?mount=<digest>&from=<other>
		if mountDigest := strings.TrimSpace(r.URL.Query().Get("mount")); mountDigest != "" {
			if fromName := strings.TrimSpace(r.URL.Query().Get("from")); fromName != "" {
				fromRepoName, _ := h.splitRepoAndImage(fromName)
				if fromRepo, err := h.rt.Manager.Get(fromRepoName); err == nil && fromRepo.BlobStoreID == repo.BlobStoreID {
					if srcAB, err := h.rt.Content.FindAssetBySHA256(r.Context(), fromRepo.ID, mountDigest); err == nil {
						if bid, ok := repository.ParseBlobRef(srcAB.Blob.BlobRef); ok {
							info := &blobstore.BlobInfo{
								BlobID:    bid,
								Size:      srcAB.Blob.BlobSize,
								Checksums: srcAB.Blob.Checksums,
							}
							blobPath := fmt.Sprintf("v2/%s/blobs/%s", imageName, mountDigest)
							if _, linkErr := h.rt.Content.LinkExistingBlob(r.Context(), repo, repository.PutAssetRequest{
								Path:        blobPath,
								Kind:        "oci_blob",
								ContentType: "application/octet-stream",
								Attributes:  map[string]any{"oci.image": imageName, "oci.digest": mountDigest},
								CreatedBy:   username,
							}, info); linkErr == nil {
								w.Header().Set("Location", fmt.Sprintf("/v2/%s/blobs/%s", fullName, mountDigest))
								w.Header().Set("Docker-Content-Digest", mountDigest)
								w.WriteHeader(http.StatusCreated)
								return
							}
						}
					}
				}
			}
		}

		// 2. Монолитная загрузка одним POST ?digest=sha256:...
		if digest := strings.TrimSpace(r.URL.Query().Get("digest")); digest != "" {
			uid, err := uploader.InitUpload(r.Context())
			if err != nil {
				if errors.Is(err, blobstore.ErrQuotaExceeded) {
					writeOCIError(w, http.StatusInsufficientStorage, "DENIED", err.Error())
					return
				}
				writeOCIError(w, http.StatusInternalServerError, "UNKNOWN", err.Error())
				return
			}
			limitedBody := http.MaxBytesReader(w, r.Body, maxOCIBlobUploadBytes)
			if _, err := uploader.AppendUpload(r.Context(), uid, 0, limitedBody); err != nil {
				_ = uploader.AbortUpload(r.Context(), uid)
				var maxErr *http.MaxBytesError
				if errors.As(err, &maxErr) {
					writeOCIError(w, http.StatusRequestEntityTooLarge, "SIZE_INVALID", "blob exceeds maximum upload size")
					return
				}
				if errors.Is(err, blobstore.ErrQuotaExceeded) {
					writeOCIError(w, http.StatusInsufficientStorage, "DENIED", err.Error())
					return
				}
				writeOCIError(w, http.StatusInternalServerError, "UNKNOWN", err.Error())
				return
			}
			h.finishBlobUpload(w, r, repo, uploader, fullName, imageName, uid, digest, username)
			return
		}

		// 3. Инициализация chunked upload
		uid, err := uploader.InitUpload(r.Context())
		if err != nil {
			if errors.Is(err, blobstore.ErrQuotaExceeded) {
				writeOCIError(w, http.StatusInsufficientStorage, "DENIED", err.Error())
				return
			}
			writeOCIError(w, http.StatusInternalServerError, "UNKNOWN", err.Error())
			return
		}
		sessRaw, _ := json.Marshal(uploadSession{UploadID: uid, ImageName: imageName, Offset: 0})
		if kvErr := h.rt.Manager.SetKV(r.Context(), repo.ID, kvCategoryUploads, uid, string(sessRaw)); kvErr != nil {
			_ = uploader.AbortUpload(r.Context(), uid)
			writeOCIError(w, http.StatusInternalServerError, "UNKNOWN", kvErr.Error())
			return
		}

		w.Header().Set("Location", fmt.Sprintf("/v2/%s/blobs/uploads/%s", fullName, uid))
		w.Header().Set("Docker-Upload-UUID", uid)
		w.Header().Set("Range", "0-0")
		w.WriteHeader(http.StatusAccepted)

	case http.MethodGet:
		raw, found, err := h.rt.Manager.GetKV(r.Context(), repo.ID, kvCategoryUploads, uploadID)
		if err != nil || !found {
			writeOCIError(w, http.StatusNotFound, "BLOB_UPLOAD_UNKNOWN", "upload session not found")
			return
		}
		var sess uploadSession
		_ = json.Unmarshal([]byte(raw), &sess)
		w.Header().Set("Docker-Upload-UUID", uploadID)
		if sess.Offset > 0 {
			w.Header().Set("Range", fmt.Sprintf("0-%d", sess.Offset-1))
		} else {
			w.Header().Set("Range", "0-0")
		}
		w.WriteHeader(http.StatusNoContent)

	case http.MethodPatch:
		unlock := h.lockUpload(uploadID)
		defer unlock()

		raw, found, err := h.rt.Manager.GetKV(r.Context(), repo.ID, kvCategoryUploads, uploadID)
		if err != nil || !found {
			writeOCIError(w, http.StatusNotFound, "BLOB_UPLOAD_UNKNOWN", "upload session not found")
			return
		}
		var sess uploadSession
		_ = json.Unmarshal([]byte(raw), &sess)

		expectedOffset := sess.Offset
		if cr := strings.TrimSpace(r.Header.Get("Content-Range")); cr != "" {
			if startStr, _, ok := strings.Cut(cr, "-"); ok {
				if parsed, err := strconv.ParseInt(startStr, 10, 64); err == nil {
					expectedOffset = parsed
				}
			}
		}
		if expectedOffset >= maxOCIBlobUploadBytes {
			writeOCIError(w, http.StatusRequestEntityTooLarge, "SIZE_INVALID", "blob exceeds maximum upload size")
			return
		}

		limitedBody := http.MaxBytesReader(w, r.Body, maxOCIBlobUploadBytes-expectedOffset)
		newSize, err := uploader.AppendUpload(r.Context(), uploadID, expectedOffset, limitedBody)
		if err != nil {
			if errors.Is(err, blobstore.ErrInvalidOffset) {
				writeOCIError(w, http.StatusRequestedRangeNotSatisfiable, "BLOB_UPLOAD_INVALID", err.Error())
				return
			}
			var maxErr *http.MaxBytesError
			if errors.As(err, &maxErr) {
				writeOCIError(w, http.StatusRequestEntityTooLarge, "SIZE_INVALID", "blob exceeds maximum upload size")
				return
			}
			if errors.Is(err, blobstore.ErrQuotaExceeded) {
				writeOCIError(w, http.StatusInsufficientStorage, "DENIED", err.Error())
				return
			}
			writeOCIError(w, http.StatusInternalServerError, "UNKNOWN", err.Error())
			return
		}
		sess.Offset = newSize
		sessRaw, _ := json.Marshal(sess)
		if kvErr := h.rt.Manager.SetKV(r.Context(), repo.ID, kvCategoryUploads, uploadID, string(sessRaw)); kvErr != nil {
			writeOCIError(w, http.StatusInternalServerError, "UNKNOWN", kvErr.Error())
			return
		}

		w.Header().Set("Location", fmt.Sprintf("/v2/%s/blobs/uploads/%s", fullName, uploadID))
		w.Header().Set("Docker-Upload-UUID", uploadID)
		if newSize > 0 {
			w.Header().Set("Range", fmt.Sprintf("0-%d", newSize-1))
		} else {
			w.Header().Set("Range", "0-0")
		}
		w.WriteHeader(http.StatusAccepted)

	case http.MethodPut:
		digest := strings.TrimSpace(r.URL.Query().Get("digest"))
		if digest == "" {
			writeOCIError(w, http.StatusBadRequest, "DIGEST_INVALID", "query parameter digest is required")
			return
		}
		unlock := h.lockUpload(uploadID)
		defer func() {
			unlock()
			h.releaseUploadLock(uploadID)
		}()

		raw, found, err := h.rt.Manager.GetKV(r.Context(), repo.ID, kvCategoryUploads, uploadID)
		if err != nil || !found {
			writeOCIError(w, http.StatusNotFound, "BLOB_UPLOAD_UNKNOWN", "upload session not found")
			return
		}
		var sess uploadSession
		_ = json.Unmarshal([]byte(raw), &sess)

		// Дописываем финальный кусок тела PUT (если передан) и проверяем ошибку
		if r.Body != nil {
			remLimit := maxOCIBlobUploadBytes - sess.Offset
			if remLimit < 0 {
				remLimit = 0
			}
			newSize, appErr := uploader.AppendUpload(r.Context(), uploadID, sess.Offset, http.MaxBytesReader(w, r.Body, remLimit))
			if appErr != nil {
				if errors.Is(appErr, blobstore.ErrInvalidOffset) {
					writeOCIError(w, http.StatusRequestedRangeNotSatisfiable, "BLOB_UPLOAD_INVALID", appErr.Error())
					return
				}
				var maxErr *http.MaxBytesError
				if errors.As(appErr, &maxErr) {
					writeOCIError(w, http.StatusRequestEntityTooLarge, "SIZE_INVALID", "blob exceeds maximum upload size")
					return
				}
				if errors.Is(appErr, blobstore.ErrQuotaExceeded) {
					writeOCIError(w, http.StatusInsufficientStorage, "DENIED", appErr.Error())
					return
				}
				writeOCIError(w, http.StatusInternalServerError, "UNKNOWN", appErr.Error())
				return
			}
			sess.Offset = newSize
			sessRaw, _ := json.Marshal(sess)
			_ = h.rt.Manager.SetKV(r.Context(), repo.ID, kvCategoryUploads, uploadID, string(sessRaw))
		}
		h.finishBlobUpload(w, r, repo, uploader, fullName, imageName, uploadID, digest, username)

	case http.MethodDelete:
		unlock := h.lockUpload(uploadID)
		defer func() {
			unlock()
			h.releaseUploadLock(uploadID)
		}()
		_ = uploader.AbortUpload(r.Context(), uploadID)
		_ = h.rt.Manager.DeleteKV(r.Context(), repo.ID, kvCategoryUploads, uploadID)
		w.WriteHeader(http.StatusNoContent)

	default:
		writeOCIError(w, http.StatusMethodNotAllowed, "UNSUPPORTED", "method not allowed")
	}
}

func (h *Handler) finishBlobUpload(
	w http.ResponseWriter,
	r *http.Request,
	repo *repository.Repository,
	uploader blobstore.ChunkedUploader,
	fullName, imageName, uploadID, digest, username string,
) {
	expectedHex := strings.ToLower(strings.TrimPrefix(digest, "sha256:"))
	blobPath := fmt.Sprintf("v2/%s/blobs/%s", imageName, digest)
	info, err := uploader.CompleteUpload(r.Context(), uploadID, expectedHex, blobstore.BlobHeaders{
		BlobName:       blobPath,
		ContentType:    "application/octet-stream",
		RepositoryName: repo.Name,
		CreatedBy:      username,
	})
	_ = h.rt.Manager.DeleteKV(r.Context(), repo.ID, kvCategoryUploads, uploadID)
	if err != nil {
		if errors.Is(err, blobstore.ErrDigestMismatch) {
			writeOCIError(w, http.StatusBadRequest, "DIGEST_INVALID", err.Error())
			return
		}
		if errors.Is(err, blobstore.ErrQuotaExceeded) {
			writeOCIError(w, http.StatusInsufficientStorage, "DENIED", err.Error())
			return
		}
		writeOCIError(w, http.StatusInternalServerError, "UNKNOWN", err.Error())
		return
	}

	if _, err := h.rt.Content.LinkExistingBlob(r.Context(), repo, repository.PutAssetRequest{
		Path:        blobPath,
		Kind:        "oci_blob",
		ContentType: "application/octet-stream",
		Attributes: map[string]any{
			"oci.image":  imageName,
			"oci.digest": digest,
		},
		CreatedBy: username,
	}, info); err != nil {
		if bs, bsErr := h.rt.BlobMgr.GetByID(repo.BlobStoreID); bsErr == nil {
			_ = bs.HardDelete(r.Context(), info.BlobID)
		}
		if errors.Is(err, repository.ErrQuotaExceeded) {
			writeOCIError(w, http.StatusInsufficientStorage, "DENIED", err.Error())
			return
		}
		if errors.Is(err, repository.ErrAssetAlreadyExists) {
			writeOCIError(w, http.StatusConflict, "BLOB_UPLOAD_INVALID", err.Error())
			return
		}
		writeOCIError(w, http.StatusInternalServerError, "UNKNOWN", err.Error())
		return
	}

	w.Header().Set("Location", fmt.Sprintf("/v2/%s/blobs/%s", fullName, digest))
	w.Header().Set("Docker-Content-Digest", digest)
	w.WriteHeader(http.StatusCreated)
}

// --- Blobs GET / HEAD / DELETE ---

func (h *Handler) handleBlobs(w http.ResponseWriter, r *http.Request, repo *repository.Repository, imageName, digest string) {
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		if repo.Type == repository.TypeProxy {
			h.handleProxyBlob(w, r, repo, imageName, digest)
			return
		}
		blobPath := fmt.Sprintf("v2/%s/blobs/%s", imageName, digest)
		ab, err := h.rt.Content.GetAssetByPath(r.Context(), repo.ID, blobPath)
		if err != nil {
			// Фоллбек на поиск блоба по SHA-256 внутри того же репозитория
			ab, err = h.rt.Content.FindAssetBySHA256(r.Context(), repo.ID, digest)
		}
		if err != nil {
			writeOCIError(w, http.StatusNotFound, "BLOB_UNKNOWN", "blob unknown")
			return
		}
		h.serveBlobAsset(w, r, ab, digest)

	case http.MethodDelete:
		if repo.Type != repository.TypeHosted {
			writeOCIError(w, http.StatusMethodNotAllowed, "UNSUPPORTED", "delete not supported for proxy")
			return
		}
		blobPath := fmt.Sprintf("v2/%s/blobs/%s", imageName, digest)
		if err := h.rt.Content.DeleteAsset(r.Context(), repo, blobPath); err != nil {
			writeOCIError(w, http.StatusNotFound, "BLOB_UNKNOWN", "blob unknown")
			return
		}
		w.WriteHeader(http.StatusAccepted)

	default:
		writeOCIError(w, http.StatusMethodNotAllowed, "UNSUPPORTED", "method not allowed")
	}
}

func (h *Handler) serveBlobAsset(w http.ResponseWriter, r *http.Request, ab *repository.AssetWithBlob, digest string) {
	if digest == "" && ab.Blob.Checksums.SHA256 != "" {
		digest = "sha256:" + ab.Blob.Checksums.SHA256
	}
	w.Header().Set("Docker-Content-Digest", digest)
	repository.ServeAsset(w, r, h.rt, ab, repository.ServeOptions{})
}

// --- Manifests GET / HEAD / PUT / DELETE ---

type ociManifestProbe struct {
	SchemaVersion int    `json:"schemaVersion"`
	MediaType     string `json:"mediaType"`
	ArtifactType  string `json:"artifactType"`
	Config        *struct {
		MediaType string `json:"mediaType"`
		Digest    string `json:"digest"`
		Size      int64  `json:"size"`
	} `json:"config"`
	Subject *struct {
		MediaType string `json:"mediaType"`
		Digest    string `json:"digest"`
		Size      int64  `json:"size"`
	} `json:"subject"`
	Annotations map[string]string `json:"annotations"`
}

func (h *Handler) handleManifests(w http.ResponseWriter, r *http.Request, repo *repository.Repository, fullName, imageName, ref, username string) {
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		if repo.Type == repository.TypeProxy {
			h.handleProxyManifest(w, r, repo, imageName, ref)
			return
		}
		mPath := fmt.Sprintf("v2/%s/manifests/%s", imageName, ref)
		ab, err := h.rt.Content.GetAssetByPath(r.Context(), repo.ID, mPath)
		if err != nil {
			writeOCIError(w, http.StatusNotFound, "MANIFEST_UNKNOWN", "manifest unknown")
			return
		}
		h.serveManifestAsset(w, r, ab)

	case http.MethodPut:
		if repo.Type != repository.TypeHosted {
			writeOCIError(w, http.StatusMethodNotAllowed, "UNSUPPORTED", "push not supported for proxy")
			return
		}
		raw, err := io.ReadAll(io.LimitReader(r.Body, 16<<20))
		if err != nil {
			writeOCIError(w, http.StatusBadRequest, "MANIFEST_INVALID", err.Error())
			return
		}
		var probe ociManifestProbe
		if err := json.Unmarshal(raw, &probe); err != nil {
			writeOCIError(w, http.StatusBadRequest, "MANIFEST_INVALID", "invalid manifest JSON: "+err.Error())
			return
		}

		mediaType := strings.TrimSpace(r.Header.Get("Content-Type"))
		if mediaType == "" || mediaType == "application/octet-stream" {
			mediaType = probe.MediaType
		}
		if mediaType == "" {
			mediaType = "application/vnd.oci.image.manifest.v1+json"
		}
		artifactType := probe.ArtifactType
		if artifactType == "" && probe.Config != nil {
			artifactType = probe.Config.MediaType
		}

		sum := sha256.Sum256(raw)
		digest := "sha256:" + hex.EncodeToString(sum[:])

		// Если reference является digest — сверяем совпадение
		if strings.HasPrefix(ref, "sha256:") && !strings.EqualFold(ref, digest) {
			writeOCIError(w, http.StatusBadRequest, "DIGEST_INVALID", "provided digest does not match manifest content")
			return
		}

		attrs := map[string]any{
			"oci.image":         imageName,
			"oci.digest":        digest,
			"oci.media_type":    mediaType,
			"oci.artifact_type": artifactType,
		}
		if !strings.HasPrefix(ref, "sha256:") {
			attrs["oci.tag"] = ref
		}

		// 1. Сохраняем манифест по digest
		digestPath := fmt.Sprintf("v2/%s/manifests/%s", imageName, digest)
		if _, err := h.rt.Content.PutAsset(r.Context(), repo, repository.PutAssetRequest{
			Path:        digestPath,
			Kind:        "oci_manifest",
			ContentType: mediaType,
			Body:        bytes.NewReader(raw),
			Component: &repository.ComponentCoord{
				Namespace: imageName,
				Name:      imageName,
				Version:   ref,
				Kind:      "oci",
				Attributes: map[string]any{
					"digest":        digest,
					"media_type":    mediaType,
					"artifact_type": artifactType,
				},
			},
			Attributes:    attrs,
			CreatedBy:     username,
			SkipMIMECheck: true,
		}); err != nil {
			repository.WriteDomainHTTPError(w, err)
			return
		}

		// 2. Если передан тег — сохраняем также по тегу
		if !strings.HasPrefix(ref, "sha256:") {
			tagPath := fmt.Sprintf("v2/%s/manifests/%s", imageName, ref)
			if _, err := h.rt.Content.PutAsset(r.Context(), repo, repository.PutAssetRequest{
				Path:        tagPath,
				Kind:        "oci_tag",
				ContentType: mediaType,
				Body:        bytes.NewReader(raw),
				Component: &repository.ComponentCoord{
					Namespace: imageName,
					Name:      imageName,
					Version:   ref,
					Kind:      "oci",
					Attributes: map[string]any{
						"digest":        digest,
						"media_type":    mediaType,
						"artifact_type": artifactType,
					},
				},
				Attributes:    attrs,
				CreatedBy:     username,
				SkipMIMECheck: true,
			}); err != nil {
				repository.WriteDomainHTTPError(w, err)
				return
			}
		}

		// 3. OCI 1.1 Referrers API (если задан subject.digest — например Cosign/SBOM/Helm provenance)
		if probe.Subject != nil && probe.Subject.Digest != "" {
			rec := referrerRecord{
				MediaType:    mediaType,
				ArtifactType: artifactType,
				Digest:       digest,
				Size:         int64(len(raw)),
				Annotations:  probe.Annotations,
			}
			recRaw, _ := json.Marshal(rec)
			refKey := fmt.Sprintf("%s|%s|%s", imageName, probe.Subject.Digest, digest)
			_ = h.rt.Manager.SetKV(r.Context(), repo.ID, kvCategoryReferrers, refKey, string(recRaw))
			w.Header().Set("OCI-Subject", probe.Subject.Digest)
		}

		w.Header().Set("Location", fmt.Sprintf("/v2/%s/manifests/%s", fullName, digest))
		w.Header().Set("Docker-Content-Digest", digest)
		w.WriteHeader(http.StatusCreated)

	case http.MethodDelete:
		if repo.Type != repository.TypeHosted {
			writeOCIError(w, http.StatusMethodNotAllowed, "UNSUPPORTED", "delete not supported for proxy")
			return
		}
		mPath := fmt.Sprintf("v2/%s/manifests/%s", imageName, ref)
		if err := h.rt.Content.DeleteAsset(r.Context(), repo, mPath); err != nil {
			writeOCIError(w, http.StatusNotFound, "MANIFEST_UNKNOWN", "manifest unknown")
			return
		}
		w.WriteHeader(http.StatusAccepted)

	default:
		writeOCIError(w, http.StatusMethodNotAllowed, "UNSUPPORTED", "method not allowed")
	}
}

func (h *Handler) serveManifestAsset(w http.ResponseWriter, r *http.Request, ab *repository.AssetWithBlob) {
	digest, _ := ab.Asset.Attributes["oci.digest"].(string)
	if digest == "" && ab.Blob.Checksums.SHA256 != "" {
		digest = "sha256:" + ab.Blob.Checksums.SHA256
	}
	w.Header().Set("Docker-Content-Digest", digest)
	repository.ServeAsset(w, r, h.rt, ab, repository.ServeOptions{})
}

// --- Tags, Catalog & Referrers ---

func (h *Handler) handleTagsList(w http.ResponseWriter, r *http.Request, repo *repository.Repository, fullName, imageName string) {
	prefix := fmt.Sprintf("v2/%s/manifests/", imageName)
	assets, err := h.rt.Content.ListAssetsByRepo(r.Context(), repo.ID, "", prefix)
	if err != nil {
		writeOCIError(w, http.StatusInternalServerError, "UNKNOWN", err.Error())
		return
	}
	tagSet := make(map[string]struct{})
	for _, a := range assets {
		seg := strings.TrimPrefix(a.Asset.Path, prefix)
		if seg != "" && !strings.HasPrefix(seg, "sha256:") && !strings.Contains(seg, "/") {
			tagSet[seg] = struct{}{}
		}
	}
	tags := make([]string, 0, len(tagSet))
	for t := range tagSet {
		tags = append(tags, t)
	}
	sort.Strings(tags)

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"name": fullName,
		"tags": tags,
	})
}

func (h *Handler) handleCatalog(w http.ResponseWriter, r *http.Request) {
	auth, err := h.authenticateRequest(r.Context(), r)
	if err != nil || auth == nil {
		h.writeAuthChallenge(w, r, nil, "registry:catalog:*")
		return
	}

	var repos []repository.Repository
	if h.pinnedRepo != "" {
		if repo, err := h.rt.Manager.Get(h.pinnedRepo); err == nil {
			repos = []repository.Repository{*repo}
		}
	} else {
		for _, repo := range h.rt.Manager.List() {
			if repo.Format == FormatName {
				repos = append(repos, repo)
			}
		}
	}

	imgSet := make(map[string]struct{})
	for _, repo := range repos {
		if auth.Principal != nil && !auth.Principal.HasPermission(fmt.Sprintf("ar:repository-view:oci:%s:read", repo.Name)) {
			continue
		}
		comps, _ := h.rt.Content.ListComponents(r.Context(), repo.ID, 200, 0)
		for _, c := range comps {
			if h.pinnedRepo != "" {
				imgSet[c.Name] = struct{}{}
			} else {
				imgSet[repo.Name+"/"+c.Name] = struct{}{}
			}
		}
	}
	list := make([]string, 0, len(imgSet))
	for name := range imgSet {
		list = append(list, name)
	}
	sort.Strings(list)

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"repositories": list,
	})
}

func (h *Handler) handleReferrers(w http.ResponseWriter, r *http.Request, repo *repository.Repository, imageName, subjectDigest string) {
	filterType := strings.TrimSpace(r.URL.Query().Get("artifactType"))
	entries, err := h.rt.Manager.ListKV(r.Context(), repo.ID, kvCategoryReferrers)
	if err != nil {
		writeOCIError(w, http.StatusInternalServerError, "UNKNOWN", err.Error())
		return
	}
	prefix := fmt.Sprintf("%s|%s|", imageName, subjectDigest)
	manifests := make([]referrerRecord, 0)
	for _, kv := range entries {
		if !strings.HasPrefix(kv.Key, prefix) {
			continue
		}
		var rec referrerRecord
		if err := json.Unmarshal([]byte(kv.Value), &rec); err != nil {
			continue
		}
		if filterType != "" && rec.ArtifactType != filterType {
			continue
		}
		manifests = append(manifests, rec)
	}

	w.Header().Set("Content-Type", "application/vnd.oci.image.index.v1+json")
	if filterType != "" {
		w.Header().Set("OCI-Filters-Applied", "artifactType")
	}
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"schemaVersion": 2,
		"mediaType":     "application/vnd.oci.image.index.v1+json",
		"manifests":     manifests,
	})
}
