package apt

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/md5" // #nosec G501 -- MD5 обязателен по спецификации формата файлов APT Release и Packages
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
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
	"artifact-registry/internal/modules/ospackages"
	"artifact-registry/internal/security/audit"
	"artifact-registry/internal/security/gpg"
	"artifact-registry/internal/security/rbac"
	"artifact-registry/internal/transport/http/middleware"
	"artifact-registry/pkg/singleflight"

	"github.com/google/uuid"
	"github.com/klauspost/compress/zstd"
	"github.com/ulikunitz/xz"
)

const (
	maxDebUploadSize   = 512 << 20 // Максимальный размер .deb пакета (512 МБ)
	maxControlFileSize = 1 << 20   // Максимальный размер файла control внутри .deb (1 МБ)
	arMagicHeader      = "!<arch>\n"
)

var (
	validDebTokenRegex   = regexp.MustCompile(`^[a-zA-Z0-9.+_-]+$`)
	validAptSegmentRegex = regexp.MustCompile(`^[a-zA-Z0-9.+_~:-]+$`)
)

// Handler реализует протокол репозитория Debian / Ubuntu / Astra Linux (APT) в режимах Hosted и Proxy.
type Handler struct {
	db         *database.PostgresDB
	blobStore  storage.BlobStore
	enforcer   *rbac.Enforcer
	auditLog   *audit.Logger
	gpgSigner  *gpg.Signer
	indexer    *ospackages.DebounceIndexer
	httpClient *http.Client
	sfGroup    *singleflight.Group[string]
}

// NewHandler инициализирует обработчик APT-репозиториев и воркер переиндексации.
func NewHandler(
	db *database.PostgresDB,
	blobStore storage.BlobStore,
	enforcer *rbac.Enforcer,
	auditLog *audit.Logger,
	gpgSigner *gpg.Signer,
) *Handler {
	h := &Handler{
		db:        db,
		blobStore: blobStore,
		enforcer:  enforcer,
		auditLog:  auditLog,
		gpgSigner: gpgSigner,
		httpClient: &http.Client{
			Timeout: 5 * time.Minute,
		},
		sfGroup: singleflight.NewGroup[string](),
	}

	h.indexer = ospackages.NewDebounceIndexer(2*time.Second, h.ReindexRepository)
	return h
}

// Close корректно останавливает фоновый индексатор APT.
func (h *Handler) Close() {
	if h.indexer != nil {
		h.indexer.Close()
	}
}

// FlushIndex синхронно пересобирает метаданные APT для указанного репозитория.
func (h *Handler) FlushIndex(ctx context.Context, repoKey string) error {
	return h.indexer.FlushNow(ctx, repoKey)
}

// ServeHTTP маршрутизирует запросы по префиксу /apt/{repoKey}/...
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	trimmed := strings.TrimPrefix(r.URL.Path, "/apt/")
	slashIdx := strings.IndexByte(trimmed, '/')
	if slashIdx <= 0 {
		http.Error(w, "репозиторий apt не указан в пути", http.StatusNotFound)
		return
	}

	repoKey := trimmed[:slashIdx]
	rest := trimmed[slashIdx+1:]

	repo, err := h.db.GetRepositoryByKey(r.Context(), repoKey)
	if err != nil || repo.Format != "apt" {
		http.Error(w, "apt-репозиторий не найден", http.StatusNotFound)
		return
	}

	// 1. Экспорт публичного GPG-ключа репозитория: GET /apt/{repoKey}/gpg.key
	if rest == "gpg.key" {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "метод не поддерживается", http.StatusMethodNotAllowed)
			return
		}
		h.handleGPGKey(w, r, repo)
		return
	}

	// 2. Загрузка .deb пакета: POST /apt/{repoKey}/api/packages
	if rest == "api/packages" && r.Method == http.MethodPost {
		h.handleUploadDeb(w, r, repo)
		return
	}

	// 3. Скачивание пакета из пула: GET /apt/{repoKey}/pool/...
	if strings.HasPrefix(rest, "pool/") {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "метод не поддерживается", http.StatusMethodNotAllowed)
			return
		}
		cleanPool, ok := validateAptPath(rest)
		if !ok {
			http.Error(w, "некорректный путь в pool", http.StatusBadRequest)
			return
		}
		h.handleDownloadPool(w, r, repo, cleanPool)
		return
	}

	// 4. Метаданные дистрибутивов: GET /apt/{repoKey}/dists/...
	if strings.HasPrefix(rest, "dists/") {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "метод не поддерживается", http.StatusMethodNotAllowed)
			return
		}
		cleanDistPath, ok := validateAptPath(rest)
		if !ok {
			http.Error(w, "некорректный путь в dists", http.StatusBadRequest)
			return
		}
		h.handleDists(w, r, repo, cleanDistPath)
		return
	}

	http.Error(w, "неподдерживаемый эндпоинт APT", http.StatusNotFound)
}

