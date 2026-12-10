package apt

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"sort"
	"strings"
	"sync"
	"time"

	"artifact-registry/internal/gpg"
	"artifact-registry/internal/repository"

	"github.com/dsnet/compress/bzip2"
	"github.com/google/uuid"
)

const (
	FormatName             = "apt"
	kvCategoryStanza       = "apt_control"
	kvCategoryProxySources = "apt_proxy_sources"
)

type cachedDebStanza struct {
	Architecture string `json:"architecture"`
	Stanza       string `json:"stanza"`
}

type discoveredAPTSource struct {
	Subpath      string   `json:"subpath"`
	Distribution string   `json:"distribution"`
	Components   []string `json:"components"`
}

// Plugin реализует формат APT/DEB (Debian, Ubuntu, Kali) для hosted и proxy репозиториев.
type Plugin struct {
	mu          sync.Mutex
	repoLocks   map[uuid.UUID]*sync.Mutex
}

func New() *Plugin {
	return &Plugin{
		repoLocks: make(map[uuid.UUID]*sync.Mutex),
	}
}

func (p *Plugin) lockRepo(id uuid.UUID) *sync.Mutex {
	p.mu.Lock()
	defer p.mu.Unlock()
	m, ok := p.repoLocks[id]
	if !ok {
		m = &sync.Mutex{}
		p.repoLocks[id] = m
	}
	return m
}

func (p *Plugin) Name() string { return FormatName }

func (p *Plugin) Info() repository.FormatInfo {
	return repository.FormatInfo{
		Name:          FormatName,
		DisplayName:   "APT / DEB (Debian, Ubuntu, Kali)",
		SupportedType: []string{repository.TypeHosted, repository.TypeProxy, repository.TypeMirroring},
		SupportsGPG:   true,
	}
}

func (p *Plugin) ValidateConfig(repoType string, cfg *repository.RepositoryConfig) error {
	if cfg.APT == nil {
		cfg.APT = &repository.APTConfig{}
	}
	cfg.APT.Subpaths = repository.NormalizeSubpaths(cfg.APT.Subpaths)
	if repoType == repository.TypeHosted || repoType == repository.TypeMirroring {
		if strings.TrimSpace(cfg.APT.Distribution) == "" {
			cfg.APT.Distribution = "stable"
		}
		if strings.TrimSpace(cfg.APT.Component) == "" {
			cfg.APT.Component = "main"
		}
	}
	return nil
}

func isAPTMetadataPath(p string) bool {
	p = strings.TrimLeft(p, "/")
	if strings.HasPrefix(p, "dists/") || strings.Contains("/"+p, "/dists/") {
		return true
	}
	base := path.Base(p)
	return base == "Release" || base == "InRelease" || base == "Release.gpg" ||
		strings.HasPrefix(base, "Packages") || strings.HasPrefix(base, "Sources")
}

