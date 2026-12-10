package rpm

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"artifact-registry/internal/gpg"
	"artifact-registry/internal/repository"

	"github.com/google/uuid"
)

const (
	FormatName             = "rpm"
	kvCategoryXML          = "rpm_xml"
	kvCategoryProxySources = "rpm_proxy_sources"
)

type cachedRPMFragments struct {
	RootPrefix string `json:"root_prefix"`
	Primary    string `json:"primary"`
	Filelists  string `json:"filelists"`
	Other      string `json:"other"`
}

// Plugin реализует формат RPM (YUM / DNF) для hosted и proxy репозиториев.
type Plugin struct {
	mu        sync.Mutex
	repoLocks map[uuid.UUID]*sync.Mutex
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
		DisplayName:   "RPM / YUM / DNF",
		SupportedType: []string{repository.TypeHosted, repository.TypeProxy, repository.TypeMirroring},
		SupportsGPG:   true,
	}
}

func (p *Plugin) ValidateConfig(repoType string, cfg *repository.RepositoryConfig) error {
	if cfg.RPM == nil {
		cfg.RPM = &repository.RPMConfig{
			RepodataDepth: 0,
			GPGSign: repoType == repository.TypeHosted ||
				(repoType == repository.TypeMirroring && cfg.Mirroring != nil && cfg.Mirroring.SigningMode == repository.MirrorSignReSign),
		}
	}
	cfg.RPM.Subpaths = repository.NormalizeSubpaths(cfg.RPM.Subpaths)
	if repoType == repository.TypeMirroring && cfg.Mirroring != nil && cfg.Mirroring.SigningMode == repository.MirrorSignReSign {
		cfg.RPM.GPGSign = true
	}
	if cfg.RPM.RepodataDepth < 0 || cfg.RPM.RepodataDepth > 5 {
		return fmt.Errorf("%w: repodata_depth должен быть от 0 до 5", repository.ErrInvalidConfiguration)
	}
	return nil
}

func isRPMMetadataPath(p string) bool {
	return strings.Contains("/"+p, "/repodata/") || strings.HasPrefix(p, "repodata/")
}