func validateAptPath(raw string) (string, bool) {
	if raw == "" || strings.HasSuffix(raw, "/") {
		return "", false
	}
	parts := strings.Split(raw, "/")
	for _, seg := range parts {
		if seg == "" || seg == "." || seg == ".." || !validAptSegmentRegex.MatchString(seg) {
			return "", false
		}
	}
	return strings.Join(parts, "/"), true
}

// handleGPGKey отдает публичный PGP-ключ для настройки клиентов (`apt` / `signed-by`).
func (h *Handler) handleGPGKey(w http.ResponseWriter, r *http.Request, repo *domain.Repository) {
	actor := middleware.GetActor(r.Context())
	if err := h.enforcer.Authorize(actor, rbac.PermRead, repo); err != nil {
		w.Header().Set("WWW-Authenticate", `Basic realm="Artifact Registry APT"`)
		http.Error(w, err.Error(), http.StatusUnauthorized)
		return
	}

	pubKey := h.gpgSigner.PublicKeyArmored()
	w.Header().Set("Content-Type", "application/pgp-keys; charset=utf-8")
	w.Header().Set("Content-Length", strconv.Itoa(len(pubKey)))
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = w.Write([]byte(pubKey))
	}
}

// debMetadata хранит распарсенные поля файла DEBIAN/control.
type debMetadata struct {
	Package      string
	Version      string
	Architecture string
	RawControl   string
}

