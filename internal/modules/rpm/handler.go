package rpm

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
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
)

const (
	maxRPMUploadSize  = 512 << 20 // Максимальный размер .rpm пакета (512 МБ)
	rpmLeadMagic      = 0xedabeedb
	rpmHeaderMagic    = 0x8eade801
	rpmTagName        = 1000
	rpmTagVersion     = 1001
	rpmTagRelease     = 1002
	rpmTagEpoch       = 1003
	rpmTagSummary     = 1004
	rpmTagDescription = 1005
	rpmTagArch        = 1022
	rpmTypeInt32      = 4
	rpmTypeString     = 6
	rpmTypeI18NString = 9
)

var (
	validRPMTokenRegex    = regexp.MustCompile(`^[a-zA-Z0-9.+_-]+$`)
	validRPMFilenameRegex = regexp.MustCompile(`^[a-zA-Z0-9.+_-]+\.rpm$`)
	validRepodataFile     = regexp.MustCompile(`^[a-zA-Z0-9._-]+\.(xml|xml\.gz|xml\.zst|xml\.zck|xml\.xz|xml\.bz2|asc|sqlite\.xz|sqlite\.bz2|sqlite\.zst)$`)
)

// Handler реализует протокол RPM / YUM / DNF Repository (Hosted и Proxy режимы).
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

// NewHandler инициализирует обработчик RPM-репозиториев и воркер переиндексации.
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
			Transport: &http.Transport{
				MaxIdleConnsPerHost: 16,
				IdleConnTimeout:     30 * time.Second,
			},
		},
		sfGroup: singleflight.NewGroup[string](),
	}

	h.indexer = ospackages.NewDebounceIndexer(2*time.Second, h.ReindexRepository)
	return h
}

// Close корректно останавливает фоновый индексатор RPM.
func (h *Handler) Close() {
	if h.indexer != nil {
		h.indexer.Close()
	}
}

// FlushIndex синхронно пересобирает метаданные repodata/ для указанного репозитория.
func (h *Handler) FlushIndex(ctx context.Context, repoKey string) error {
	return h.indexer.FlushNow(ctx, repoKey)
}

// ServeHTTP маршрутизирует запросы по префиксу /rpm/{repoKey}/...
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	trimmed := strings.TrimPrefix(r.URL.Path, "/rpm/")
	slashIdx := strings.IndexByte(trimmed, '/')
	if slashIdx <= 0 {
		http.Error(w, "репозиторий rpm не указан в пути", http.StatusNotFound)
		return
	}

	repoKey := trimmed[:slashIdx]
	rest := trimmed[slashIdx+1:]

	repo, err := h.db.GetRepositoryByKey(r.Context(), repoKey)
	if err != nil || repo.Format != "rpm" {
		http.Error(w, "rpm-репозиторий не найден", http.StatusNotFound)
		return
	}

	// 1. Экспорт публичного GPG-ключа: GET /rpm/{repoKey}/gpg.key
	if rest == "gpg.key" {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "метод не поддерживается", http.StatusMethodNotAllowed)
			return
		}
		h.handleGPGKey(w, r, repo)
		return
	}

	// 2. Загрузка .rpm пакета: POST /rpm/{repoKey}/api/packages
	if rest == "api/packages" && r.Method == http.MethodPost {
		h.handleUploadRPM(w, r, repo)
		return
	}

	// 3. Метаданные YUM/DNF: GET /rpm/{repoKey}/repodata/{file}
	if strings.HasPrefix(rest, "repodata/") {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "метод не поддерживается", http.StatusMethodNotAllowed)
			return
		}
		metaFile := strings.TrimPrefix(rest, "repodata/")
		if !validRepodataFile.MatchString(metaFile) {
			http.Error(w, "некорректное имя файла repodata", http.StatusBadRequest)
			return
		}
		h.handleRepodata(w, r, repo, metaFile)
		return
	}

	// 4. Скачивание пакета: GET /rpm/{repoKey}/packages/{filename}.rpm или /rpm/{repoKey}/Packages/.../{filename}.rpm
	if strings.HasPrefix(rest, "packages/") || strings.HasPrefix(rest, "Packages/") {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "метод не поддерживается", http.StatusMethodNotAllowed)
			return
		}
		lastSlash := strings.LastIndexByte(rest, '/')
		if lastSlash < 0 {
			http.Error(w, "некорректный путь пакета .rpm", http.StatusBadRequest)
			return
		}
		filename := rest[lastSlash+1:]
		if !validRPMFilenameRegex.MatchString(filename) {
			http.Error(w, "некорректное имя файла .rpm", http.StatusBadRequest)
			return
		}
		h.handleDownloadRPM(w, r, repo, rest, filename)
		return
	}

	http.Error(w, "неподдерживаемый эндпоинт RPM", http.StatusNotFound)
}

