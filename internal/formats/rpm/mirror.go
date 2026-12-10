package rpm

import (
	"bytes"
	"compress/bzip2"
	"compress/gzip"
	"context"
	"crypto/sha1" //nolint:gosec // требуется для обратной совместимости со старыми RPM-репозиториями (repomd.xml checksum type=sha/sha1)
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"strings"

	"artifact-registry/internal/gpg"
	"artifact-registry/internal/mirror"
	"artifact-registry/internal/repository"

	"github.com/klauspost/compress/zstd"
	"github.com/ulikunitz/xz"
)

// MirrorDriver реализует зеркалирование RPM-репозиториев (repomd.xml + primary.xml).
type MirrorDriver struct {
	rt *repository.PluginRuntime
}

func NewMirrorDriver(rt *repository.PluginRuntime) *MirrorDriver {
	return &MirrorDriver{rt: rt}
}

func (d *MirrorDriver) Format() string { return FormatName }

type repomdXML struct {
	Data []repomdDataXML `xml:"data"`
}

type repomdDataXML struct {
	Type     string `xml:"type,attr"`
	Checksum struct {
		Type  string `xml:"type,attr"`
		Value string `xml:",chardata"`
	} `xml:"checksum"`
	Location struct {
		Href string `xml:"href,attr"`
	} `xml:"location"`
	Size int64 `xml:"size"`
}

type primaryPkgXML struct {
	Type    string `xml:"type,attr"`
	Name    string `xml:"name"`
	Arch    string `xml:"arch"`
	Version struct {
		Epoch string `xml:"epoch,attr"`
		Ver   string `xml:"ver,attr"`
		Rel   string `xml:"rel,attr"`
	} `xml:"version"`
	Checksum struct {
		Type  string `xml:"type,attr"`
		Value string `xml:",chardata"`
	} `xml:"checksum"`
	Summary     string `xml:"summary"`
	Description string `xml:"description"`
	Size        struct {
		Package int64 `xml:"package,attr"`
	} `xml:"size"`
	Location struct {
		Href string `xml:"href,attr"`
	} `xml:"location"`
}