// handleUploadDeb принимает .deb файл, разбирает DEBIAN/control, сохраняет в BlobStore и ставит индекс в очередь.
func (h *Handler) handleUploadDeb(w http.ResponseWriter, r *http.Request, repo *domain.Repository) {
	if repo.Type != domain.RepoTypeHosted {
		http.Error(w, "публикация разрешена только в hosted-репозиторий", http.StatusMethodNotAllowed)
		return
	}

	actor := middleware.GetActor(r.Context())
	if err := h.enforcer.Authorize(actor, rbac.PermWrite, repo); err != nil {
		w.Header().Set("WWW-Authenticate", `Basic realm="Artifact Registry APT"`)
		http.Error(w, err.Error(), http.StatusUnauthorized)
		return
	}

	dist := strings.TrimSpace(r.URL.Query().Get("dist"))
	if dist == "" {
		dist = "stable"
	}
	comp := strings.TrimSpace(r.URL.Query().Get("comp"))
	if comp == "" {
		comp = "main"
	}
	if !validDebTokenRegex.MatchString(dist) || !validDebTokenRegex.MatchString(comp) {
		http.Error(w, "некорректные параметры dist или comp", http.StatusBadRequest)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxDebUploadSize)

	var debBytes []byte
	var err error

	contentType := r.Header.Get("Content-Type")
	if strings.HasPrefix(contentType, "multipart/form-data") {
		mr, mrErr := r.MultipartReader()
		if mrErr != nil {
			http.Error(w, "ошибка инициализации multipart-потока", http.StatusBadRequest)
			return
		}
		foundFile := false
		for {
			part, pErr := mr.NextPart()
			if errors.Is(pErr, io.EOF) {
				break
			}
			if pErr != nil {
				http.Error(w, "ошибка чтения multipart-запроса", http.StatusBadRequest)
				return
			}
			if part.FormName() == "file" || part.FileName() != "" {
				debBytes, err = io.ReadAll(part)
				_ = part.Close()
				if err != nil {
					http.Error(w, "ошибка чтения .deb файла", http.StatusBadRequest)
					return
				}
				foundFile = true
				break
			}
			_ = part.Close()
		}
		if !foundFile {
			http.Error(w, "файл .deb не найден в запросе", http.StatusBadRequest)
			return
		}
	} else {
		debBytes, err = io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, "ошибка чтения тела .deb пакета", http.StatusBadRequest)
			return
		}
	}

	if len(debBytes) == 0 {
		http.Error(w, "пустой .deb файл", http.StatusBadRequest)
		return
	}

	meta, err := parseDebControl(debBytes)
	if err != nil {
		http.Error(w, fmt.Sprintf("некорректный пакет .deb: %v", err), http.StatusBadRequest)
		return
	}

	if !validDebTokenRegex.MatchString(meta.Package) || !validDebTokenRegex.MatchString(meta.Version) || !validDebTokenRegex.MatchString(meta.Architecture) {
		http.Error(w, "некорректные метаданные Package, Version или Architecture в DEBIAN/control", http.StatusBadRequest)
		return
	}

	sha256Hex, md5Hex, sizeBytes, err := h.blobStore.Put(r.Context(), bytes.NewReader(debBytes), "")
	if err != nil {
		http.Error(w, "ошибка сохранения .deb в хранилище", http.StatusInternalServerError)
		return
	}

	// Формируем канонический путь пула Debian: pool/{comp}/{prefix}/{package}/{package}_{version}_{arch}.deb
	prefix := strings.ToLower(meta.Package[:1])
	if strings.HasPrefix(strings.ToLower(meta.Package), "lib") && len(meta.Package) >= 4 {
		prefix = strings.ToLower(meta.Package[:4])
	}
	debFilename := fmt.Sprintf("%s_%s_%s.deb", meta.Package, meta.Version, meta.Architecture)
	poolPath := fmt.Sprintf("pool/%s/%s/%s/%s", comp, prefix, meta.Package, debFilename)

	// Формируем полную запись stanza для файла Packages
	var stanzaBuilder strings.Builder
	stanzaBuilder.WriteString(strings.TrimSpace(meta.RawControl))
	stanzaBuilder.WriteString("\n")
	fmt.Fprintf(&stanzaBuilder, "Filename: %s\n", poolPath)
	fmt.Fprintf(&stanzaBuilder, "Size: %d\n", sizeBytes)
	fmt.Fprintf(&stanzaBuilder, "MD5sum: %s\n", md5Hex)
	fmt.Fprintf(&stanzaBuilder, "SHA256: %s\n", sha256Hex)

	pkgRec := &database.APTPackage{
		RepositoryID:  repo.ID,
		Distribution:  dist,
		Component:     comp,
		Architecture:  meta.Architecture,
		PackageName:   meta.Package,
		Version:       meta.Version,
		PoolPath:      poolPath,
		ControlStanza: stanzaBuilder.String(),
		BlobSHA256:    sha256Hex,
		BlobMD5:       md5Hex,
		SizeBytes:     sizeBytes,
	}

	if err := h.db.SaveAPTPackage(r.Context(), pkgRec, repo.IsImmutable); err != nil {
		if errors.Is(err, domain.ErrArtifactAlreadyExists) {
			http.Error(w, fmt.Sprintf("пакет %s (%s) уже существует (репозиторий immutable)", meta.Package, meta.Version), http.StatusConflict)
			return
		}
		http.Error(w, "ошибка сохранения метаданных APT в БД", http.StatusInternalServerError)
		return
	}

	art := &domain.Artifact{
		ID:          uuid.New(),
		SHA256:      sha256Hex,
		MD5:         md5Hex,
		SizeBytes:   sizeBytes,
		StoragePath: sha256Hex,
	}
	_ = h.db.LinkArtifactToRepository(r.Context(), repo.ID, poolPath, art)

	h.auditLog.Log(domain.AuditEvent{
		ActorID:        actor.UserID,
		ActorUsername:  actor.Username,
		Action:         domain.AuditActionUpload,
		RepositoryKey:  repo.Key,
		ArtifactSHA256: sha256Hex,
		Path:           poolPath,
		ClientIP:       extractClientIP(r),
		UserAgent:      r.UserAgent(),
	})

	// Ставим пересборку индексов Packages / Release / InRelease в debounce-очередь
	h.indexer.Schedule(repo.Key)

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_, _ = w.Write([]byte(`{"status":"accepted","reindex":"scheduled"}`))
}