func (h *Handler) handleGPGKey(w http.ResponseWriter, r *http.Request, repo *domain.Repository) {
	actor := middleware.GetActor(r.Context())
	if err := h.enforcer.Authorize(actor, rbac.PermRead, repo); err != nil {
		w.Header().Set("WWW-Authenticate", `Basic realm="Artifact Registry RPM"`)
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

type rpmHeaderMetadata struct {
	Name        string
	Epoch       int
	Version     string
	Release     string
	Arch        string
	Summary     string
	Description string
}

// handleUploadRPM принимает .rpm пакет, разбирает бинарный заголовок и планирует пересборку repodata.
func (h *Handler) handleUploadRPM(w http.ResponseWriter, r *http.Request, repo *domain.Repository) {
	if repo.Type != domain.RepoTypeHosted {
		http.Error(w, "публикация разрешена только в hosted-репозиторий", http.StatusMethodNotAllowed)
		return
	}

	actor := middleware.GetActor(r.Context())
	if err := h.enforcer.Authorize(actor, rbac.PermWrite, repo); err != nil {
		w.Header().Set("WWW-Authenticate", `Basic realm="Artifact Registry RPM"`)
		http.Error(w, err.Error(), http.StatusUnauthorized)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxRPMUploadSize)

	var rpmBytes []byte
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
				rpmBytes, err = io.ReadAll(part)
				_ = part.Close()
				if err != nil {
					http.Error(w, "ошибка чтения .rpm файла", http.StatusBadRequest)
					return
				}
				foundFile = true
				break
			}
			_ = part.Close()
		}
		if !foundFile {
			http.Error(w, "файл .rpm не найден в запросе", http.StatusBadRequest)
			return
		}
	} else {
		rpmBytes, err = io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, "ошибка чтения тела .rpm пакета", http.StatusBadRequest)
			return
		}
	}

	if len(rpmBytes) == 0 {
		http.Error(w, "пустой .rpm файл", http.StatusBadRequest)
		return
	}

	meta, err := parseRPMHeader(rpmBytes)
	if err != nil {
		http.Error(w, fmt.Sprintf("некорректный пакет .rpm: %v", err), http.StatusBadRequest)
		return
	}

	if !validRPMTokenRegex.MatchString(meta.Name) || !validRPMTokenRegex.MatchString(meta.Version) ||
		!validRPMTokenRegex.MatchString(meta.Release) || !validRPMTokenRegex.MatchString(meta.Arch) {
		http.Error(w, "некорректные символы в тегах Name/Version/Release/Arch заголовка RPM", http.StatusBadRequest)
		return
	}

	sha256Hex, md5Hex, sizeBytes, err := h.blobStore.Put(r.Context(), bytes.NewReader(rpmBytes), "")
	if err != nil {
		http.Error(w, "ошибка сохранения .rpm в хранилище", http.StatusInternalServerError)
		return
	}

	filename := fmt.Sprintf("%s-%s-%s.%s.rpm", meta.Name, meta.Version, meta.Release, meta.Arch)
	rpmRec := &database.RPMPackage{
		RepositoryID: repo.ID,
		Name:         meta.Name,
		Epoch:        meta.Epoch,
		Version:      meta.Version,
		Release:      meta.Release,
		Arch:         meta.Arch,
		Summary:      meta.Summary,
		Description:  meta.Description,
		Filename:     filename,
		BlobSHA256:   sha256Hex,
		SizeBytes:    sizeBytes,
	}

	if err := h.db.SaveRPMPackage(r.Context(), rpmRec, repo.IsImmutable); err != nil {
		if errors.Is(err, domain.ErrArtifactAlreadyExists) {
			http.Error(w, fmt.Sprintf("пакет %s уже существует (репозиторий immutable)", filename), http.StatusConflict)
			return
		}
		http.Error(w, "ошибка сохранения метаданных RPM в БД", http.StatusInternalServerError)
		return
	}

	art := &domain.Artifact{
		ID:          uuid.New(),
		SHA256:      sha256Hex,
		MD5:         md5Hex,
		SizeBytes:   sizeBytes,
		StoragePath: sha256Hex,
	}
	logicalPath := fmt.Sprintf("packages/%s", filename)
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

	h.indexer.Schedule(repo.Key)

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_, _ = w.Write([]byte(`{"status":"accepted","reindex":"scheduled"}`))
}