func (d *MirrorDriver) Discover(ctx context.Context, repo *repository.Repository, fetcher *mirror.Fetcher) (*mirror.DiscoveryResult, error) {
	cfg := repo.Config.Mirroring
	if cfg.VerifyUpstreamGPG && strings.TrimSpace(cfg.UpstreamGPGKey) == "" {
		return nil, fmt.Errorf("%w: включена проверка подписи upstream (verify_upstream_gpg), но не задан публичный GPG-ключ", mirror.ErrUpstreamGPGVerifyFailed)
	}
	if !cfg.VerifyUpstreamGPG && d.rt != nil && d.rt.Logger != nil {
		d.rt.Logger.Warn("rpm mirror sync running without upstream GPG verification", "repo", repo.Name, "remote_url", cfg.RemoteURL)
	}
	baseURL := strings.TrimRight(cfg.RemoteURL, "/")

	repomdURL := baseURL + "/repodata/repomd.xml"
	repomdRaw, _, err := fetcher.FetchBytes(ctx, repomdURL)
	if err != nil {
		return nil, fmt.Errorf("fetch repodata/repomd.xml: %w", err)
	}

	var repomdAsc []byte
	if cfg.VerifyUpstreamGPG && strings.TrimSpace(cfg.UpstreamGPGKey) != "" {
		ascRaw, _, ascErr := fetcher.FetchBytes(ctx, baseURL+"/repodata/repomd.xml.asc")
		if ascErr != nil {
			return nil, fmt.Errorf("%w: не удалось загрузить repodata/repomd.xml.asc: %v", mirror.ErrUpstreamGPGVerifyFailed, ascErr)
		}
		if verr := gpg.VerifyDetachedArmored(cfg.UpstreamGPGKey, repomdRaw, ascRaw); verr != nil {
			return nil, fmt.Errorf("%w: %v", mirror.ErrUpstreamGPGVerifyFailed, verr)
		}
		repomdAsc = ascRaw
	} else if cfg.SigningMode == repository.MirrorSignUpstreamVerbatim {
		if ascRaw, _, ascErr := fetcher.FetchBytes(ctx, baseURL+"/repodata/repomd.xml.asc"); ascErr == nil {
			repomdAsc = ascRaw
		}
	}

	var md repomdXML
	if err := xml.Unmarshal(repomdRaw, &md); err != nil {
		return nil, fmt.Errorf("parse repomd.xml: %w", err)
	}

	var (
		primaryHref  string
		primaryEntry repomdDataXML
	)
	for _, entry := range md.Data {
		if entry.Type == "primary" && entry.Location.Href != "" {
			primaryHref = strings.TrimLeft(entry.Location.Href, "/")
			primaryEntry = entry
			break
		}
	}
	if primaryHref == "" {
		return nil, fmt.Errorf("repomd.xml не содержит секцию primary")
	}

	primaryRaw, primaryCT, err := fetcher.FetchBytes(ctx, baseURL+"/"+primaryHref)
	if err != nil {
		return nil, fmt.Errorf("fetch %s: %w", primaryHref, err)
	}
	if verr := verifyRepomdChecksum(primaryEntry, primaryRaw, cfg.VerifyUpstreamGPG); verr != nil {
		return nil, verr
	}

	reader, cleanup, err := openCompressedReader(primaryHref, primaryRaw)
	if err != nil {
		return nil, fmt.Errorf("decompress %s: %w", primaryHref, err)
	}
	defer cleanup()

	rawPackages, err := streamParsePrimaryXML(reader, baseURL)
	if err != nil {
		return nil, fmt.Errorf("parse primary.xml: %w", err)
	}

	kept, filteredOut := mirror.FilterPackages(rawPackages, cfg)
	res := &mirror.DiscoveryResult{
		Packages:         kept,
		TotalRawPackages: len(rawPackages),
		FilteredOut:      filteredOut,
	}

	if cfg.SigningMode == repository.MirrorSignUpstreamVerbatim {
		metaFiles := make([]mirror.MetadataFile, 0, len(md.Data)+2)
		for _, entry := range md.Data {
			href := strings.TrimLeft(entry.Location.Href, "/")
			if href == "" {
				continue
			}
			cleanHref, normErr := repository.NormalizeAssetPath(href)
			if normErr != nil || cleanHref == "" {
				continue
			}
			var data []byte
			var ct string
			if href == primaryHref {
				data = primaryRaw
				ct = primaryCT
			} else {
				fetched, fct, ferr := fetcher.FetchBytes(ctx, baseURL+"/"+href)
				if ferr != nil {
					return nil, fmt.Errorf("fetch upstream metadata %s: %w", href, ferr)
				}
				if verr := verifyRepomdChecksum(entry, fetched, cfg.VerifyUpstreamGPG); verr != nil {
					return nil, verr
				}
				data = fetched
				ct = fct
			}
			if ct == "" {
				ct = "application/octet-stream"
			}
			metaFiles = append(metaFiles, mirror.MetadataFile{
				Path:        cleanHref,
				Data:        data,
				ContentType: ct,
				Kind:        "rpm_metadata",
			})
		}
		// repomd.xml и repomd.xml.asc записываем последними для атомарного переключения клиентов
		metaFiles = append(metaFiles, mirror.MetadataFile{
			Path:        "repodata/repomd.xml",
			Data:        repomdRaw,
			ContentType: "application/xml",
			Kind:        "rpm_metadata",
		})
		if len(repomdAsc) > 0 {
			metaFiles = append(metaFiles, mirror.MetadataFile{
				Path:        "repodata/repomd.xml.asc",
				Data:        repomdAsc,
				ContentType: "application/pgp-signature",
				Kind:        "rpm_metadata",
			})
		}
		res.MetadataFiles = metaFiles
	}

	return res, nil
}