// parseDebControl читает ar-архив .deb, находит control.tar.{gz,xz,zst} и извлекает файл control.
func parseDebControl(debData []byte) (*debMetadata, error) {
	if len(debData) < len(arMagicHeader) || string(debData[:len(arMagicHeader)]) != arMagicHeader {
		return nil, errors.New("неверная сигнатура ar-архива .deb")
	}

	offset := len(arMagicHeader)
	for offset+60 <= len(debData) {
		header := debData[offset : offset+60]
		offset += 60

		memberName := strings.TrimSpace(strings.TrimRight(string(header[0:16]), "/ "))
		sizeStr := strings.TrimSpace(string(header[48:58]))
		memberSize, err := strconv.Atoi(sizeStr)
		if err != nil || memberSize < 0 || offset+memberSize > len(debData) {
			return nil, errors.New("поврежден заголовок члена ar-архива")
		}

		memberBytes := debData[offset : offset+memberSize]
		offset += memberSize
		// В формате ar данные выравниваются по 2-байтовой границе
		if memberSize%2 != 0 && offset < len(debData) {
			offset++
		}

		if strings.HasPrefix(memberName, "control.tar") {
			return extractControlFromTar(memberName, memberBytes)
		}
	}

	return nil, errors.New("внутри .deb не найден архив control.tar")
}

func extractControlFromTar(archiveName string, compressed []byte) (*debMetadata, error) {
	var tarStream io.Reader
	var closer io.Closer

	switch {
	case strings.HasSuffix(archiveName, ".gz"):
		gzr, err := gzip.NewReader(bytes.NewReader(compressed))
		if err != nil {
			return nil, fmt.Errorf("ошибка распаковки gzip control.tar.gz: %w", err)
		}
		tarStream = gzr
		closer = gzr
	case strings.HasSuffix(archiveName, ".xz"):
		xzr, err := xz.NewReader(bytes.NewReader(compressed))
		if err != nil {
			return nil, fmt.Errorf("ошибка распаковки xz control.tar.xz: %w", err)
		}
		tarStream = xzr
	case strings.HasSuffix(archiveName, ".zst"):
		zr, err := zstd.NewReader(bytes.NewReader(compressed))
		if err != nil {
			return nil, fmt.Errorf("ошибка распаковки zstd control.tar.zst: %w", err)
		}
		tarStream = zr
		defer zr.Close()
	case archiveName == "control.tar":
		tarStream = bytes.NewReader(compressed)
	default:
		return nil, fmt.Errorf("неподдерживаемый формат сжатия control-архива: %s", archiveName)
	}

	if closer != nil {
		defer func() { _ = closer.Close() }()
	}

	tr := tar.NewReader(tarStream)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("ошибка чтения tar control: %w", err)
		}

		cleanName := path.Clean(strings.TrimPrefix(hdr.Name, "./"))
		if strings.Contains(cleanName, "..") || strings.HasPrefix(cleanName, "/") {
			continue
		}

		if cleanName == "control" && hdr.Typeflag == tar.TypeReg {
			ctrlBytes, readErr := io.ReadAll(io.LimitReader(tr, maxControlFileSize))
			if readErr != nil {
				return nil, fmt.Errorf("ошибка чтения файла control: %w", readErr)
			}

			rawCtrl := string(ctrlBytes)
			meta := &debMetadata{RawControl: rawCtrl}
			for _, line := range strings.Split(rawCtrl, "\n") {
				switch {
				case strings.HasPrefix(line, "Package:"):
					meta.Package = strings.TrimSpace(strings.TrimPrefix(line, "Package:"))
				case strings.HasPrefix(line, "Version:"):
					meta.Version = strings.TrimSpace(strings.TrimPrefix(line, "Version:"))
				case strings.HasPrefix(line, "Architecture:"):
					meta.Architecture = strings.TrimSpace(strings.TrimPrefix(line, "Architecture:"))
				}
			}

			if meta.Package == "" || meta.Version == "" || meta.Architecture == "" {
				return nil, errors.New("в файле control отсутствуют обязательные поля Package, Version или Architecture")
			}
			return meta, nil
		}
	}

	return nil, errors.New("файл control не найден внутри control.tar")
}