func (p *Plugin) HandleHTTP(w http.ResponseWriter, r *http.Request, repo *repository.Repository, assetPath string, rt *repository.PluginRuntime) {
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		if assetPath == "" {
			http.NotFound(w, r)
			return
		}
		if repo.Type == repository.TypeProxy {
			isMeta := isRPMMetadataPath(assetPath)
			kind := "rpm"
			if isMeta {
				kind = "rpm_metadata"
			}
			ab, err := rt.Proxy.Fetch(r.Context(), repo, assetPath, r.URL.RawQuery, repository.ProxyFetchOptions{
				IsMetadata: isMeta,
				Kind:       kind,
			})
			if err != nil {
				repository.WriteDomainHTTPError(w, err)
				return
			}
			p.recordProxyRepomdPath(r.Context(), repo, assetPath, rt)
			repository.ServeAsset(w, r, rt, ab, repository.ServeOptions{})
			return
		}

		ab, err := rt.Content.GetAssetByPath(r.Context(), repo.ID, assetPath)
		if err != nil && isRPMMetadataPath(assetPath) && repo.Type == repository.TypeHosted {
			if rbErr := p.RebuildIndex(r.Context(), repo, rt); rbErr == nil {
				ab, err = rt.Content.GetAssetByPath(r.Context(), repo.ID, assetPath)
			}
		}
		if err != nil {
			repository.WriteDomainHTTPError(w, err)
			return
		}
		repository.ServeAsset(w, r, rt, ab, repository.ServeOptions{})

	case http.MethodPut:
		if repo.Type == repository.TypeMirroring {
			http.Error(w, "запись запрещена: mirroring-репозиторий обновляется только синхронизацией", http.StatusForbidden)
			return
		}
		if repo.Type != repository.TypeHosted {
			http.Error(w, "PUT не поддерживается для proxy-репозитория", http.StatusMethodNotAllowed)
			return
		}
		if assetPath == "" || !strings.HasSuffix(strings.ToLower(assetPath), ".rpm") {
			http.Error(w, "путь загрузки должен оканчиваться на .rpm", http.StatusBadRequest)
			return
		}
		actor := repository.ActorFromContext(r.Context())
		asset, err := p.storeRPM(r.Context(), repo, assetPath, r.Body, actor.Username, actor.ClientIP, rt)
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
		w.Header().Set("Allow", "GET, HEAD, PUT, DELETE")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (p *Plugin) HandleUpload(ctx context.Context, repo *repository.Repository, in repository.UploadInput, rt *repository.PluginRuntime) (*repository.Asset, error) {
	if repo.Type != repository.TypeHosted {
		return nil, repository.ErrWriteDenied
	}
	target := strings.TrimSpace(in.Path)
	if target == "" {
		dir := strings.Trim(strings.TrimSpace(in.Directory), "/")
		fname := strings.TrimSpace(in.Filename)
		if fname == "" {
			return nil, fmt.Errorf("%w: имя .rpm файла обязательно", repository.ErrInvalidPath)
		}
		if dir != "" {
			target = dir + "/" + fname
		} else {
			target = fname
		}
	}
	if !strings.HasSuffix(strings.ToLower(target), ".rpm") {
		target += ".rpm"
	}
	return p.storeRPM(ctx, repo, target, in.Body, in.UploadedBy, in.ClientIP, rt)
}

func (p *Plugin) storeRPM(ctx context.Context, repo *repository.Repository, assetPath string, body io.Reader, actor, clientIP string, rt *repository.PluginRuntime) (*repository.Asset, error) {
	cleanPath, err := repository.NormalizeAssetPath(assetPath)
	if err != nil || cleanPath == "" {
		return nil, repository.ErrInvalidPath
	}

	tmp, err := os.CreateTemp("", "ar-rpm-*.rpm")
	if err != nil {
		return nil, fmt.Errorf("create temp rpm: %w", err)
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
		return nil, fmt.Errorf("buffer rpm package: %w", err)
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}

	meta, err := ParseRPM(tmp)
	if err != nil {
		return nil, fmt.Errorf("некорректный .rpm-пакет: %w", err)
	}

	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}

	ab, err := rt.Content.PutAsset(ctx, repo, repository.PutAssetRequest{
		Path:        cleanPath,
		Kind:        "rpm",
		ContentType: "application/x-rpm",
		Body:        tmp,
		Component: &repository.ComponentCoord{
			Namespace: meta.Arch,
			Name:      meta.Name,
			Version:   meta.FullVersion(),
			Kind:      "rpm",
			Attributes: map[string]any{
				"arch":        meta.Arch,
				"epoch":       meta.Epoch,
				"release":     meta.Release,
				"summary":     meta.Summary,
				"license":     meta.License,
				"group":       meta.Group,
				"source_rpm":  meta.SourceRPM,
				"description": meta.Description,
			},
		},
		Attributes: map[string]any{
			"rpm.name":    meta.Name,
			"rpm.version": meta.Version,
			"rpm.release": meta.Release,
			"rpm.epoch":   meta.Epoch,
			"rpm.arch":    meta.Arch,
		},
		CreatedBy:   actor,
		CreatedByIP: clientIP,
	})
	if err != nil {
		return nil, err
	}

	depth := 0
	if repo.Config.RPM != nil {
		depth = repo.Config.RPM.RepodataDepth
	}
	rootPrefix, relHref := splitByDepth(cleanPath, depth)

	frags := cachedRPMFragments{
		RootPrefix: rootPrefix,
		Primary:    renderPrimaryPackage(meta, relHref, ab),
		Filelists:  renderFilelistsPackage(meta, ab.Blob.Checksums.SHA256),
		Other:      renderOtherPackage(meta, ab.Blob.Checksums.SHA256),
	}
	rawKV, _ := json.Marshal(frags)
	if err := rt.Manager.SetKV(ctx, repo.ID, kvCategoryXML, cleanPath, string(rawKV)); err != nil {
		return nil, fmt.Errorf("cache rpm xml: %w", err)
	}

	if err := p.RebuildIndex(ctx, repo, rt); err != nil {
		return nil, fmt.Errorf("rebuild repodata: %w", err)
	}
	return &ab.Asset, nil
}

