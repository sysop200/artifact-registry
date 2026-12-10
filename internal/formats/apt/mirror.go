package apt

import (
	"bufio"
	"bytes"
	"compress/bzip2"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"artifact-registry/internal/gpg"
	"artifact-registry/internal/mirror"
	"artifact-registry/internal/repository"

	"github.com/ulikunitz/xz"
)

// MirrorDriver реализует зеркалирование APT/DEB-репозиториев (InRelease/Release + Packages).
type MirrorDriver struct {
	rt *repository.PluginRuntime
}

func NewMirrorDriver(rt *repository.PluginRuntime) *MirrorDriver {
	return &MirrorDriver{rt: rt}
}

func (d *MirrorDriver) Format() string { return FormatName }

type parsedRelease struct {
	Codename      string
	Suite         string
	Components    []string
	Architectures []string
	Files         map[string]string // relPath (relative to dists/<dist>/) -> sha256 (if available)
}

func (d *MirrorDriver) Discover(ctx context.Context, repo *repository.Repository, fetcher *mirror.Fetcher) (*mirror.DiscoveryResult, error) {
	cfg := repo.Config.Mirroring
	if cfg.VerifyUpstreamGPG && strings.TrimSpace(cfg.UpstreamGPGKey) == "" {
		return nil, fmt.Errorf("%w: включена проверка подписи upstream (verify_upstream_gpg), но не задан публичный GPG-ключ", mirror.ErrUpstreamGPGVerifyFailed)
	}
	if !cfg.VerifyUpstreamGPG && d.rt != nil && d.rt.Logger != nil {
		d.rt.Logger.Warn("apt mirror sync running without upstream GPG verification", "repo", repo.Name, "remote_url", cfg.RemoteURL)
	}
	baseURL := strings.TrimRight(cfg.RemoteURL, "/")

	dist := "stable"
	defaultComp := "main"
	if repo.Config.APT != nil {
		if strings.TrimSpace(repo.Config.APT.Distribution) != "" {
			dist = strings.TrimSpace(repo.Config.APT.Distribution)
		}
		if strings.TrimSpace(repo.Config.APT.Component) != "" {
			defaultComp = strings.TrimSpace(repo.Config.APT.Component)
		}
	}

	distPrefix := fmt.Sprintf("dists/%s", dist)
	var (
		inReleaseRaw  []byte
		releaseRaw    []byte
		releaseGPGRaw []byte
		releaseBody   string
	)

	// Пробуем InRelease, иначе fallback на Release + Release.gpg
	if raw, _, err := fetcher.FetchBytes(ctx, baseURL+"/"+distPrefix+"/InRelease"); err == nil {
		inReleaseRaw = raw
		if cfg.VerifyUpstreamGPG && strings.TrimSpace(cfg.UpstreamGPGKey) != "" {
			clearText, verr := gpg.VerifyCleartext(cfg.UpstreamGPGKey, raw)
			if verr != nil {
				return nil, fmt.Errorf("%w: проверка InRelease: %v", mirror.ErrUpstreamGPGVerifyFailed, verr)
			}
			releaseBody = string(clearText)
		} else {
			releaseBody = stripClearsignEnvelope(string(raw))
		}
		// В режиме upstream_verbatim подтягиваем также Release и Release.gpg (если есть)
		if cfg.SigningMode == repository.MirrorSignUpstreamVerbatim {
			if r, _, err := fetcher.FetchBytes(ctx, baseURL+"/"+distPrefix+"/Release"); err == nil {
				releaseRaw = r
			}
			if g, _, err := fetcher.FetchBytes(ctx, baseURL+"/"+distPrefix+"/Release.gpg"); err == nil {
				releaseGPGRaw = g
			}
		}
	} else {
		raw, _, rerr := fetcher.FetchBytes(ctx, baseURL+"/"+distPrefix+"/Release")
		if rerr != nil {
			return nil, fmt.Errorf("fetch %s/InRelease и %s/Release: %w", distPrefix, distPrefix, rerr)
		}
		releaseRaw = raw
		releaseBody = string(raw)
		if cfg.VerifyUpstreamGPG && strings.TrimSpace(cfg.UpstreamGPGKey) != "" {
			gRaw, _, gerr := fetcher.FetchBytes(ctx, baseURL+"/"+distPrefix+"/Release.gpg")
			if gerr != nil {
				return nil, fmt.Errorf("%w: не удалось загрузить Release.gpg: %v", mirror.ErrUpstreamGPGVerifyFailed, gerr)
			}
			if verr := gpg.VerifyDetachedArmored(cfg.UpstreamGPGKey, releaseRaw, gRaw); verr != nil {
				return nil, fmt.Errorf("%w: проверка Release.gpg: %v", mirror.ErrUpstreamGPGVerifyFailed, verr)
			}
			releaseGPGRaw = gRaw
		} else if cfg.SigningMode == repository.MirrorSignUpstreamVerbatim {
			if gRaw, _, gerr := fetcher.FetchBytes(ctx, baseURL+"/"+distPrefix+"/Release.gpg"); gerr == nil {
				releaseGPGRaw = gRaw
			}
		}
	}

	rel := parseReleaseFile(releaseBody)

	// Определяем целевые компоненты
	components := normalizeList(cfg.Components)
	if len(components) == 0 {
		if len(rel.Components) > 0 {
			components = rel.Components
		} else {
			components = []string{defaultComp}
		}
	}

	// Определяем целевые архитектуры
	arches := normalizeList(cfg.Architectures)
	if len(arches) == 0 {
		if len(rel.Architectures) > 0 {
			arches = rel.Architectures
		} else {
			arches = []string{"amd64"}
		}
	}

	seenPaths := make(map[string]struct{})
	rawPackages := make([]mirror.PackageEntry, 0, 256)
	var metaFiles []mirror.MetadataFile
	fetchedMetaPaths := make(map[string]struct{})

	for _, comp := range components {
		for _, arch := range arches {
			relBase := fmt.Sprintf("%s/binary-%s/Packages", comp, arch)
			candidates := []string{relBase + ".xz", relBase + ".gz", relBase + ".bz2", relBase}

			var (
				chosenPath string
				chosenRaw  []byte
				chosenCT   string
			)
			for _, cand := range candidates {
				var expectedSHA string
				if len(rel.Files) > 0 {
					var listed bool
					expectedSHA, listed = rel.Files[cand]
					if !listed {
						continue
					}
				}
				raw, ct, err := fetcher.FetchBytes(ctx, baseURL+"/"+distPrefix+"/"+cand)
				if err == nil {
					if verr := verifyAPTFileSHA256(cand, raw, expectedSHA, cfg.VerifyUpstreamGPG); verr != nil {
						return nil, verr
					}
					chosenPath = cand
					chosenRaw = raw
					chosenCT = ct
					break
				}
			}
			if chosenPath == "" {
				continue
			}

			r, cleanup, err := openAPTCompressedReader(chosenPath, chosenRaw)
			if err != nil {
				return nil, fmt.Errorf("decompress %s: %w", chosenPath, err)
			}
			pkgs, perr := streamParsePackagesIndex(r, baseURL, comp)
			cleanup()
			if perr != nil {
				return nil, fmt.Errorf("parse %s: %w", chosenPath, perr)
			}
			for _, pkg := range pkgs {
				if _, dup := seenPaths[pkg.Path]; dup {
					continue
				}
				seenPaths[pkg.Path] = struct{}{}
				rawPackages = append(rawPackages, pkg)
			}

			if cfg.SigningMode == repository.MirrorSignUpstreamVerbatim {
				// Сохраняем выбранный Packages* и все остальные доступные варианты сжатия из Release
				addMeta := func(relFile string, data []byte, ct string) {
					full := distPrefix + "/" + relFile
					if _, dup := fetchedMetaPaths[full]; dup {
						return
					}
					fetchedMetaPaths[full] = struct{}{}
					if ct == "" {
						ct = "application/octet-stream"
					}
					metaFiles = append(metaFiles, mirror.MetadataFile{
						Path:        full,
						Data:        data,
						ContentType: ct,
						Kind:        "apt_metadata",
					})
				}
				addMeta(chosenPath, chosenRaw, chosenCT)
				for _, cand := range candidates {
					if cand == chosenPath {
						continue
					}
					var expectedSHA string
					if len(rel.Files) > 0 {
						var listed bool
						expectedSHA, listed = rel.Files[cand]
						if !listed {
							continue
						}
					}
					if raw, ct, err := fetcher.FetchBytes(ctx, baseURL+"/"+distPrefix+"/"+cand); err == nil {
						if verr := verifyAPTFileSHA256(cand, raw, expectedSHA, cfg.VerifyUpstreamGPG); verr != nil {
							return nil, verr
						}
						addMeta(cand, raw, ct)
					}
				}
			}
		}
	}

	if cfg.SigningMode == repository.MirrorSignUpstreamVerbatim {
		if len(releaseRaw) > 0 {
			metaFiles = append(metaFiles, mirror.MetadataFile{
				Path:        distPrefix + "/Release",
				Data:        releaseRaw,
				ContentType: "text/plain; charset=utf-8",
				Kind:        "apt_metadata",
			})
		}
		if len(releaseGPGRaw) > 0 {
			metaFiles = append(metaFiles, mirror.MetadataFile{
				Path:        distPrefix + "/Release.gpg",
				Data:        releaseGPGRaw,
				ContentType: "application/pgp-signature",
				Kind:        "apt_metadata",
			})
		}
		if len(inReleaseRaw) > 0 {
			metaFiles = append(metaFiles, mirror.MetadataFile{
				Path:        distPrefix + "/InRelease",
				Data:        inReleaseRaw,
				ContentType: "text/plain; charset=utf-8",
				Kind:        "apt_metadata",
			})
		}
	}

	kept, filteredOut := mirror.FilterPackages(rawPackages, cfg)
	return &mirror.DiscoveryResult{
		Packages:         kept,
		MetadataFiles:    metaFiles,
		TotalRawPackages: len(rawPackages),
		FilteredOut:      filteredOut,
	}, nil
}