// ReindexRepository пересобирает Packages, Packages.gz, Release, Release.gpg и InRelease для APT-репозитория.
func (h *Handler) ReindexRepository(ctx context.Context, repoKey string) error {
	repo, err := h.db.GetRepositoryByKey(ctx, repoKey)
	if err != nil {
		return err
	}

	pkgs, err := h.db.ListAPTPackages(ctx, repo.ID)
	if err != nil {
		return err
	}

	// Группируем пакеты по ключу "dist|comp|arch"
	type bucketKey struct {
		dist string
		comp string
		arch string
	}
	buckets := make(map[bucketKey][]database.APTPackage)
	distComponents := make(map[string]map[string]bool)
	distArchitectures := make(map[string]map[string]bool)

	for _, p := range pkgs {
		bk := bucketKey{dist: p.Distribution, comp: p.Component, arch: p.Architecture}
		buckets[bk] = append(buckets[bk], p)

		if distComponents[p.Distribution] == nil {
			distComponents[p.Distribution] = make(map[string]bool)
		}
		distComponents[p.Distribution][p.Component] = true

		if distArchitectures[p.Distribution] == nil {
			distArchitectures[p.Distribution] = make(map[string]bool)
		}
		distArchitectures[p.Distribution][p.Architecture] = true
	}

	nowRFC1123 := time.Now().UTC().Format(time.RFC1123Z)

	for bk, items := range buckets {
		var pkgPlainBuf bytes.Buffer
		for i, item := range items {
			if i > 0 {
				pkgPlainBuf.WriteString("\n")
			}
			pkgPlainBuf.WriteString(strings.TrimSpace(item.ControlStanza))
			pkgPlainBuf.WriteString("\n")
		}
		plainBytes := pkgPlainBuf.Bytes()

		var gzBuf bytes.Buffer
		gzw := gzip.NewWriter(&gzBuf)
		_, _ = gzw.Write(plainBytes)
		_ = gzw.Close()
		gzBytes := gzBuf.Bytes()

		// Вычисляем контрольные суммы для файла Release
		plainMD5 := md5.Sum(plainBytes) // #nosec G401 -- Требование формата APT Release
		plainSHA256 := sha256.Sum256(plainBytes)
		gzMD5 := md5.Sum(gzBytes) // #nosec G401 -- Требование формата APT Release
		gzSHA256 := sha256.Sum256(gzBytes)

		var comps []string
		for c := range distComponents[bk.dist] {
			comps = append(comps, c)
		}
		var archs []string
		for a := range distArchitectures[bk.dist] {
			archs = append(archs, a)
		}

		relPlainPath := fmt.Sprintf("%s/binary-%s/Packages", bk.comp, bk.arch)
		relGzPath := fmt.Sprintf("%s/binary-%s/Packages.gz", bk.comp, bk.arch)

		var relBuf bytes.Buffer
		fmt.Fprintf(&relBuf, "Origin: Artifact Registry (%s)\n", repo.Key)
		fmt.Fprintf(&relBuf, "Label: %s\n", repo.Key)
		fmt.Fprintf(&relBuf, "Suite: %s\n", bk.dist)
		fmt.Fprintf(&relBuf, "Codename: %s\n", bk.dist)
		fmt.Fprintf(&relBuf, "Date: %s\n", nowRFC1123)
		fmt.Fprintf(&relBuf, "Architectures: %s\n", strings.Join(archs, " "))
		fmt.Fprintf(&relBuf, "Components: %s\n", strings.Join(comps, " "))
		relBuf.WriteString("MD5Sum:\n")
		fmt.Fprintf(&relBuf, " %s %d %s\n", hex.EncodeToString(plainMD5[:]), len(plainBytes), relPlainPath)
		fmt.Fprintf(&relBuf, " %s %d %s\n", hex.EncodeToString(gzMD5[:]), len(gzBytes), relGzPath)
		relBuf.WriteString("SHA256:\n")
		fmt.Fprintf(&relBuf, " %s %d %s\n", hex.EncodeToString(plainSHA256[:]), len(plainBytes), relPlainPath)
		fmt.Fprintf(&relBuf, " %s %d %s\n", hex.EncodeToString(gzSHA256[:]), len(gzBytes), relGzPath)

		releaseBytes := relBuf.Bytes()
		releaseGPG, err := h.gpgSigner.DetachSignArmored(releaseBytes)
		if err != nil {
			return fmt.Errorf("detach sign Release: %w", err)
		}
		inRelease, err := h.gpgSigner.ClearSign(releaseBytes)
		if err != nil {
			return fmt.Errorf("clearsign InRelease: %w", err)
		}

		indexRec := &database.APTReleaseIndex{
			RepositoryID:    repo.ID,
			Distribution:    bk.dist,
			Component:       bk.comp,
			Architecture:    bk.arch,
			PackagesPlain:   plainBytes,
			PackagesGz:      gzBytes,
			ReleasePlain:    releaseBytes,
			ReleaseGPG:      releaseGPG,
			InReleaseSigned: inRelease,
		}
		if err := h.db.SaveAPTReleaseIndex(ctx, indexRec); err != nil {
			return err
		}
	}

	return nil
}