func splitByDepth(cleanPath string, depth int) (rootPrefix, relHref string) {
	if depth <= 0 {
		return "", cleanPath
	}
	parts := strings.Split(cleanPath, "/")
	if len(parts) <= depth {
		return "", cleanPath
	}
	return strings.Join(parts[:depth], "/"), strings.Join(parts[depth:], "/")
}

func (p *Plugin) OnAssetDeleted(ctx context.Context, repo *repository.Repository, assetPath string, rt *repository.PluginRuntime) {
	if repo.Type != repository.TypeHosted || !strings.HasSuffix(strings.ToLower(assetPath), ".rpm") {
		return
	}
	_ = rt.Manager.DeleteKV(ctx, repo.ID, kvCategoryXML, assetPath)
	if err := p.RebuildIndex(ctx, repo, rt); err != nil {
		rt.Logger.Warn("rpm rebuild after delete failed", "repo", repo.Name, "error", err)
	}
}

// RebuildIndex пересобирает repodata/{primary,filelists,other}.xml.gz, repomd.xml и repomd.xml.asc.
func (p *Plugin) RebuildIndex(ctx context.Context, repo *repository.Repository, rt *repository.PluginRuntime) error {
	canRebuild := repo.Type == repository.TypeHosted ||
		(repo.Type == repository.TypeMirroring && repo.Config.Mirroring != nil && repo.Config.Mirroring.SigningMode == repository.MirrorSignReSign)
	if !canRebuild {
		return nil
	}
	mu := p.lockRepo(repo.ID)
	mu.Lock()
	defer mu.Unlock()

	assets, err := rt.Content.ListAssetsByRepo(ctx, repo.ID, "rpm", "")
	if err != nil {
		return err
	}
	active := make(map[string]bool, len(assets))
	for _, a := range assets {
		active[a.Asset.Path] = true
	}

	entries, err := rt.Manager.ListKV(ctx, repo.ID, kvCategoryXML)
	if err != nil {
		return err
	}

	byRoot := make(map[string][]cachedRPMFragments)
	for _, kv := range entries {
		if !active[kv.Key] {
			_ = rt.Manager.DeleteKV(ctx, repo.ID, kvCategoryXML, kv.Key)
			continue
		}
		var frag cachedRPMFragments
		if err := json.Unmarshal([]byte(kv.Value), &frag); err != nil {
			continue
		}
		byRoot[frag.RootPrefix] = append(byRoot[frag.RootPrefix], frag)
	}
	if len(byRoot) == 0 {
		byRoot[""] = nil
	}

	for rootPrefix, list := range byRoot {
		if err := p.buildRepodataDir(ctx, repo, rootPrefix, list, rt); err != nil {
			return err
		}
	}
	return nil
}

type repomdEntry struct {
	Type         string
	Location     string
	Checksum     string
	OpenChecksum string
	Size         int64
	OpenSize     int64
	Timestamp    int64
}