func verifyAPTFileSHA256(relPath string, raw []byte, expectedHex string, requireChecksum bool) error {
	expectedHex = strings.ToLower(strings.TrimSpace(expectedHex))
	if expectedHex == "" {
		if requireChecksum {
			return fmt.Errorf("%w: в Release отсутствует SHA-256 контрольная сумма для %s", mirror.ErrChecksumMismatch, relPath)
		}
		return nil
	}
	sum := sha256.Sum256(raw)
	got := hex.EncodeToString(sum[:])
	if !strings.EqualFold(got, expectedHex) {
		return fmt.Errorf("%w: контрольная сумма %s не совпадает (ожидалось sha256=%s, получено %s)", mirror.ErrChecksumMismatch, relPath, expectedHex, got)
	}
	return nil
}

func stripClearsignEnvelope(raw string) string {
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	var out []string
	inHeader := false
	started := false
	for _, line := range lines {
		if strings.HasPrefix(line, "-----BEGIN PGP SIGNED MESSAGE-----") {
			inHeader = true
			continue
		}
		if inHeader {
			if strings.TrimSpace(line) == "" {
				inHeader = false
				started = true
			}
			continue
		}
		if strings.HasPrefix(line, "-----BEGIN PGP SIGNATURE-----") {
			break
		}
		if started {
			out = append(out, strings.TrimPrefix(line, "- "))
		}
	}
	if len(out) == 0 {
		return raw
	}
	return strings.Join(out, "\n")
}