// handleDists обслуживает /dists/{dist}/Release, InRelease, Release.gpg и {comp}/binary-{arch}/Packages(.gz).
func (h *Handler) handleDists(w http.ResponseWriter, r *http.Request, repo *domain.Repository, cleanPath string) {
	actor := middleware.GetActor(r.Context())
	if err := h.enforcer.Authorize(actor, rbac.PermRead, repo); err != nil {
		w.Header().Set("WWW-Authenticate", `Basic realm="Artifact Registry APT"`)
		http.Error(w, err.Error(), http.StatusUnauthorized)
		return
	}

	if repo.Type == domain.RepoTypeProxy {
		h.proxyUpstreamFile(w, r, repo, cleanPath)
		return
	}

	// Разбор пути dists/{dist}/...
	parts := strings.Split(cleanPath, "/")
	if len(parts) < 3 {
		http.Error(w, "некорректный путь в dists", http.StatusNotFound)
		return
	}
	dist := parts[1]

	// Файлы уровня дистрибутива: Release, InRelease, Release.gpg
	if len(parts) == 3 {
		idx, err := h.db.GetAPTReleaseByDist(r.Context(), repo.ID, dist)
		if err != nil {
			http.Error(w, "индекс дистрибутива не найден", http.StatusNotFound)
			return
		}

		switch parts[2] {
		case "Release":
			writeBinaryResponse(w, r, "text/plain; charset=utf-8", idx.ReleasePlain)
		case "Release.gpg":
			writeBinaryResponse(w, r, "application/pgp-signature", idx.ReleaseGPG)
		case "InRelease":
			writeBinaryResponse(w, r, "text/plain; charset=utf-8", idx.InReleaseSigned)
		default:
			http.Error(w, "файл дистрибутива не найден", http.StatusNotFound)
		}
		return
	}

	// Файлы уровня архитектуры: dists/{dist}/{comp}/binary-{arch}/Packages(.gz)
	if len(parts) == 5 && strings.HasPrefix(parts[3], "binary-") {
		comp := parts[2]
		arch := strings.TrimPrefix(parts[3], "binary-")
		idx, err := h.db.GetAPTReleaseIndex(r.Context(), repo.ID, dist, comp, arch)
		if err != nil {
			http.Error(w, "индекс пакетов не найден", http.StatusNotFound)
			return
		}

		switch parts[4] {
		case "Packages":
			writeBinaryResponse(w, r, "text/plain; charset=utf-8", idx.PackagesPlain)
		case "Packages.gz":
			writeBinaryResponse(w, r, "application/gzip", idx.PackagesGz)
		default:
			http.Error(w, "файл Packages не найден", http.StatusNotFound)
		}
		return
	}

	http.Error(w, "ресурс dists не найден", http.StatusNotFound)
}