func verifyRepomdChecksum(entry repomdDataXML, data []byte, requireChecksum bool) error {
	expected := strings.ToLower(strings.TrimSpace(entry.Checksum.Value))
	csType := strings.ToLower(strings.TrimSpace(entry.Checksum.Type))
	if expected == "" {
		if requireChecksum {
			return fmt.Errorf("%w: в repomd.xml отсутствует контрольная сумма для %s", mirror.ErrChecksumMismatch, entry.Location.Href)
		}
		return nil
	}
	var got string
	switch csType {
	case "sha256", "":
		sum := sha256.Sum256(data)
		got = hex.EncodeToString(sum[:])
	case "sha512":
		sum := sha512.Sum512(data)
		got = hex.EncodeToString(sum[:])
	case "sha", "sha1":
		sum := sha1.Sum(data) //nolint:gosec // поддержка legacy repomd.xml
		got = hex.EncodeToString(sum[:])
	default:
		return fmt.Errorf("%w: неподдерживаемый тип контрольной суммы %q для %s", mirror.ErrChecksumMismatch, csType, entry.Location.Href)
	}
	if !strings.EqualFold(got, expected) {
		return fmt.Errorf("%w: контрольная сумма %s (%s) не совпадает (ожидалось %s, получено %s)", mirror.ErrChecksumMismatch, entry.Location.Href, csType, expected, got)
	}
	return nil
}

func openCompressedReader(filename string, raw []byte) (io.Reader, func(), error) {
	lower := strings.ToLower(filename)
	switch {
	case strings.HasSuffix(lower, ".gz"):
		gr, err := gzip.NewReader(bytes.NewReader(raw))
		if err != nil {
			return nil, func() {}, err
		}
		return gr, func() { _ = gr.Close() }, nil
	case strings.HasSuffix(lower, ".zst") || strings.HasSuffix(lower, ".zstd"):
		zr, err := zstd.NewReader(bytes.NewReader(raw))
		if err != nil {
			return nil, func() {}, err
		}
		return zr, func() { zr.Close() }, nil
	case strings.HasSuffix(lower, ".xz"):
		xr, err := xz.NewReader(bytes.NewReader(raw))
		if err != nil {
			return nil, func() {}, err
		}
		return xr, func() {}, nil
	case strings.HasSuffix(lower, ".bz2"):
		return bzip2.NewReader(bytes.NewReader(raw)), func() {}, nil
	default:
		return bytes.NewReader(raw), func() {}, nil
	}
}

const (
	maxPrimaryXMLDecompressedBytes int64 = 512 << 20 // 512 MiB защита от decompression bomb
	maxPrimaryXMLEntries                 = 500_000
)

func streamParsePrimaryXML(r io.Reader, baseURL string) ([]mirror.PackageEntry, error) {
	return streamParsePrimaryXMLWithLimits(r, baseURL, maxPrimaryXMLDecompressedBytes, maxPrimaryXMLEntries)
}