// parseRPMHeader разбирает бинарный Lead, Signature Header и основной RPM Header.
func parseRPMHeader(data []byte) (*rpmHeaderMetadata, error) {
	if len(data) < 96+16 {
		return nil, errors.New("размер файла меньше минимального заголовка RPM")
	}

	magic := binary.BigEndian.Uint32(data[0:4])
	if magic != rpmLeadMagic {
		return nil, errors.New("неверная сигнатура RPM Lead (ожидается 0xedabeedb)")
	}

	// Пропускаем 96-байтный Lead и читаем Signature Header (выравнивается до 8 байт)
	offset := 96
	_, sigTotalSize, err := readHeaderSection(data, offset)
	if err != nil {
		return nil, fmt.Errorf("ошибка чтения Signature Header: %w", err)
	}
	offset += sigTotalSize
	if rem := offset % 8; rem != 0 {
		offset += 8 - rem
	}

	// Читаем основной Immutable Header
	entries, _, err := readHeaderSection(data, offset)
	if err != nil {
		return nil, fmt.Errorf("ошибка чтения основного RPM Header: %w", err)
	}

	meta := &rpmHeaderMetadata{}
	for tag, val := range entries {
		switch tag {
		case rpmTagName:
			meta.Name, _ = val.(string)
		case rpmTagVersion:
			meta.Version, _ = val.(string)
		case rpmTagRelease:
			meta.Release, _ = val.(string)
		case rpmTagEpoch:
			if ep, ok := val.(int); ok {
				meta.Epoch = ep
			}
		case rpmTagSummary:
			meta.Summary, _ = val.(string)
		case rpmTagDescription:
			meta.Description, _ = val.(string)
		case rpmTagArch:
			meta.Arch, _ = val.(string)
		}
	}

	if meta.Name == "" || meta.Version == "" || meta.Release == "" || meta.Arch == "" {
		return nil, errors.New("в заголовке RPM отсутствуют обязательные теги Name, Version, Release или Arch")
	}
	return meta, nil
}

func readHeaderSection(data []byte, offset int) (map[uint32]any, int, error) {
	if offset+16 > len(data) {
		return nil, 0, errors.New("неожиданный конец файла при чтении секции заголовка")
	}

	hdrMagic := binary.BigEndian.Uint32(data[offset : offset+4])
	if hdrMagic != rpmHeaderMagic {
		return nil, 0, fmt.Errorf("неверная сигнатура секции заголовка: 0x%x", hdrMagic)
	}

	indexCount := int(binary.BigEndian.Uint32(data[offset+8 : offset+12]))
	storeSize := int(binary.BigEndian.Uint32(data[offset+12 : offset+16]))
	if indexCount < 0 || storeSize < 0 || indexCount > 10000 || storeSize > 32*1024*1024 {
		return nil, 0, errors.New("некорректные размеры индексной таблицы RPM")
	}

	indexStart := offset + 16
	storeStart := indexStart + indexCount*16
	totalSize := 16 + indexCount*16 + storeSize

	if offset+totalSize > len(data) {
		return nil, 0, errors.New("секция заголовка RPM выходит за границы файла")
	}

	result := make(map[uint32]any, indexCount)
	store := data[storeStart : storeStart+storeSize]

	for i := 0; i < indexCount; i++ {
		recOff := indexStart + i*16
		tag := binary.BigEndian.Uint32(data[recOff : recOff+4])
		typ := binary.BigEndian.Uint32(data[recOff+4 : recOff+8])
		valOff := int(binary.BigEndian.Uint32(data[recOff+8 : recOff+12]))

		if valOff < 0 || valOff >= len(store) {
			continue
		}

		switch typ {
		case rpmTypeString, rpmTypeI18NString:
			end := bytes.IndexByte(store[valOff:], 0)
			if end >= 0 {
				result[tag] = string(store[valOff : valOff+end])
			}
		case rpmTypeInt32:
			if valOff+4 <= len(store) {
				result[tag] = int(binary.BigEndian.Uint32(store[valOff : valOff+4]))
			}
		}
	}

	return result, totalSize, nil
}