// handleDownloadPool отдает .deb пакет из локального хранилища или проксирует из upstream APT.
func (h *Handler) handleDownloadPool(w http.ResponseWriter, r *http.Request, repo *domain.Repository, poolPath string) {
	actor := middleware.GetActor(r.Context())
	if err := h.enforcer.Authorize(actor, rbac.PermRead, repo); err != nil {
		w.Header().Set("WWW-Authenticate", `Basic realm="Artifact Registry APT"`)
		http.Error(w, err.Error(), http.StatusUnauthorized)
		return
	}

	if repo.Type == domain.RepoTypeProxy {
		h.proxyAndCacheDeb(w, r, repo, actor, poolPath)
		return
	}

	pkg, err := h.db.GetAPTPackageByPoolPath(r.Context(), repo.ID, poolPath)
	if err != nil {
		if errors.Is(err, domain.ErrArtifactNotFound) {
			http.Error(w, "пакет .deb не найден", http.StatusNotFound)
			return
		}
		http.Error(w, "ошибка поиска пакета .deb", http.StatusInternalServerError)
		return
	}

	stream, size, err := h.blobStore.Get(r.Context(), pkg.BlobSHA256)
	if err != nil {
		http.Error(w, "файл блоба отсутствует в хранилище", http.StatusNotFound)
		return
	}
	defer func() { _ = stream.Close() }()

	w.Header().Set("Content-Type", "application/vnd.debian.binary-package")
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
			Path:           poolPath,
			ClientIP:       extractClientIP(r),
			UserAgent:      r.UserAgent(),
		})
	}
}

func (h *Handler) proxyUpstreamFile(w http.ResponseWriter, r *http.Request, repo *domain.Repository, cleanPath string) {
	targetURL, err := buildSafeAptURL(repo.UpstreamURL, strings.Split(cleanPath, "/")...)
	if err != nil {
		http.Error(w, "некорректный upstream URL", http.StatusBadGateway)
		return
	}

	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, targetURL, nil) // #nosec G107 G704 -- Базовый URL задан администратором, путь прошел валидацию
	if err != nil {
		http.Error(w, "ошибка формирования upstream-запроса", http.StatusInternalServerError)
		return
	}

	resp, err := h.httpClient.Do(req) // #nosec G107 G704 -- Запрос метаданных из upstream APT
	if err != nil {
		http.Error(w, "upstream APT-репозиторий недоступен", http.StatusBadGateway)
		return
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusNotFound {
		http.Error(w, "ресурс не найден в upstream", http.StatusNotFound)
		return
	}
	if resp.StatusCode != http.StatusOK {
		http.Error(w, fmt.Sprintf("upstream вернул статус %d", resp.StatusCode), http.StatusBadGateway)
		return
	}

	ct := resp.Header.Get("Content-Type")
	if ct == "" {
		ct = "application/octet-stream"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = io.Copy(w, io.LimitReader(resp.Body, 64*1024*1024))
	}
}