func parseReleaseFile(body string) parsedRelease {
	res := parsedRelease{
		Files: make(map[string]string),
	}
	section := ""
	scanner := bufio.NewScanner(strings.NewReader(body))
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			section = ""
			continue
		}
		if strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") {
			fields := strings.Fields(line)
			if len(fields) >= 3 && (section == "SHA256" || section == "SHA1" || section == "MD5Sum") {
				relPath := strings.TrimLeft(fields[2], "/")
				if section == "SHA256" {
					res.Files[relPath] = strings.ToLower(fields[0])
				} else if _, exists := res.Files[relPath]; !exists {
					res.Files[relPath] = ""
				}
			}
			continue
		}
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		switch k {
		case "Codename":
			res.Codename = v
			section = ""
		case "Suite":
			res.Suite = v
			section = ""
		case "Components":
			res.Components = strings.Fields(v)
			section = ""
		case "Architectures":
			res.Architectures = strings.Fields(v)
			section = ""
		case "SHA256", "SHA1", "MD5Sum":
			section = k
		default:
			section = ""
		}
	}
	return res
}

func normalizeList(items []string) []string {
	out := make([]string, 0, len(items))
	seen := make(map[string]struct{}, len(items))
	for _, it := range items {
		it = strings.TrimSpace(it)
		if it == "" {
			continue
		}
		if _, dup := seen[it]; dup {
			continue
		}
		seen[it] = struct{}{}
		out = append(out, it)
	}
	return out
}