// ReindexRepository пересобирает repodata/primary.xml.gz, repodata/repomd.xml и подписывает repomd.xml.asc.
func (h *Handler) ReindexRepository(ctx context.Context, repoKey string) error {
	repo, err := h.db.GetRepositoryByKey(ctx, repoKey)
	if err != nil {
		return err
	}

	pkgs, err := h.db.ListRPMPackages(ctx, repo.ID)
	if err != nil {
		return err
	}

	// 1. Генерируем primary.xml
	var primaryBuf bytes.Buffer
	primaryBuf.WriteString(xml.Header)
	fmt.Fprintf(&primaryBuf, `<metadata xmlns="http://linux.duke.edu/metadata/common" xmlns:rpm="http://linux.duke.edu/metadata/rpm" packages="%d">`+"\n", len(pkgs))

	for _, p := range pkgs {
		primaryBuf.WriteString(`  <package type="rpm">` + "\n")
		fmt.Fprintf(&primaryBuf, "    <name>%s</name>\n", escapeXML(p.Name))
		fmt.Fprintf(&primaryBuf, "    <arch>%s</arch>\n", escapeXML(p.Arch))
		fmt.Fprintf(&primaryBuf, `    <version epoch="%d" ver="%s" rel="%s"/>`+"\n", p.Epoch, escapeXML(p.Version), escapeXML(p.Release))
		fmt.Fprintf(&primaryBuf, `    <checksum type="sha256" pkgid="YES">%s</checksum>`+"\n", p.BlobSHA256)
		fmt.Fprintf(&primaryBuf, "    <summary>%s</summary>\n", escapeXML(p.Summary))
		fmt.Fprintf(&primaryBuf, "    <description>%s</description>\n", escapeXML(p.Description))
		fmt.Fprintf(&primaryBuf, `    <size package="%d" installed="%d" archive="%d"/>`+"\n", p.SizeBytes, p.SizeBytes, p.SizeBytes)
		fmt.Fprintf(&primaryBuf, `    <location href="packages/%s"/>`+"\n", escapeXML(p.Filename))
		primaryBuf.WriteString("  </package>\n")
	}
	primaryBuf.WriteString("</metadata>\n")

	primaryPlain := primaryBuf.Bytes()
	openSum := sha256.Sum256(primaryPlain)
	openSHA256 := hex.EncodeToString(openSum[:])

	// Сжимаем primary.xml -> primary.xml.gz
	var gzBuf bytes.Buffer
	gzw := gzip.NewWriter(&gzBuf)
	_, _ = gzw.Write(primaryPlain)
	_ = gzw.Close()
	primaryGz := gzBuf.Bytes()

	gzSum := sha256.Sum256(primaryGz)
	gzSHA256 := hex.EncodeToString(gzSum[:])
	nowUnix := time.Now().UTC().Unix()

	// 2. Генерируем repomd.xml
	var repomdBuf bytes.Buffer
	repomdBuf.WriteString(xml.Header)
	repomdBuf.WriteString(`<repomd xmlns="http://linux.duke.edu/metadata/repo" xmlns:rpm="http://linux.duke.edu/metadata/rpm">` + "\n")
	fmt.Fprintf(&repomdBuf, "  <revision>%d</revision>\n", nowUnix)
	repomdBuf.WriteString(`  <data type="primary">` + "\n")
	fmt.Fprintf(&repomdBuf, `    <checksum type="sha256">%s</checksum>`+"\n", gzSHA256)
	fmt.Fprintf(&repomdBuf, `    <open-checksum type="sha256">%s</open-checksum>`+"\n", openSHA256)
	repomdBuf.WriteString(`    <location href="repodata/primary.xml.gz"/>` + "\n")
	fmt.Fprintf(&repomdBuf, "    <timestamp>%d</timestamp>\n", nowUnix)
	fmt.Fprintf(&repomdBuf, "    <size>%d</size>\n", len(primaryGz))
	fmt.Fprintf(&repomdBuf, "    <open-size>%d</open-size>\n", len(primaryPlain))
	repomdBuf.WriteString("  </data>\n")
	repomdBuf.WriteString("</repomd>\n")

	repomdBytes := repomdBuf.Bytes()
	repomdAsc, err := h.gpgSigner.DetachSignArmored(repomdBytes)
	if err != nil {
		return fmt.Errorf("detach sign repomd.xml: %w", err)
	}

	metaRec := &database.RPMRepoMetadata{
		RepositoryID:  repo.ID,
		RepomdXML:     repomdBytes,
		RepomdAsc:     repomdAsc,
		PrimaryXMLGz:  primaryGz,
		PrimarySHA256: gzSHA256,
	}
	return h.db.SaveRPMRepoMetadata(ctx, metaRec)
}