func (h *Handler) proxyAndCacheDeb(w http.ResponseWriter, r *http.Request, repo *domain.Repository, actor *domain.Actor, poolPath string) {
	art, err := h.db.GetArtifactByPath(r.Context(), repo.ID, poolPath)
	if err != nil {
		sfKey := fmt.Sprintf("apt-deb:%s:%s", repo.Key, poolPath)
		_, sfErr := h.sfGroup.Do(sfKey, func() (string, error) {
			if existing, _ := h.db.GetArtifactByPath(r.Context(), repo.ID, poolPath); existing != nil {
				return existing.SHA256, nil
			}

			targetURL, uErr := buildSafeAptURL(repo.UpstreamURL, strings.Split(poolPath, "/")...)
			if uErr != nil {
				return "", uErr
			}

			upReq, reqErr := http.NewRequestWithContext(r.Context(), http.MethodGet, targetURL, nil) // #nosec G107 G704 -- URL провалидирован
			if reqErr != nil {
				return "", reqErr
			}

			upResp, doErr := h.httpClient.Do(upReq) // #nosec G107 G704 -- Скачивание .deb из upstream APT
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

			newArt := &domain.Artifact{
				ID:          uuid.New(),
				SHA256:      sha256Hex,
				MD5:         md5Hex,
				SizeBytes:   sizeBytes,
				StoragePath: sha256Hex,
			}
			if linkErr := h.db.LinkArtifactToRepository(r.Context(), repo.ID, poolPath, newArt); linkErr != nil {
				return "", linkErr
			}

			return sha256Hex, nil
		})

		if sfErr != nil {
			if errors.Is(sfErr, domain.ErrArtifactNotFound) {
				http.Error(w, "пакет .deb не найден в upstream", http.StatusNotFound)
				return
			}
			http.Error(w, fmt.Sprintf("ошибка кэширования .deb из upstream: %v", sfErr), http.StatusBadGateway)
			return
		}

		art, err = h.db.GetArtifactByPath(r.Context(), repo.ID, poolPath)
	}

	if err != nil {
		http.Error(w, "пакет .deb не найден", http.StatusNotFound)
		return
	}

	stream, size, err := h.blobStore.Get(r.Context(), art.SHA256)
	if err != nil {
		http.Error(w, "файл блоба отсутствует в хранилище", http.StatusNotFound)
		return
	}
	defer func() { _ = stream.Close() }()

	w.Header().Set("Content-Type", "application/vnd.debian.binary-package")
	w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	w.Header().Set("X-Checksum-Sha256", art.SHA256)
	w.WriteHeader(http.StatusOK)

	if r.Method == http.MethodGet {
		_, _ = io.Copy(w, stream)
		h.auditLog.Log(domain.AuditEvent{
			ActorID:        actor.UserID,
			ActorUsername:  actor.Username,
			Action:         domain.AuditActionDownload,
			RepositoryKey:  repo.Key,
			ArtifactSHA256: art.SHA256,
			Path:           poolPath,
			ClientIP:       extractClientIP(r),
			UserAgent:      r.UserAgent(),
		})
	}
}

func writeBinaryResponse(w http.ResponseWriter, r *http.Request, contentType string, data []byte) {
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = w.Write(data) // #nosec G705 -- Метаданные APT (Release/Packages/GPG) сгенерированы на сервере и подписаны OpenPGP
	}
}

func buildSafeAptURL(rawBaseURL string, segments ...string) (string, error) {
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

// Заглушка использования encoding/binary для будущих бинарных проверок.
var _ = binary.BigEndian