func openAPTCompressedReader(filename string, raw []byte) (io.Reader, func(), error) {
	lower := strings.ToLower(filename)
	switch {
	case strings.HasSuffix(lower, ".xz"):
		xr, err := xz.NewReader(bytes.NewReader(raw))
		if err != nil {
			return nil, func() {}, err
		}
		return xr, func() {}, nil
	case strings.HasSuffix(lower, ".gz"):
		gr, err := gzip.NewReader(bytes.NewReader(raw))
		if err != nil {
			return nil, func() {}, err
		}
		return gr, func() { _ = gr.Close() }, nil
	case strings.HasSuffix(lower, ".bz2"):
		return bzip2.NewReader(bytes.NewReader(raw)), func() {}, nil
	default:
		return bytes.NewReader(raw), func() {}, nil
	}
}

func streamParsePackagesIndex(r io.Reader, baseURL, component string) ([]mirror.PackageEntry, error) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)

	var out []mirror.PackageEntry
	fields := make(map[string]string)
	var rawLines []string
	lastKey := ""

	flushStanza := func() {
		if len(fields) == 0 {
			return
		}
		rawFile := strings.TrimLeft(strings.TrimSpace(fields["Filename"]), "/")
		pkgName := strings.TrimSpace(fields["Package"])
		ver := strings.TrimSpace(fields["Version"])
		arch := strings.TrimSpace(fields["Architecture"])
		if rawFile != "" && pkgName != "" {
			if cleanPath, err := repository.NormalizeAssetPath(rawFile); err == nil && cleanPath != "" {
				sz, _ := strconv.ParseInt(strings.TrimSpace(fields["Size"]), 10, 64)
				sha256Sum := strings.ToLower(strings.TrimSpace(fields["SHA256"]))
				sha1Sum := strings.ToLower(strings.TrimSpace(fields["SHA1"]))

				// Собираем очищенную control-часть (без Filename/Size/MD5sum/SHA1/SHA256/SHA512) для re_sign
				var ctrlLines []string
				skipKeys := map[string]bool{
					"filename": true, "size": true, "md5sum": true,
					"sha1": true, "sha256": true, "sha512": true,
				}
				skipContinuation := false
				for _, rl := range rawLines {
					if strings.HasPrefix(rl, " ") || strings.HasPrefix(rl, "\t") {
						if !skipContinuation {
							ctrlLines = append(ctrlLines, rl)
						}
						continue
					}
					k, _, ok := strings.Cut(rl, ":")
					if ok && skipKeys[strings.ToLower(strings.TrimSpace(k))] {
						skipContinuation = true
						continue
					}
					skipContinuation = false
					ctrlLines = append(ctrlLines, rl)
				}

				out = append(out, mirror.PackageEntry{
					Path:        cleanPath,
					RemoteURL:   baseURL + "/" + rawFile,
					Kind:        "deb",
					ContentType: "application/vnd.debian.binary-package",
					SHA256:      sha256Sum,
					SHA1:        sha1Sum,
					Size:        sz,
					Name:        pkgName,
					Version:     ver,
					Arch:        arch,
					Component:   component,
					Coord: &repository.ComponentCoord{
						Namespace: arch,
						Name:      pkgName,
						Version:   ver,
						Kind:      "deb",
						Attributes: map[string]any{
							"architecture": arch,
							"component":    component,
							"section":      fields["Section"],
							"priority":     fields["Priority"],
							"maintainer":   fields["Maintainer"],
							"depends":      fields["Depends"],
							"description":  fields["Description"],
						},
					},
					Attributes: map[string]any{
						"apt.package":      pkgName,
						"apt.version":      ver,
						"apt.architecture": arch,
						"apt.component":    component,
						"apt.raw_control":  strings.Join(ctrlLines, "\n"),
					},
				})
			}
		}
		fields = make(map[string]string)
		rawLines = nil
		lastKey = ""
	}

	for scanner.Scan() {
		line := scanner.Text()
		if strings.TrimSpace(line) == "" {
			flushStanza()
			continue
		}
		rawLines = append(rawLines, line)
		if strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") {
			if lastKey != "" {
				fields[lastKey] = fields[lastKey] + "\n" + line
			}
			continue
		}
		if k, v, ok := strings.Cut(line, ":"); ok {
			lastKey = strings.TrimSpace(k)
			fields[lastKey] = strings.TrimSpace(v)
		}
	}
	flushStanza()
	return out, scanner.Err()
}