func (h *Handler) handleRepodata(w http.ResponseWriter, r *http.Request, repo *domain.Repository, metaFile string) {
	actor := middleware.GetActor(r.Context())
	if err := h.enforcer.Authorize(actor, rbac.PermRead, repo); err != nil {
		w.Header().Set("WWW-Authenticate", `Basic realm="Artifact Registry RPM"`)
		http.Error(w, err.Error(), http.StatusUnauthorized)
		return
	}

	if repo.Type == domain.RepoTypeProxy {
		h.proxyUpstreamRepodata(w, r, repo, metaFile)
		return
	}

	meta, err := h.db.GetRPMRepoMetadata(r.Context(), repo.ID)
	if err != nil {
		http.Error(w, "метаданные repodata еще не сформированы", http.StatusNotFound)
		return
	}

	switch metaFile {
	case "repomd.xml":
		writeSafeMetadata(w, r, "application/xml; charset=utf-8", meta.RepomdXML)
	case "repomd.xml.asc":
		writeSafeMetadata(w, r, "application/pgp-signature", meta.RepomdAsc)
	case "primary.xml.gz":
		writeSafeMetadata(w, r, "application/gzip", meta.PrimaryXMLGz)
	default:
		http.Error(w, "файл repodata не найден", http.StatusNotFound)
	}
}

func (h *Handler) handleDownloadRPM(w http.ResponseWriter, r *http.Request, repo *domain.Repository, relPath, filename string) {
	actor := middleware.GetActor(r.Context())
	if err := h.enforcer.Authorize(actor, rbac.PermRead, repo); err != nil {
		w.Header().Set("WWW-Authenticate", `Basic realm="Artifact Registry RPM"`)
		http.Error(w, err.Error(), http.StatusUnauthorized)
		return
	}

	if repo.Type == domain.RepoTypeProxy {
		h.proxyAndCacheRPM(w, r, repo, actor, relPath, filename)
		return
	}

	pkg, err := h.db.GetRPMPackageByFilename(r.Context(), repo.ID, filename)
	if err != nil {
		if errors.Is(err, domain.ErrArtifactNotFound) {
			http.Error(w, "пакет .rpm не найден", http.StatusNotFound)
			return
		}
		http.Error(w, "ошибка поиска пакета .rpm", http.StatusInternalServerError)
		return
	}

	stream, size, err := h.blobStore.Get(r.Context(), pkg.BlobSHA256)
	if err != nil {
		http.Error(w, "файл блоба отсутствует в хранилище", http.StatusNotFound)
		return
	}
	defer func() { _ = stream.Close() }()

	w.Header().Set("Content-Type", "application/x-rpm")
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
			Path:           relPath,
			ClientIP:       extractClientIP(r),
			UserAgent:      r.UserAgent(),
		})
	}
}