func streamParsePrimaryXMLWithLimits(r io.Reader, baseURL string, maxBytes int64, maxEntries int) ([]mirror.PackageEntry, error) {
	limited := repository.NewLimitedUploadReader(r, maxBytes)
	dec := xml.NewDecoder(limited)
	var out []mirror.PackageEntry
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		se, ok := tok.(xml.StartElement)
		if !ok || se.Name.Local != "package" {
			continue
		}
		if len(out) >= maxEntries {
			return nil, fmt.Errorf("primary.xml exceeds maximum entries limit (%d)", maxEntries)
		}
		var pkg primaryPkgXML
		if err := dec.DecodeElement(&pkg, &se); err != nil {
			return nil, err
		}
		rawHref := strings.TrimLeft(strings.TrimSpace(pkg.Location.Href), "/")
		if rawHref == "" {
			continue
		}
		cleanPath, normErr := repository.NormalizeAssetPath(rawHref)
		if normErr != nil || cleanPath == "" {
			continue
		}
		fullVer := pkg.Version.Ver
		if pkg.Version.Rel != "" {
			fullVer = fullVer + "-" + pkg.Version.Rel
		}
		if pkg.Version.Epoch != "" && pkg.Version.Epoch != "0" {
			fullVer = pkg.Version.Epoch + ":" + fullVer
		}

		var sha256Sum, sha1Sum string
		csVal := strings.ToLower(strings.TrimSpace(pkg.Checksum.Value))
		switch strings.ToLower(strings.TrimSpace(pkg.Checksum.Type)) {
		case "sha256":
			sha256Sum = csVal
		case "sha", "sha1":
			sha1Sum = csVal
		}

		out = append(out, mirror.PackageEntry{
			Path:        cleanPath,
			RemoteURL:   baseURL + "/" + rawHref,
			Kind:        "rpm",
			ContentType: "application/x-rpm",
			SHA256:      sha256Sum,
			SHA1:        sha1Sum,
			Size:        pkg.Size.Package,
			Name:        pkg.Name,
			Version:     fullVer,
			Arch:        pkg.Arch,
			Coord: &repository.ComponentCoord{
				Namespace: pkg.Arch,
				Name:      pkg.Name,
				Version:   fullVer,
				Kind:      "rpm",
				Attributes: map[string]any{
					"arch":        pkg.Arch,
					"epoch":       pkg.Version.Epoch,
					"release":     pkg.Version.Rel,
					"summary":     pkg.Summary,
					"description": pkg.Description,
				},
			},
			Attributes: map[string]any{
				"rpm.name":    pkg.Name,
				"rpm.version": pkg.Version.Ver,
				"rpm.release": pkg.Version.Rel,
				"rpm.epoch":   pkg.Version.Epoch,
				"rpm.arch":    pkg.Arch,
			},
		})
	}
	return out, nil
}

func (d *MirrorDriver) ParseDownloadedPackage(_ context.Context, _ *repository.Repository, entry mirror.PackageEntry, filePath string) (*repository.ComponentCoord, map[string]any, any, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return entry.Coord, entry.Attributes, nil, err
	}
	defer func() { _ = f.Close() }()

	meta, err := ParseRPM(f)
	if err != nil {
		return entry.Coord, entry.Attributes, nil, nil
	}
	fullVer := meta.FullVersion()
	coord := &repository.ComponentCoord{
		Namespace: meta.Arch,
		Name:      meta.Name,
		Version:   fullVer,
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
	}
	attrs := map[string]any{
		"rpm.name":    meta.Name,
		"rpm.version": meta.Version,
		"rpm.release": meta.Release,
		"rpm.epoch":   meta.Epoch,
		"rpm.arch":    meta.Arch,
	}
	return coord, attrs, meta, nil
}

func (d *MirrorDriver) OnPackageStored(ctx context.Context, repo *repository.Repository, entry mirror.PackageEntry, ab *repository.AssetWithBlob, parsedMeta any) error {
	if repo.Config.Mirroring == nil || repo.Config.Mirroring.SigningMode != repository.MirrorSignReSign {
		return nil
	}
	meta, _ := parsedMeta.(*RPMMetadata)
	if meta == nil {
		// Fallback на метаданные из primary.xml, если заголовок RPM нестандартный
		ver, _ := entry.Attributes["rpm.version"].(string)
		rel, _ := entry.Attributes["rpm.release"].(string)
		if ver == "" {
			ver = entry.Version
		}
		meta = &RPMMetadata{
			Name:    entry.Name,
			Version: ver,
			Release: rel,
			Arch:    entry.Arch,
		}
	}
	depth := 0
	if repo.Config.RPM != nil {
		depth = repo.Config.RPM.RepodataDepth
	}
	rootPrefix, relHref := splitByDepth(entry.Path, depth)
	frags := cachedRPMFragments{
		RootPrefix: rootPrefix,
		Primary:    renderPrimaryPackage(meta, relHref, ab),
		Filelists:  renderFilelistsPackage(meta, ab.Blob.Checksums.SHA256),
		Other:      renderOtherPackage(meta, ab.Blob.Checksums.SHA256),
	}
	rawKV, _ := json.Marshal(frags)
	return d.rt.Manager.SetKV(ctx, repo.ID, kvCategoryXML, entry.Path, string(rawKV))
}