func (d *MirrorDriver) ParseDownloadedPackage(_ context.Context, _ *repository.Repository, entry mirror.PackageEntry, filePath string) (*repository.ComponentCoord, map[string]any, any, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return entry.Coord, entry.Attributes, nil, err
	}
	defer func() { _ = f.Close() }()

	meta, err := ParseDeb(f)
	if err != nil {
		return entry.Coord, entry.Attributes, nil, nil
	}
	coord := &repository.ComponentCoord{
		Namespace: meta.Architecture,
		Name:      meta.Package,
		Version:   meta.Version,
		Kind:      "deb",
		Attributes: map[string]any{
			"architecture":   meta.Architecture,
			"component":      entry.Component,
			"section":        meta.Section,
			"priority":       meta.Priority,
			"maintainer":     meta.Maintainer,
			"depends":        meta.Depends,
			"installed_size": meta.InstalledSize,
			"description":    meta.Description,
		},
	}
	attrs := map[string]any{
		"apt.package":      meta.Package,
		"apt.version":      meta.Version,
		"apt.architecture": meta.Architecture,
		"apt.component":    entry.Component,
		"apt.raw_control":  meta.RawControl,
	}
	return coord, attrs, meta, nil
}

func (d *MirrorDriver) OnPackageStored(ctx context.Context, repo *repository.Repository, entry mirror.PackageEntry, ab *repository.AssetWithBlob, parsedMeta any) error {
	if repo.Config.Mirroring == nil || repo.Config.Mirroring.SigningMode != repository.MirrorSignReSign {
		return nil
	}
	meta, _ := parsedMeta.(*DebMetadata)
	if meta == nil {
		rawCtrl, _ := entry.Attributes["apt.raw_control"].(string)
		if strings.TrimSpace(rawCtrl) == "" {
			rawCtrl = fmt.Sprintf("Package: %s\nVersion: %s\nArchitecture: %s", entry.Name, entry.Version, entry.Arch)
		}
		meta = &DebMetadata{
			Package:      entry.Name,
			Version:      entry.Version,
			Architecture: entry.Arch,
			RawControl:   rawCtrl,
		}
	}
	stanza := buildPackagesStanza(meta, entry.Path, ab)
	kvRaw, _ := json.Marshal(cachedDebStanza{
		Architecture: meta.Architecture,
		Stanza:       stanza,
	})
	return d.rt.Manager.SetKV(ctx, repo.ID, kvCategoryStanza, entry.Path, string(kvRaw))
}