func (p *Plugin) buildRepodataDir(ctx context.Context, repo *repository.Repository, rootPrefix string, list []cachedRPMFragments, rt *repository.PluginRuntime) error {
	now := time.Now().UTC().Unix()
	count := len(list)

	var primaryBuf, filelistsBuf, otherBuf bytes.Buffer
	fmt.Fprintf(&primaryBuf, `<?xml version="1.0" encoding="UTF-8"?>`+"\n"+
		`<metadata xmlns="http://linux.duke.edu/metadata/common" xmlns:rpm="http://linux.duke.edu/metadata/rpm" packages="%d">`+"\n", count)
	fmt.Fprintf(&filelistsBuf, `<?xml version="1.0" encoding="UTF-8"?>`+"\n"+
		`<filelists xmlns="http://linux.duke.edu/metadata/filelists" packages="%d">`+"\n", count)
	fmt.Fprintf(&otherBuf, `<?xml version="1.0" encoding="UTF-8"?>`+"\n"+
		`<otherdata xmlns="http://linux.duke.edu/metadata/other" packages="%d">`+"\n", count)

	for _, f := range list {
		primaryBuf.WriteString(f.Primary)
		filelistsBuf.WriteString(f.Filelists)
		otherBuf.WriteString(f.Other)
	}
	primaryBuf.WriteString("</metadata>\n")
	filelistsBuf.WriteString("</filelists>\n")
	otherBuf.WriteString("</otherdata>\n")

	repodataPrefix := "repodata"
	if rootPrefix != "" {
		repodataPrefix = path.Join(rootPrefix, "repodata")
	}

	storeXMLGz := func(kind, filename string, raw []byte) (repomdEntry, error) {
		openSum := sha256Hex(raw)
		var gzBuf bytes.Buffer
		gzw := gzip.NewWriter(&gzBuf)
		_, _ = gzw.Write(raw)
		_ = gzw.Close()
		gzBytes := gzBuf.Bytes()
		gzSum := sha256Hex(gzBytes)

		relLoc := "repodata/" + filename
		fullPath := repodataPrefix + "/" + filename
		_, err := rt.Content.PutAsset(ctx, repo, repository.PutAssetRequest{
			Path:             fullPath,
			Kind:             "rpm_metadata",
			ContentType:      "application/gzip",
			Body:             bytes.NewReader(gzBytes),
			CreatedBy:        "system:rpm-indexer",
			InternalMetadata: true,
			SkipMIMECheck:    true,
		})
		if err != nil {
			return repomdEntry{}, err
		}
		return repomdEntry{
			Type:         kind,
			Location:     relLoc,
			Checksum:     gzSum,
			OpenChecksum: openSum,
			Size:         int64(len(gzBytes)),
			OpenSize:     int64(len(raw)),
			Timestamp:    now,
		}, nil
	}

	ePrimary, err := storeXMLGz("primary", "primary.xml.gz", primaryBuf.Bytes())
	if err != nil {
		return err
	}
	eFiles, err := storeXMLGz("filelists", "filelists.xml.gz", filelistsBuf.Bytes())
	if err != nil {
		return err
	}
	eOther, err := storeXMLGz("other", "other.xml.gz", otherBuf.Bytes())
	if err != nil {
		return err
	}

	var md bytes.Buffer
	md.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n")
	md.WriteString(`<repomd xmlns="http://linux.duke.edu/metadata/repo" xmlns:rpm="http://linux.duke.edu/metadata/rpm">` + "\n")
	fmt.Fprintf(&md, "  <revision>%d</revision>\n", now)
	for _, e := range []repomdEntry{ePrimary, eFiles, eOther} {
		fmt.Fprintf(&md, `  <data type="%s">`+"\n", e.Type)
		fmt.Fprintf(&md, `    <checksum type="sha256">%s</checksum>`+"\n", e.Checksum)
		fmt.Fprintf(&md, `    <open-checksum type="sha256">%s</open-checksum>`+"\n", e.OpenChecksum)
		fmt.Fprintf(&md, `    <location href="%s"/>`+"\n", xmlEscape(e.Location))
		fmt.Fprintf(&md, `    <timestamp>%d</timestamp>`+"\n", e.Timestamp)
		fmt.Fprintf(&md, `    <size>%d</size>`+"\n", e.Size)
		fmt.Fprintf(&md, `    <open-size>%d</open-size>`+"\n", e.OpenSize)
		md.WriteString("  </data>\n")
	}
	md.WriteString("</repomd>\n")
	repomdBytes := md.Bytes()

	if _, err := rt.Content.PutAsset(ctx, repo, repository.PutAssetRequest{
		Path:             repodataPrefix + "/repomd.xml",
		Kind:             "rpm_metadata",
		ContentType:      "application/xml",
		Body:             bytes.NewReader(repomdBytes),
		CreatedBy:        "system:rpm-indexer",
		InternalMetadata: true,
		SkipMIMECheck:    true,
	}); err != nil {
		return err
	}

	if repo.Config.RPM != nil && repo.Config.RPM.GPGSign {
		if privKey, passphrase, err := rt.Manager.GetGPGSigningKey(ctx, repo); err == nil && privKey != "" {
			sig, err := gpg.SignDetachedArmoredWithPassphrase(privKey, passphrase, repomdBytes)
			if err != nil {
				return fmt.Errorf("sign repomd.xml.asc: %w", err)
			}
			if _, err := rt.Content.PutAsset(ctx, repo, repository.PutAssetRequest{
				Path:             repodataPrefix + "/repomd.xml.asc",
				Kind:             "rpm_metadata",
				ContentType:      "application/pgp-signature",
				Body:             bytes.NewReader(sig),
				CreatedBy:        "system:rpm-indexer",
				InternalMetadata: true,
				SkipMIMECheck:    true,
			}); err != nil {
				return err
			}
		}
	}
	return nil
}