func (p *Plugin) HandleHTTP(w http.ResponseWriter, r *http.Request, repo *repository.Repository, assetPath string, rt *repository.PluginRuntime) {
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		if assetPath == "" {
			http.NotFound(w, r)
			return
		}
		if repo.Type == repository.TypeProxy {
			isMeta := isAPTMetadataPath(assetPath)
			kind := "deb"
			if isMeta {
				kind = "apt_metadata"
			}
			ab, err := rt.Proxy.Fetch(r.Context(), repo, assetPath, r.URL.RawQuery, repository.ProxyFetchOptions{
				IsMetadata: isMeta,
				Kind:       kind,
			})
			if err != nil {
				repository.WriteDomainHTTPError(w, err)
				return
			}
			if isAPTReleaseFilePath(assetPath) {
				p.recordProxyReleaseMetadata(r.Context(), repo, assetPath, ab, rt)
			}
			repository.ServeAsset(w, r, rt, ab, repository.ServeOptions{})
			return
		}

		// Hosted / Mirroring GET/HEAD
		ab, err := rt.Content.GetAssetByPath(r.Context(), repo.ID, assetPath)
		if err != nil && isAPTMetadataPath(assetPath) && repo.Type == repository.TypeHosted {
			// Автоматическая первичная генерация индексов, если репозиторий ещё пустой
			if rbErr := p.RebuildIndex(r.Context(), repo, rt); rbErr == nil {
				ab, err = rt.Content.GetAssetByPath(r.Context(), repo.ID, assetPath)
			}
		}
		if err != nil {
			repository.WriteDomainHTTPError(w, err)
			return
		}
		repository.ServeAsset(w, r, rt, ab, repository.ServeOptions{})

	case http.MethodPost:
		if repo.Type == repository.TypeMirroring {
			http.Error(w, "запись запрещена: mirroring-репозиторий обновляется только синхронизацией", http.StatusForbidden)
			return
		}
		if repo.Type != repository.TypeHosted {
			http.Error(w, "POST не поддерживается для proxy-репозитория", http.StatusMethodNotAllowed)
			return
		}
		if assetPath == "rebuild-indexes" {
			if err := p.RebuildIndex(r.Context(), repo, rt); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}
		actor := repository.ActorFromContext(r.Context())
		var body io.Reader = r.Body
		filename := ""
		if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
			r.Body = http.MaxBytesReader(w, r.Body, 2<<30)
			if err := r.ParseMultipartForm(128 << 20); err != nil {
				http.Error(w, "invalid multipart form: "+err.Error(), http.StatusBadRequest)
				return
			}
			f, fh, err := r.FormFile("file")
			if err != nil {
				f, fh, err = r.FormFile("apt.asset")
			}
			if err != nil {
				http.Error(w, "multipart field 'file' is required", http.StatusBadRequest)
				return
			}
			defer func() { _ = f.Close() }()
			body = f
			filename = fh.Filename
		}
		asset, err := p.storeDeb(r.Context(), repo, body, filename, actor.Username, actor.ClientIP, rt)
		if err != nil {
			repository.WriteDomainHTTPError(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(asset)

	case http.MethodPut:
		if repo.Type != repository.TypeHosted {
			http.Error(w, "PUT не поддерживается для proxy-репозитория", http.StatusMethodNotAllowed)
			return
		}
		actor := repository.ActorFromContext(r.Context())
		asset, err := p.storeDeb(r.Context(), repo, r.Body, assetPath, actor.Username, actor.ClientIP, rt)
		if err != nil {
			repository.WriteDomainHTTPError(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(asset)

	case http.MethodDelete:
		if repo.Type != repository.TypeHosted {
			http.Error(w, "DELETE не поддерживается для proxy-репозитория", http.StatusMethodNotAllowed)
			return
		}
		if err := rt.Content.DeleteAsset(r.Context(), repo, assetPath); err != nil {
			repository.WriteDomainHTTPError(w, err)
			return
		}
		p.OnAssetDeleted(r.Context(), repo, assetPath, rt)
		w.WriteHeader(http.StatusNoContent)

	default:
		w.Header().Set("Allow", "GET, HEAD, POST, PUT, DELETE")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (p *Plugin) HandleUpload(ctx context.Context, repo *repository.Repository, in repository.UploadInput, rt *repository.PluginRuntime) (*repository.Asset, error) {
	if repo.Type != repository.TypeHosted {
		return nil, repository.ErrWriteDenied
	}
	return p.storeDeb(ctx, repo, in.Body, in.Filename, in.UploadedBy, in.ClientIP, rt)
}

func (p *Plugin) storeDeb(ctx context.Context, repo *repository.Repository, body io.Reader, origFilename, actor, clientIP string, rt *repository.PluginRuntime) (*repository.Asset, error) {
	// Сохраняем поток во временный файл, чтобы одновременно распарсить .deb и потоково записать в BlobStore
	tmp, err := os.CreateTemp("", "ar-deb-*.deb")
	if err != nil {
		return nil, fmt.Errorf("create temp deb: %w", err)
	}
	tmpPath := tmp.Name()
	defer func() {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
	}()

	if _, err := io.Copy(tmp, repository.NewLimitedUploadReader(body, repository.DefaultMaxArtifactBytes)); err != nil {
		if errors.Is(err, repository.ErrPayloadTooLarge) {
			return nil, err
		}
		return nil, fmt.Errorf("buffer deb package: %w", err)
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}

	meta, err := ParseDeb(tmp)
	if err != nil {
		return nil, fmt.Errorf("некорректный .deb-пакет: %w", err)
	}

	comp := "main"
	if repo.Config.APT != nil && repo.Config.APT.Component != "" {
		comp = repo.Config.APT.Component
	}
	poolPath := buildPoolPath(comp, meta.Package, meta.Version, meta.Architecture)

	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}

	ab, err := rt.Content.PutAsset(ctx, repo, repository.PutAssetRequest{
		Path:        poolPath,
		Kind:        "deb",
		ContentType: "application/vnd.debian.binary-package",
		Body:        tmp,
		Component: &repository.ComponentCoord{
			Namespace: meta.Architecture,
			Name:      meta.Package,
			Version:   meta.Version,
			Kind:      "deb",
			Attributes: map[string]any{
				"architecture":   meta.Architecture,
				"section":        meta.Section,
				"priority":       meta.Priority,
				"maintainer":     meta.Maintainer,
				"depends":        meta.Depends,
				"installed_size": meta.InstalledSize,
				"description":    meta.Description,
			},
		},
		Attributes: map[string]any{
			"apt.package":      meta.Package,
			"apt.version":      meta.Version,
			"apt.architecture": meta.Architecture,
			"apt.filename":     origFilename,
		},
		CreatedBy:   actor,
		CreatedByIP: clientIP,
	})
	if err != nil {
		return nil, err
	}

	stanza := buildPackagesStanza(meta, poolPath, ab)
	kvRaw, _ := json.Marshal(cachedDebStanza{
		Architecture: meta.Architecture,
		Stanza:       stanza,
	})
	if err := rt.Manager.SetKV(ctx, repo.ID, kvCategoryStanza, poolPath, string(kvRaw)); err != nil {
		return nil, fmt.Errorf("cache apt control stanza: %w", err)
	}

	if err := p.RebuildIndex(ctx, repo, rt); err != nil {
		return nil, fmt.Errorf("rebuild apt metadata: %w", err)
	}
	return &ab.Asset, nil
}

func buildPoolPath(component, pkg, version, arch string) string {
	lower := strings.ToLower(pkg)
	prefix := "other"
	if strings.HasPrefix(lower, "lib") && len(lower) >= 4 {
		prefix = lower[:4]
	} else if len(lower) >= 1 {
		prefix = lower[:1]
	}
	safeVer := strings.ReplaceAll(version, ":", "_")
	return fmt.Sprintf("pool/%s/%s/%s/%s_%s_%s.deb", component, prefix, pkg, pkg, safeVer, arch)
}

func buildPackagesStanza(meta *DebMetadata, poolPath string, ab *repository.AssetWithBlob) string {
	var b strings.Builder
	b.WriteString(strings.TrimSpace(meta.RawControl))
	b.WriteByte('\n')
	fmt.Fprintf(&b, "Filename: %s\n", poolPath)
	fmt.Fprintf(&b, "Size: %d\n", ab.Blob.BlobSize)
	if ab.Blob.Checksums.MD5 != "" {
		fmt.Fprintf(&b, "MD5sum: %s\n", ab.Blob.Checksums.MD5)
	}
	if ab.Blob.Checksums.SHA1 != "" {
		fmt.Fprintf(&b, "SHA1: %s\n", ab.Blob.Checksums.SHA1)
	}
	if ab.Blob.Checksums.SHA256 != "" {
		fmt.Fprintf(&b, "SHA256: %s\n", ab.Blob.Checksums.SHA256)
	}
	if ab.Blob.Checksums.SHA512 != "" {
		fmt.Fprintf(&b, "SHA512: %s\n", ab.Blob.Checksums.SHA512)
	}
	return b.String()
}

func (p *Plugin) OnAssetDeleted(ctx context.Context, repo *repository.Repository, assetPath string, rt *repository.PluginRuntime) {
	if repo.Type != repository.TypeHosted || !strings.HasSuffix(assetPath, ".deb") {
		return
	}
	_ = rt.Manager.DeleteKV(ctx, repo.ID, kvCategoryStanza, assetPath)
	if err := p.RebuildIndex(ctx, repo, rt); err != nil {
		rt.Logger.Warn("apt rebuild after delete failed", "repo", repo.Name, "error", err)
	}
}

type releaseFileEntry struct {
	RelPath string
	Size    int64
	MD5     string
	SHA1    string
	SHA256  string
	SHA512  string
}

// RebuildIndex пересобирает Packages{,.gz,.bz2}, Release, Release.gpg и InRelease из кэша format_kv.
func (p *Plugin) RebuildIndex(ctx context.Context, repo *repository.Repository, rt *repository.PluginRuntime) error {
	canRebuild := repo.Type == repository.TypeHosted ||
		(repo.Type == repository.TypeMirroring && repo.Config.Mirroring != nil && repo.Config.Mirroring.SigningMode == repository.MirrorSignReSign)
	if !canRebuild {
		return nil
	}
	mu := p.lockRepo(repo.ID)
	mu.Lock()
	defer mu.Unlock()

	dist := "stable"
	comp := "main"
	if repo.Config.APT != nil {
		if repo.Config.APT.Distribution != "" {
			dist = repo.Config.APT.Distribution
		}
		if repo.Config.APT.Component != "" {
			comp = repo.Config.APT.Component
		}
	}

	// Синхронизируем с актуальными .deb-ассетами в БД
	assets, err := rt.Content.ListAssetsByRepo(ctx, repo.ID, "deb", "")
	if err != nil {
		return err
	}
	activePaths := make(map[string]bool, len(assets))
	for _, a := range assets {
		activePaths[a.Asset.Path] = true
	}

	kvEntries, err := rt.Manager.ListKV(ctx, repo.ID, kvCategoryStanza)
	if err != nil {
		return err
	}

	byArch := make(map[string][]string)
	var allArchStanzas []string

	for _, kv := range kvEntries {
		if !activePaths[kv.Key] {
			_ = rt.Manager.DeleteKV(ctx, repo.ID, kvCategoryStanza, kv.Key)
			continue
		}
		var item cachedDebStanza
		if err := json.Unmarshal([]byte(kv.Value), &item); err != nil {
			continue
		}
		if item.Architecture == "all" {
			allArchStanzas = append(allArchStanzas, item.Stanza)
		} else {
			byArch[item.Architecture] = append(byArch[item.Architecture], item.Stanza)
		}
	}

	// Гарантируем наличие хотя бы binary-amd64 (и binary-all, если есть пакеты arch=all)
	if len(byArch) == 0 {
		byArch["amd64"] = nil
	}
	if len(allArchStanzas) > 0 {
		// Добавляем arch=all пакеты в каждый бинарный индекс и отдельно в binary-all
		for arch := range byArch {
			byArch[arch] = append(byArch[arch], allArchStanzas...)
		}
		byArch["all"] = append([]string(nil), allArchStanzas...)
	}

	arches := make([]string, 0, len(byArch))
	for arch := range byArch {
		arches = append(arches, arch)
	}
	sort.Strings(arches)

	var releaseEntries []releaseFileEntry
	distPrefix := fmt.Sprintf("dists/%s", dist)

	storeMeta := func(relPath, contentType string, data []byte) error {
		fullPath := distPrefix + "/" + relPath
		_, err := rt.Content.PutAsset(ctx, repo, repository.PutAssetRequest{
			Path:             fullPath,
			Kind:             "apt_metadata",
			ContentType:      contentType,
			Body:             bytes.NewReader(data),
			CreatedBy:        "system:apt-indexer",
			InternalMetadata: true,
			SkipMIMECheck:    true,
		})
		if err != nil {
			return err
		}
		releaseEntries = append(releaseEntries, computeReleaseEntry(relPath, data))
		return nil
	}

	for _, arch := range arches {
		stanzas := byArch[arch]
		sort.Strings(stanzas)
		var plainBuf bytes.Buffer
		for _, s := range stanzas {
			plainBuf.WriteString(strings.TrimRight(s, "\n"))
			plainBuf.WriteString("\n\n")
		}
		plainBytes := plainBuf.Bytes()

		relBase := fmt.Sprintf("%s/binary-%s/Packages", comp, arch)
		if err := storeMeta(relBase, "text/plain; charset=utf-8", plainBytes); err != nil {
			return err
		}

		// Packages.gz
		var gzBuf bytes.Buffer
		gzw := gzip.NewWriter(&gzBuf)
		_, _ = gzw.Write(plainBytes)
		_ = gzw.Close()
		if err := storeMeta(relBase+".gz", "application/gzip", gzBuf.Bytes()); err != nil {
			return err
		}

		// Packages.bz2
		var bzBuf bytes.Buffer
		bzw, err := bzip2.NewWriter(&bzBuf, &bzip2.WriterConfig{Level: bzip2.DefaultCompression})
		if err != nil {
			return fmt.Errorf("init bzip2 writer: %w", err)
		}
		_, _ = bzw.Write(plainBytes)
		_ = bzw.Close()
		if err := storeMeta(relBase+".bz2", "application/x-bzip2", bzBuf.Bytes()); err != nil {
			return err
		}
	}

	// Генерируем файл Release
	releaseBytes := buildReleaseFile(repo.Name, dist, comp, arches, releaseEntries)
	if _, err := rt.Content.PutAsset(ctx, repo, repository.PutAssetRequest{
		Path:             distPrefix + "/Release",
		Kind:             "apt_metadata",
		ContentType:      "text/plain; charset=utf-8",
		Body:             bytes.NewReader(releaseBytes),
		CreatedBy:        "system:apt-indexer",
		InternalMetadata: true,
		SkipMIMECheck:    true,
	}); err != nil {
		return err
	}

	// GPG-подпись Release.gpg и InRelease
	privKey, passphrase, err := rt.Manager.GetGPGSigningKey(ctx, repo)
	if err == nil && privKey != "" {
		sig, err := gpg.SignDetachedArmoredWithPassphrase(privKey, passphrase, releaseBytes)
		if err != nil {
			return fmt.Errorf("sign Release.gpg: %w", err)
		}
		if _, err := rt.Content.PutAsset(ctx, repo, repository.PutAssetRequest{
			Path:             distPrefix + "/Release.gpg",
			Kind:             "apt_metadata",
			ContentType:      "application/pgp-signature",
			Body:             bytes.NewReader(sig),
			CreatedBy:        "system:apt-indexer",
			InternalMetadata: true,
			SkipMIMECheck:    true,
		}); err != nil {
			return err
		}

		inRelease, err := gpg.SignCleartextWithPassphrase(privKey, passphrase, releaseBytes)
		if err != nil {
			return fmt.Errorf("sign InRelease: %w", err)
		}
		if _, err := rt.Content.PutAsset(ctx, repo, repository.PutAssetRequest{
			Path:             distPrefix + "/InRelease",
			Kind:             "apt_metadata",
			ContentType:      "text/plain; charset=utf-8",
			Body:             bytes.NewReader(inRelease),
			CreatedBy:        "system:apt-indexer",
			InternalMetadata: true,
			SkipMIMECheck:    true,
		}); err != nil {
			return err
		}
	}

	return nil
}

func computeReleaseEntry(relPath string, data []byte) releaseFileEntry {
	m5 := md5.Sum(data)
	s1 := sha1.Sum(data)
	s256 := sha256.Sum256(data)
	s512 := sha512.Sum512(data)
	return releaseFileEntry{
		RelPath: relPath,
		Size:    int64(len(data)),
		MD5:     hex.EncodeToString(m5[:]),
		SHA1:    hex.EncodeToString(s1[:]),
		SHA256:  hex.EncodeToString(s256[:]),
		SHA512:  hex.EncodeToString(s512[:]),
	}
}

func buildReleaseFile(label, dist, comp string, arches []string, entries []releaseFileEntry) []byte {
	var b strings.Builder
	fmt.Fprintf(&b, "Origin: Artifact Registry\n")
	fmt.Fprintf(&b, "Label: %s\n", label)
	fmt.Fprintf(&b, "Suite: %s\n", dist)
	fmt.Fprintf(&b, "Codename: %s\n", dist)
	fmt.Fprintf(&b, "Date: %s\n", time.Now().UTC().Format("Mon, 02 Jan 2006 15:04:05 UTC"))
	fmt.Fprintf(&b, "Architectures: %s\n", strings.Join(arches, " "))
	fmt.Fprintf(&b, "Components: %s\n", comp)
	fmt.Fprintf(&b, "Description: Artifact Registry APT Repository (%s)\n", label)

	b.WriteString("MD5Sum:\n")
	for _, e := range entries {
		fmt.Fprintf(&b, " %s %16d %s\n", e.MD5, e.Size, e.RelPath)
	}
	b.WriteString("SHA1:\n")
	for _, e := range entries {
		fmt.Fprintf(&b, " %s %16d %s\n", e.SHA1, e.Size, e.RelPath)
	}
	b.WriteString("SHA256:\n")
	for _, e := range entries {
		fmt.Fprintf(&b, " %s %16d %s\n", e.SHA256, e.Size, e.RelPath)
	}
	b.WriteString("SHA512:\n")
	for _, e := range entries {
		fmt.Fprintf(&b, " %s %16d %s\n", e.SHA512, e.Size, e.RelPath)
	}
	return []byte(b.String())
}

func (p *Plugin) BuildSnippets(baseURL string, repo *repository.Repository, asset *repository.Asset) []repository.Snippet {
	return p.BuildSnippetsWithContext(context.Background(), baseURL, repo, asset, nil)
}

func (p *Plugin) BuildSnippetsWithContext(ctx context.Context, baseURL string, repo *repository.Repository, asset *repository.Asset, rt *repository.PluginRuntime) []repository.Snippet {
	base := strings.TrimRight(baseURL, "/")
	repoURL := fmt.Sprintf("%s/repository/%s", base, repo.Name)

	var explicitDist, explicitComp string
	var explicitSubpaths []string
	var isFlat bool
	if repo.Config.APT != nil {
		explicitDist = strings.TrimSpace(repo.Config.APT.Distribution)
		explicitComp = strings.TrimSpace(repo.Config.APT.Component)
		explicitSubpaths = repository.NormalizeSubpaths(repo.Config.APT.Subpaths)
		isFlat = repo.Config.APT.Flat
	}

	dist := explicitDist
	if dist == "" {
		dist = "stable"
	}
	compParts := parseAPTComponents(explicitComp)
	if len(compParts) == 0 {
		compParts = []string{"main"}
	}
	compLine := strings.Join(compParts, " ")

	var out []repository.Snippet
	if repo.Type == repository.TypeMirroring && repo.Config.Mirroring != nil && len(repo.Config.Mirroring.Components) > 0 {
		compLine = strings.Join(repo.Config.Mirroring.Components, " ")
	}
	hasLocalGPG := repo.Type == repository.TypeHosted ||
		(repo.Type == repository.TypeMirroring && repo.Config.Mirroring != nil && repo.Config.Mirroring.SigningMode == repository.MirrorSignReSign)

	if hasLocalGPG {
		out = append(out, repository.Snippet{
			Title:    "Подключить APT-репозиторий (с GPG-ключом)",
			Language: "bash",
			Command: fmt.Sprintf(
				"curl -fsSL %s/api/v1/repositories/%s/gpg-key | sudo gpg --dearmor -o /usr/share/keyrings/%s.gpg\n"+
					"echo \"deb [signed-by=/usr/share/keyrings/%s.gpg] %s %s %s\" | sudo tee /etc/apt/sources.list.d/%s.list\n"+
					"sudo apt-get update",
				base, repo.Name, repo.Name, repo.Name, repoURL, dist, compLine, repo.Name,
			),
		})
		if repo.Type == repository.TypeHosted {
			out = append(out, repository.Snippet{
				Title:    "Загрузить .deb-пакет (curl POST)",
				Language: "bash",
				Command:  fmt.Sprintf("curl -u <user>:<token> -X POST --data-binary @package.deb %s/", repoURL),
			})
		}
	} else {
		title := "Подключить APT Proxy"
		if repo.Type == repository.TypeMirroring {
			title = "Подключить локальное APT-зеркало (оригинальная подпись upstream)"
		}
		var debLines []string
		if repo.Type == repository.TypeProxy {
			sources := p.resolveProxySources(ctx, repo, explicitSubpaths, explicitDist, parseAPTComponents(explicitComp), isFlat, rt)
			for _, src := range sources {
				debLines = append(debLines, formatAPTSourceLine(repoURL, src, isFlat))
			}
		} else {
			debLines = append(debLines, formatAPTSourceLine(repoURL, discoveredAPTSource{
				Distribution: dist,
				Components:   strings.Fields(compLine),
			}, isFlat))
		}

		cmd := ""
		if len(debLines) == 1 {
			cmd = fmt.Sprintf("echo \"%s\" | sudo tee /etc/apt/sources.list.d/%s.list && sudo apt-get update", debLines[0], repo.Name)
		} else {
			cmd = fmt.Sprintf("sudo tee /etc/apt/sources.list.d/%s.list >/dev/null <<'EOF'\n%s\nEOF\nsudo apt-get update",
				repo.Name, strings.Join(debLines, "\n"))
		}
		out = append(out, repository.Snippet{
			Title:    title,
			Language: "bash",
			Command:  cmd,
		})

		if rt != nil && !repository.CanAnonymousReadRepo(ctx, rt, repo) {
			host := "<host>"
			if u, err := url.Parse(base); err == nil && u.Hostname() != "" {
				host = u.Hostname()
			}
			out = append(out, repository.Snippet{
				Title:    "Настроить аутентификацию APT (если анонимный доступ закрыт)",
				Language: "bash",
				Command: fmt.Sprintf(
					"sudo tee /etc/apt/auth.conf.d/%s.conf >/dev/null <<'EOF'\nmachine %s login <user> password <token>\nEOF\nsudo chmod 0600 /etc/apt/auth.conf.d/%s.conf",
					repo.Name, host, repo.Name,
				),
			})
		}
	}
	if asset != nil && strings.HasSuffix(asset.Path, ".deb") {
		if pkg, _ := asset.Attributes["apt.package"].(string); pkg != "" {
			out = append(out, repository.Snippet{
				Title:    "Установить пакет через apt",
				Language: "bash",
				Command:  fmt.Sprintf("sudo apt-get install -y %s", pkg),
			})
		}
	}
	return out
}

func parseAPTComponents(raw string) []string {
	cleaned := strings.ReplaceAll(raw, ",", " ")
	fields := strings.Fields(cleaned)
	return normalizeList(fields)
}

func formatAPTSourceLine(repoURL string, src discoveredAPTSource, isFlat bool) string {
	srcURL := repoURL
	if sp := strings.Trim(src.Subpath, "/"); sp != "" {
		srcURL = repoURL + "/" + sp + "/"
	}
	if isFlat || src.Distribution == "./" {
		if !strings.HasSuffix(srcURL, "/") {
			srcURL += "/"
		}
		return fmt.Sprintf("deb %s ./", srcURL)
	}
	dist := strings.TrimSpace(src.Distribution)
	if dist == "" {
		dist = "stable"
	}
	comps := src.Components
	if len(comps) == 0 {
		comps = []string{"main"}
	}
	return fmt.Sprintf("deb %s %s %s", srcURL, dist, strings.Join(comps, " "))
}

func isAPTReleaseFilePath(p string) bool {
	p = strings.TrimLeft(p, "/")
	base := path.Base(p)
	return base == "InRelease" || base == "Release"
}

func parseAPTReleaseAssetPath(assetPath string) (subpath, dist string, isFlat bool, ok bool) {
	p := strings.TrimLeft(strings.TrimSpace(assetPath), "/")
	if !isAPTReleaseFilePath(p) {
		return "", "", false, false
	}
	if strings.HasPrefix(p, "dists/") {
		rest := strings.TrimPrefix(p, "dists/")
		parts := strings.Split(rest, "/")
		if len(parts) >= 2 && parts[0] != "" {
			return "", parts[0], false, true
		}
		return "", "", false, false
	}
	if idx := strings.Index(p, "/dists/"); idx >= 0 {
		sp := strings.Trim(p[:idx], "/")
		rest := p[idx+len("/dists/"):]
		parts := strings.Split(rest, "/")
		if len(parts) >= 2 && parts[0] != "" {
			return sp, parts[0], false, true
		}
		return "", "", false, false
	}
	dir := strings.Trim(path.Dir(p), "./")
	return dir, "./", true, true
}

func (p *Plugin) recordProxyReleaseMetadata(ctx context.Context, repo *repository.Repository, assetPath string, ab *repository.AssetWithBlob, rt *repository.PluginRuntime) {
	if rt == nil || rt.Content == nil || rt.Manager == nil || ab == nil {
		return
	}
	src, ok := p.extractReleaseSource(ctx, assetPath, ab, rt)
	if !ok {
		return
	}
	key := src.Subpath
	if key == "" {
		key = "_root"
	}
	lock := p.lockRepo(repo.ID)
	lock.Lock()
	defer lock.Unlock()

	// Не затираем InRelease более бедным Release, если для того же subpath уже есть данные от InRelease
	if strings.HasSuffix(assetPath, "/Release") || assetPath == "Release" {
		if existingRaw, exists, _ := rt.Manager.GetKV(ctx, repo.ID, kvCategoryProxySources, key); exists {
			var existing discoveredAPTSource
			if json.Unmarshal([]byte(existingRaw), &existing) == nil && len(existing.Components) > 0 {
				return
			}
		}
	}
	raw, _ := json.Marshal(src)
	_ = rt.Manager.SetKV(ctx, repo.ID, kvCategoryProxySources, key, string(raw))
}

func (p *Plugin) extractReleaseSource(ctx context.Context, assetPath string, ab *repository.AssetWithBlob, rt *repository.PluginRuntime) (discoveredAPTSource, bool) {
	subpath, pathDist, isFlat, ok := parseAPTReleaseAssetPath(assetPath)
	if !ok {
		return discoveredAPTSource{}, false
	}
	rc, _, err := rt.Content.OpenAssetBlob(ctx, ab)
	if err != nil {
		return discoveredAPTSource{}, false
	}
	defer func() { _ = rc.Close() }()
	raw, err := io.ReadAll(io.LimitReader(rc, 512*1024))
	if err != nil {
		return discoveredAPTSource{}, false
	}
	body := string(raw)
	if strings.HasSuffix(assetPath, "InRelease") {
		body = stripClearsignEnvelope(body)
	}
	rel := parseReleaseFile(body)
	dist := pathDist
	if !isFlat && dist == "" {
		if rel.Codename != "" {
			dist = rel.Codename
		} else if rel.Suite != "" {
			dist = rel.Suite
		}
	}
	return discoveredAPTSource{
		Subpath:      subpath,
		Distribution: dist,
		Components:   normalizeList(rel.Components),
	}, true
}

func (p *Plugin) discoverCachedProxySources(ctx context.Context, repo *repository.Repository, rt *repository.PluginRuntime) []discoveredAPTSource {
	if rt == nil || rt.Manager == nil {
		return nil
	}
	entries, err := rt.Manager.ListKV(ctx, repo.ID, kvCategoryProxySources)
	if err == nil && len(entries) > 0 {
		out := make([]discoveredAPTSource, 0, len(entries))
		for _, e := range entries {
			var src discoveredAPTSource
			if json.Unmarshal([]byte(e.Value), &src) == nil {
				out = append(out, src)
			}
		}
		sort.Slice(out, func(i, j int) bool { return out[i].Subpath < out[j].Subpath })
		if len(out) > 0 {
			return out
		}
	}
	if rt.Content == nil {
		return nil
	}
	// Fallback для уже закэшированных репозиториев: сканируем сохранённые InRelease / Release
	assets, err := rt.Content.ListAssetsByRepo(ctx, repo.ID, "", "")
	if err != nil {
		return nil
	}
	bySubpath := make(map[string]discoveredAPTSource)
	// Сначала Release, потом InRelease чтобы InRelease имел приоритет
	for _, pass := range []string{"Release", "InRelease"} {
		for i := range assets {
			a := &assets[i]
			if path.Base(a.Asset.Path) != pass {
				continue
			}
			if src, ok := p.extractReleaseSource(ctx, a.Asset.Path, a, rt); ok {
				bySubpath[src.Subpath] = src
			}
		}
	}
	if len(bySubpath) == 0 {
		return nil
	}
	out := make([]discoveredAPTSource, 0, len(bySubpath))
	for sp, src := range bySubpath {
		key := sp
		if key == "" {
			key = "_root"
		}
		raw, _ := json.Marshal(src)
		_ = rt.Manager.SetKV(ctx, repo.ID, kvCategoryProxySources, key, string(raw))
		out = append(out, src)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Subpath < out[j].Subpath })
	return out
}

func (p *Plugin) resolveProxySources(
	ctx context.Context,
	repo *repository.Repository,
	explicitSubpaths []string,
	explicitDist string,
	explicitComps []string,
	isFlat bool,
	rt *repository.PluginRuntime,
) []discoveredAPTSource {
	discovered := p.discoverCachedProxySources(ctx, repo, rt)
	bySubpath := make(map[string]discoveredAPTSource, len(discovered))
	for _, d := range discovered {
		bySubpath[strings.Trim(d.Subpath, "/")] = d
	}

	pick := func(sp string, fallback *discoveredAPTSource) discoveredAPTSource {
		dist := explicitDist
		comps := explicitComps
		if fallback != nil {
			if dist == "" {
				dist = fallback.Distribution
			}
			if len(comps) == 0 {
				comps = fallback.Components
			}
		}
		if dist == "" {
			if isFlat {
				dist = "./"
			} else {
				dist = "stable"
			}
		}
		if len(comps) == 0 && !isFlat {
			comps = []string{"main"}
		}
		return discoveredAPTSource{
			Subpath:      sp,
			Distribution: dist,
			Components:   comps,
		}
	}

	if len(explicitSubpaths) > 0 {
		out := make([]discoveredAPTSource, 0, len(explicitSubpaths))
		for _, sp := range explicitSubpaths {
			var fb *discoveredAPTSource
			if d, ok := bySubpath[sp]; ok {
				dc := d
				fb = &dc
			}
			out = append(out, pick(sp, fb))
		}
		return out
	}

	if len(discovered) > 0 {
		out := make([]discoveredAPTSource, 0, len(discovered))
		for i := range discovered {
			d := discovered[i]
			out = append(out, pick(d.Subpath, &d))
		}
		return out
	}

	return []discoveredAPTSource{pick("", nil)}
}