func (h *Handler) proxyUpstreamRepodata(w http.ResponseWriter, r *http.Request, repo *domain.Repository, metaFile string) {
	targetURL, err := buildSafeRPMURL(repo.UpstreamURL, "repodata", metaFile)
	if err != nil {
		http.Error(w, "некорректный upstream URL", http.StatusBadGateway)
		return
	}

	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, targetURL, nil) // #nosec G107 G704 -- Базовый URL задан администратором, имя файла прошло валидацию
	if err != nil {
		http.Error(w, "ошибка формирования upstream-запроса", http.StatusInternalServerError)
		return
	}

	resp, err := h.httpClient.Do(req) // #nosec G107 G704 -- Запрос repodata из upstream RPM
	if err != nil {
		http.Error(w, "upstream RPM-репозиторий недоступен", http.StatusBadGateway)
		return
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusNotFound {
		http.Error(w, "файл repodata не найден в upstream", http.StatusNotFound)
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

func (h *Handler) proxyAndCacheRPM(w http.ResponseWriter, r *http.Request, repo *domain.Repository, actor *domain.Actor, relPath, filename string) {
	logicalPath := relPath
	art, err := h.db.GetArtifactByPath(r.Context(), repo.ID, logicalPath)
	if err != nil {
		sfKey := fmt.Sprintf("rpm-pkg:%s:%s", repo.Key, relPath)
		_, sfErr := h.sfGroup.Do(sfKey, func() (string, error) {
			if existing, _ := h.db.GetArtifactByPath(r.Context(), repo.ID, relPath); existing != nil {
				return existing.SHA256, nil
			}

			segments := strings.Split(strings.TrimPrefix(relPath, "/"), "/")
			targetURL, uErr := buildSafeRPMURL(repo.UpstreamURL, segments...)
			if uErr != nil {
				return "", uErr
			}

			upReq, reqErr := http.NewRequestWithContext(r.Context(), http.MethodGet, targetURL, nil) // #nosec G107 G704 -- URL провалидирован
			if reqErr != nil {
				return "", reqErr
			}

			upResp, doErr := h.httpClient.Do(upReq) // #nosec G107 G704 -- Скачивание .rpm из upstream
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
			if linkErr := h.db.LinkArtifactToRepository(r.Context(), repo.ID, logicalPath, newArt); linkErr != nil {
				return "", linkErr
			}

			return sha256Hex, nil
		})

		if sfErr != nil {
			if errors.Is(sfErr, domain.ErrArtifactNotFound) {
				http.Error(w, "пакет .rpm не найден в upstream", http.StatusNotFound)
				return
			}
			http.Error(w, fmt.Sprintf("ошибка кэширования .rpm из upstream: %v", sfErr), http.StatusBadGateway)
			return
		}

		art, err = h.db.GetArtifactByPath(r.Context(), repo.ID, logicalPath)
	}

	if err != nil {
		http.Error(w, "пакет .rpm не найден", http.StatusNotFound)
		return
	}

	stream, size, err := h.blobStore.Get(r.Context(), art.SHA256)
	if err != nil {
		http.Error(w, "файл блоба отсутствует в хранилище", http.StatusNotFound)
		return
	}
	defer func() { _ = stream.Close() }()

	w.Header().Set("Content-Type", "application/x-rpm")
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
			Path:           logicalPath,
			ClientIP:       extractClientIP(r),
			UserAgent:      r.UserAgent(),
		})
	}
}

func writeSafeMetadata(w http.ResponseWriter, r *http.Request, contentType string, data []byte) {
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = w.Write(data) // #nosec G705 -- XML/PGP метаданные сформированы на сервере и экранированы через xml.EscapeText
	}
}

func escapeXML(s string) string {
	var buf bytes.Buffer
	_ = xml.EscapeText(&buf, []byte(s))
	return buf.String()
}

func buildSafeRPMURL(rawBaseURL string, segments ...string) (string, error) {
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