func sha256Hex(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func xmlEscape(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

func renderDepEntries(deps []Dependency) string {
	var b strings.Builder
	for _, d := range deps {
		if d.Name == "" {
			continue
		}
		fmt.Fprintf(&b, `      <rpm:entry name="%s"`, xmlEscape(d.Name))
		if flagsStr := rpmFlagsToAttr(d.Flags); flagsStr != "" && d.Version != "" {
			epoch, ver, rel := splitEVR(d.Version)
			fmt.Fprintf(&b, ` flags="%s" epoch="%s" ver="%s"`, flagsStr, xmlEscape(epoch), xmlEscape(ver))
			if rel != "" {
				fmt.Fprintf(&b, ` rel="%s"`, xmlEscape(rel))
			}
		}
		b.WriteString("/>\n")
	}
	return b.String()
}

func rpmFlagsToAttr(flags uint32) string {
	lt := flags&0x02 != 0
	gt := flags&0x04 != 0
	eq := flags&0x08 != 0
	switch {
	case lt && eq:
		return "LE"
	case gt && eq:
		return "GE"
	case lt:
		return "LT"
	case gt:
		return "GT"
	case eq:
		return "EQ"
	default:
		return ""
	}
}

func splitEVR(evr string) (epoch, ver, rel string) {
	epoch = "0"
	rest := evr
	if e, r, ok := strings.Cut(rest, ":"); ok {
		epoch = e
		rest = r
	}
	if v, r, ok := strings.Cut(rest, "-"); ok {
		ver = v
		rel = r
	} else {
		ver = rest
	}
	return epoch, ver, rel
}

func renderPrimaryPackage(m *RPMMetadata, relHref string, ab *repository.AssetWithBlob) string {
	var b strings.Builder
	b.WriteString(`<package type="rpm">` + "\n")
	fmt.Fprintf(&b, "  <name>%s</name>\n", xmlEscape(m.Name))
	fmt.Fprintf(&b, "  <arch>%s</arch>\n", xmlEscape(m.Arch))
	fmt.Fprintf(&b, `  <version epoch="%d" ver="%s" rel="%s"/>`+"\n", m.Epoch, xmlEscape(m.Version), xmlEscape(m.Release))
	fmt.Fprintf(&b, `  <checksum type="sha256" pkgid="YES">%s</checksum>`+"\n", ab.Blob.Checksums.SHA256)
	fmt.Fprintf(&b, "  <summary>%s</summary>\n", xmlEscape(m.Summary))
	fmt.Fprintf(&b, "  <description>%s</description>\n", xmlEscape(m.Description))
	fmt.Fprintf(&b, "  <packager>%s</packager>\n", xmlEscape(m.Packager))
	fmt.Fprintf(&b, "  <url>%s</url>\n", xmlEscape(m.URL))
	fmt.Fprintf(&b, `  <time file="%d" build="%d"/>`+"\n", ab.Asset.UpdatedAt.Unix(), m.BuildTime)
	fmt.Fprintf(&b, `  <size package="%d" installed="%d" archive="%d"/>`+"\n", ab.Blob.BlobSize, m.InstalledSize, m.InstalledSize)
	fmt.Fprintf(&b, `  <location href="%s"/>`+"\n", xmlEscape(relHref))
	b.WriteString("  <format>\n")
	fmt.Fprintf(&b, "    <rpm:license>%s</rpm:license>\n", xmlEscape(m.License))
	fmt.Fprintf(&b, "    <rpm:group>%s</rpm:group>\n", xmlEscape(m.Group))
	fmt.Fprintf(&b, "    <rpm:buildhost>%s</rpm:buildhost>\n", xmlEscape(m.BuildHost))
	fmt.Fprintf(&b, "    <rpm:sourcerpm>%s</rpm:sourcerpm>\n", xmlEscape(m.SourceRPM))
	fmt.Fprintf(&b, `    <rpm:header-range start="%d" end="%d"/>`+"\n", m.HeaderStart, m.HeaderEnd)
	if len(m.Provides) > 0 {
		b.WriteString("    <rpm:provides>\n")
		b.WriteString(renderDepEntries(m.Provides))
		b.WriteString("    </rpm:provides>\n")
	}
	if len(m.Requires) > 0 {
		b.WriteString("    <rpm:requires>\n")
		b.WriteString(renderDepEntries(m.Requires))
		b.WriteString("    </rpm:requires>\n")
	}
	b.WriteString("  </format>\n")
	b.WriteString("</package>\n")
	return b.String()
}

func renderFilelistsPackage(m *RPMMetadata, sha256Sum string) string {
	var b strings.Builder
	fmt.Fprintf(&b, `<package pkgid="%s" name="%s" arch="%s">`+"\n", sha256Sum, xmlEscape(m.Name), xmlEscape(m.Arch))
	fmt.Fprintf(&b, `  <version epoch="%d" ver="%s" rel="%s"/>`+"\n", m.Epoch, xmlEscape(m.Version), xmlEscape(m.Release))
	sorted := append([]string(nil), m.Files...)
	sort.Strings(sorted)
	for _, f := range sorted {
		fmt.Fprintf(&b, "  <file>%s</file>\n", xmlEscape(f))
	}
	b.WriteString("</package>\n")
	return b.String()
}

func renderOtherPackage(m *RPMMetadata, sha256Sum string) string {
	var b strings.Builder
	fmt.Fprintf(&b, `<package pkgid="%s" name="%s" arch="%s">`+"\n", sha256Sum, xmlEscape(m.Name), xmlEscape(m.Arch))
	fmt.Fprintf(&b, `  <version epoch="%d" ver="%s" rel="%s"/>`+"\n", m.Epoch, xmlEscape(m.Version), xmlEscape(m.Release))
	for _, c := range m.Changelogs {
		fmt.Fprintf(&b, `  <changelog author="%s" date="%s">%s</changelog>`+"\n",
			xmlEscape(c.Author), strconv.FormatInt(c.Date, 10), xmlEscape(c.Text))
	}
	b.WriteString("</package>\n")
	return b.String()
}

func (p *Plugin) BuildSnippets(baseURL string, repo *repository.Repository, asset *repository.Asset) []repository.Snippet {
	return p.BuildSnippetsWithContext(context.Background(), baseURL, repo, asset, nil)
}

func (p *Plugin) BuildSnippetsWithContext(ctx context.Context, baseURL string, repo *repository.Repository, asset *repository.Asset, rt *repository.PluginRuntime) []repository.Snippet {
	base := strings.TrimRight(baseURL, "/")
	repoURL := fmt.Sprintf("%s/repository/%s", base, repo.Name)
	gpgLine := "gpgcheck=0"
	hasLocalGPG := (repo.Type == repository.TypeHosted ||
		(repo.Type == repository.TypeMirroring && repo.Config.Mirroring != nil && repo.Config.Mirroring.SigningMode == repository.MirrorSignReSign)) &&
		repo.Config.RPM != nil && repo.Config.RPM.GPGSign
	if hasLocalGPG {
		gpgLine = fmt.Sprintf("repo_gpgcheck=1\ngpgcheck=0\ngpgkey=%s/api/v1/repositories/%s/gpg-key", base, repo.Name)
	}
	authLines := ""
	if rt != nil && !repository.CanAnonymousReadRepo(ctx, rt, repo) {
		authLines = "\nusername=<user>\npassword=<token>"
	}

	subpaths := []string{""}
	if repo.Type == repository.TypeProxy {
		subpaths = p.resolveProxySubpaths(ctx, repo, rt)
	}

	var repoSections []string
	usedIDs := make(map[string]int)
	for _, sp := range subpaths {
		cleanSP := strings.Trim(sp, "/")
		secID := repo.Name
		secTitle := fmt.Sprintf("Artifact Registry - %s", repo.Name)
		baseURLVal := repoURL + "/"
		if cleanSP != "" {
			suffix := sanitizeRepoSectionSuffix(path.Base(cleanSP))
			if suffix != "" {
				secID = repo.Name + "-" + suffix
			}
			secTitle = fmt.Sprintf("Artifact Registry - %s (%s)", repo.Name, cleanSP)
			baseURLVal = fmt.Sprintf("%s/%s/", repoURL, cleanSP)
		}
		usedIDs[secID]++
		if usedIDs[secID] > 1 {
			secID = fmt.Sprintf("%s-%d", secID, usedIDs[secID])
		}
		repoSections = append(repoSections, fmt.Sprintf("[%s]\nname=%s\nbaseurl=%s\nenabled=1\n%s%s",
			secID, secTitle, baseURLVal, gpgLine, authLines))
	}
	repoFileBody := strings.Join(repoSections, "\n\n")

	out := []repository.Snippet{
		{
			Title:    "Подключить RPM-репозиторий в ОС (YUM / DNF)",
			Language: "bash",
			Command: fmt.Sprintf("sudo tee /etc/yum.repos.d/%s.repo <<'EOF'\n%s\nEOF\nsudo dnf makecache",
				repo.Name, repoFileBody),
		},
		{
			Title:    "Содержимое файла /etc/yum.repos.d/" + repo.Name + ".repo",
			Language: "ini",
			Command:  repoFileBody,
		},
	}
	if repo.Type == repository.TypeHosted {
		out = append(out, repository.Snippet{
			Title:    "Загрузить .rpm-пакет (curl PUT)",
			Language: "bash",
			Command:  fmt.Sprintf("curl -u <user>:<token> --upload-file ./package.rpm %s/package.rpm", repoURL),
		})
	}
	if asset != nil && strings.HasSuffix(asset.Path, ".rpm") {
		if pkg, _ := asset.Attributes["rpm.name"].(string); pkg != "" {
			out = append(out, repository.Snippet{
				Title:    "Установить пакет через dnf",
				Language: "bash",
				Command:  fmt.Sprintf("sudo dnf install -y %s", pkg),
			})
		}
	}
	return out
}

func parseRPMRepomdSubpath(assetPath string) (string, bool) {
	p := strings.TrimLeft(strings.TrimSpace(assetPath), "/")
	if p == "repodata/repomd.xml" {
		return "", true
	}
	if strings.HasSuffix(p, "/repodata/repomd.xml") {
		return strings.Trim(strings.TrimSuffix(p, "/repodata/repomd.xml"), "/"), true
	}
	return "", false
}

func (p *Plugin) recordProxyRepomdPath(ctx context.Context, repo *repository.Repository, assetPath string, rt *repository.PluginRuntime) {
	if rt == nil || rt.Manager == nil {
		return
	}
	sp, ok := parseRPMRepomdSubpath(assetPath)
	if !ok {
		return
	}
	key := sp
	if key == "" {
		key = "_root"
	}
	_ = rt.Manager.SetKV(ctx, repo.ID, kvCategoryProxySources, key, sp)
}

func (p *Plugin) resolveProxySubpaths(ctx context.Context, repo *repository.Repository, rt *repository.PluginRuntime) []string {
	if repo.Config.RPM != nil {
		if explicit := repository.NormalizeSubpaths(repo.Config.RPM.Subpaths); len(explicit) > 0 {
			return explicit
		}
	}
	if rt == nil || rt.Manager == nil {
		return []string{""}
	}
	if entries, err := rt.Manager.ListKV(ctx, repo.ID, kvCategoryProxySources); err == nil && len(entries) > 0 {
		out := make([]string, 0, len(entries))
		for _, e := range entries {
			out = append(out, strings.Trim(e.Value, "/"))
		}
		sort.Strings(out)
		return out
	}
	if rt.Content == nil {
		return []string{""}
	}
	assets, err := rt.Content.ListAssetsByRepo(ctx, repo.ID, "rpm_metadata", "")
	if err != nil {
		return []string{""}
	}
	seen := make(map[string]struct{})
	var out []string
	for _, a := range assets {
		sp, ok := parseRPMRepomdSubpath(a.Asset.Path)
		if !ok {
			continue
		}
		if _, dup := seen[sp]; dup {
			continue
		}
		seen[sp] = struct{}{}
		key := sp
		if key == "" {
			key = "_root"
		}
		_ = rt.Manager.SetKV(ctx, repo.ID, kvCategoryProxySources, key, sp)
		out = append(out, sp)
	}
	if len(out) == 0 {
		return []string{""}
	}
	sort.Strings(out)
	return out
}

func sanitizeRepoSectionSuffix(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		}
	}
	return strings.Trim(b.String(), "-_")
}
