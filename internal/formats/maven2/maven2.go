package maven2

import (
	"bytes"
	"context"
	"crypto/md5"  //nolint:gosec // требуется спецификацией Maven 2 для .md5 sidecar
	"crypto/sha1" //nolint:gosec // требуется спецификацией Maven 2 для .sha1 sidecar
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"

	"artifact-registry/internal/blobstore"
	"artifact-registry/internal/formats/shared"
	"artifact-registry/internal/repository"
)

const (
	FormatName = "maven2"

	VersionPolicyRelease  = "RELEASE"
	VersionPolicySnapshot = "SNAPSHOT"
	VersionPolicyMixed    = "MIXED"

	LayoutStrict     = "STRICT"
	LayoutPermissive = "PERMISSIVE"

	kindArtifact = "maven_artifact"
	kindMetadata = "maven_metadata"
	kindChecksum = "maven_checksum"
)

// Plugin реализует формат Maven 2 (hosted и proxy, GAV/SNAPSHOT, maven-metadata.xml, checksum sidecars).
type Plugin struct {
	locks *shared.RepoLockMap
}

func New() *Plugin {
	return &Plugin{locks: shared.NewRepoLockMap()}
}

func (p *Plugin) Name() string { return FormatName }

func (p *Plugin) Info() repository.FormatInfo {
	return repository.FormatInfo{
		Name:          FormatName,
		DisplayName:   "Maven 2 (Java / JVM)",
		SupportedType: []string{repository.TypeHosted, repository.TypeProxy},
		SupportsGPG:   false,
	}
}

func (p *Plugin) ValidateConfig(_ string, cfg *repository.RepositoryConfig) error {
	if cfg.Maven2 == nil {
		cfg.Maven2 = &repository.Maven2Config{
			VersionPolicy: VersionPolicyMixed,
			LayoutPolicy:  LayoutStrict,
		}
	}
	switch strings.ToUpper(strings.TrimSpace(cfg.Maven2.VersionPolicy)) {
	case "", VersionPolicyMixed:
		cfg.Maven2.VersionPolicy = VersionPolicyMixed
	case VersionPolicyRelease:
		cfg.Maven2.VersionPolicy = VersionPolicyRelease
	case VersionPolicySnapshot:
		cfg.Maven2.VersionPolicy = VersionPolicySnapshot
	default:
		return fmt.Errorf("%w: maven2.version_policy должен быть RELEASE, SNAPSHOT или MIXED", repository.ErrInvalidConfiguration)
	}
	switch strings.ToUpper(strings.TrimSpace(cfg.Maven2.LayoutPolicy)) {
	case "", LayoutStrict:
		cfg.Maven2.LayoutPolicy = LayoutStrict
	case LayoutPermissive:
		cfg.Maven2.LayoutPolicy = LayoutPermissive
	default:
		return fmt.Errorf("%w: maven2.layout_policy должен быть STRICT или PERMISSIVE", repository.ErrInvalidConfiguration)
	}
	return nil
}

func versionPolicy(repo *repository.Repository) string {
	if repo.Config.Maven2 != nil && repo.Config.Maven2.VersionPolicy != "" {
		return repo.Config.Maven2.VersionPolicy
	}
	return VersionPolicyMixed
}

func layoutPolicy(repo *repository.Repository) string {
	if repo.Config.Maven2 != nil && repo.Config.Maven2.LayoutPolicy != "" {
		return repo.Config.Maven2.LayoutPolicy
	}
	return LayoutStrict
}

func checkVersionPolicy(repo *repository.Repository, isSnapshot bool) error {
	switch versionPolicy(repo) {
	case VersionPolicyRelease:
		if isSnapshot {
			return fmt.Errorf("%w: репозиторий %q принимает только RELEASE-версии (получен SNAPSHOT)", repository.ErrWriteDenied, repo.Name)
		}
	case VersionPolicySnapshot:
		if !isSnapshot {
			return fmt.Errorf("%w: репозиторий %q принимает только SNAPSHOT-версии (получен RELEASE)", repository.ErrWriteDenied, repo.Name)
		}
	}
	return nil
}

func (p *Plugin) HandleHTTP(w http.ResponseWriter, r *http.Request, repo *repository.Repository, assetPath string, rt *repository.PluginRuntime) {
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		p.handleGet(w, r, repo, assetPath, rt)
	case http.MethodPut:
		p.handlePut(w, r, repo, assetPath, rt)
	case http.MethodDelete:
		p.handleDelete(w, r, repo, assetPath, rt)
	default:
		w.Header().Set("Allow", "GET, HEAD, PUT, DELETE")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (p *Plugin) handleGet(w http.ResponseWriter, r *http.Request, repo *repository.Repository, assetPath string, rt *repository.PluginRuntime) {
	if assetPath == "" || strings.HasSuffix(r.URL.Path, "/") {
		http.NotFound(w, r)
		return
	}
	coords, parseErr := ParseMavenPath(assetPath)
	isMeta := coords != nil && coords.IsMetadata

	var (
		ab  *repository.AssetWithBlob
		err error
	)
	if repo.Type == repository.TypeProxy {
		kind := kindArtifact
		var comp *repository.ComponentCoord
		if parseErr == nil && coords != nil {
			if coords.ChecksumExt != "" {
				kind = kindChecksum
			} else if coords.IsMetadata {
				kind = kindMetadata
			}
			if coords.GroupID != "" && coords.ArtifactID != "" && !coords.IsMetadata && coords.ChecksumExt == "" {
				comp = buildComponentCoord(coords, nil)
			}
		}
		ab, err = rt.Proxy.Fetch(r.Context(), repo, assetPath, r.URL.RawQuery, repository.ProxyFetchOptions{
			IsMetadata: isMeta,
			Kind:       kind,
			Component:  comp,
			RejectHTML: true,
		})
	} else {
		ab, err = rt.Content.GetAssetByPath(r.Context(), repo.ID, assetPath)
	}
	if err != nil {
		repository.WriteDomainHTTPError(w, err)
		return
	}
	repository.ServeAsset(w, r, rt, ab, repository.ServeOptions{ContentDisposition: repository.DispositionInline})
}

func (p *Plugin) handlePut(w http.ResponseWriter, r *http.Request, repo *repository.Repository, assetPath string, rt *repository.PluginRuntime) {
	if repo.Type != repository.TypeHosted {
		http.Error(w, "PUT не поддерживается для proxy-репозитория", http.StatusMethodNotAllowed)
		return
	}
	if assetPath == "" {
		http.Error(w, "не указан путь артефакта", http.StatusBadRequest)
		return
	}

	coords, parseErr := ParseMavenPath(assetPath)
	if parseErr != nil && layoutPolicy(repo) == LayoutStrict {
		http.Error(w, "некорректный путь Maven 2 (strict layout): "+parseErr.Error(), http.StatusBadRequest)
		return
	}

	if coords != nil && !coords.IsMetadata && coords.ChecksumExt == "" {
		if err := checkVersionPolicy(repo, coords.IsSnapshot); err != nil {
			repository.WriteDomainHTTPError(w, err)
			return
		}
	}

	actor := repository.ActorFromContext(r.Context())
	limited := repository.NewLimitedUploadReader(r.Body, repository.DefaultMaxArtifactBytes)

	// Если загружается checksum sidecar, сохраняем как есть
	if coords != nil && coords.ChecksumExt != "" {
		_, err := rt.Content.PutAsset(r.Context(), repo, repository.PutAssetRequest{
			Path:          assetPath,
			Kind:          kindChecksum,
			ContentType:   "text/plain; charset=utf-8",
			Body:          limited,
			CreatedBy:     actor.Username,
			CreatedByIP:   actor.ClientIP,
			SkipMIMECheck: true,
		})
		if err != nil {
			repository.WriteDomainHTTPError(w, err)
			return
		}
		w.WriteHeader(http.StatusCreated)
		return
	}

	// Если клиент загружает maven-metadata.xml / archetype-catalog.xml — сохраняем и пересобираем
	if coords != nil && coords.IsMetadata {
		_, err := rt.Content.PutAsset(r.Context(), repo, repository.PutAssetRequest{
			Path:             assetPath,
			Kind:             kindMetadata,
			ContentType:      "application/xml",
			Body:             limited,
			CreatedBy:        actor.Username,
			CreatedByIP:      actor.ClientIP,
			InternalMetadata: true,
			SkipMIMECheck:    true,
		})
		if err != nil {
			repository.WriteDomainHTTPError(w, err)
			return
		}
		w.WriteHeader(http.StatusCreated)
		return
	}

	var pom *POMProject
	var bodyReader io.Reader = limited
	var contentType = r.Header.Get("Content-Type")
	if coords != nil && strings.EqualFold(coords.Extension, "pom") {
		raw, err := io.ReadAll(io.LimitReader(limited, 2<<20))
		if err != nil {
			http.Error(w, "ошибка чтения pom.xml", http.StatusBadRequest)
			return
		}
		if parsed, err := ParsePOM(raw); err == nil {
			pom = parsed
		}
		bodyReader = bytes.NewReader(raw)
		if contentType == "" {
			contentType = "application/xml"
		}
	}

	var comp *repository.ComponentCoord
	attrs := map[string]any{}
	if coords != nil {
		comp = buildComponentCoord(coords, pom)
		attrs["maven.group_id"] = coords.GroupID
		attrs["maven.artifact_id"] = coords.ArtifactID
		attrs["maven.version"] = coords.Version
		attrs["maven.full_version"] = coords.FullVersion
		attrs["maven.extension"] = coords.Extension
		if coords.Classifier != "" {
			attrs["maven.classifier"] = coords.Classifier
		}
		if coords.IsTimestamped {
			attrs["maven.timestamp"] = coords.Timestamp
			attrs["maven.build_number"] = coords.BuildNumber
		}
	}

	ab, err := rt.Content.PutAsset(r.Context(), repo, repository.PutAssetRequest{
		Path:        assetPath,
		Kind:        kindArtifact,
		ContentType: contentType,
		Body:        bodyReader,
		Component:   comp,
		Attributes:  attrs,
		CreatedBy:   actor.Username,
		CreatedByIP: actor.ClientIP,
	})
	if err != nil {
		repository.WriteDomainHTTPError(w, err)
		return
	}

	// Автоматически генерируем sidecar контрольные суммы (.md5, .sha1, .sha256, .sha512)
	writeChecksumSidecars(r.Context(), rt, repo, assetPath, ab.Blob.Checksums, actor.Username, actor.ClientIP)

	// Пересобираем maven-metadata.xml для этого artifactId (и snapshot-версии)
	if coords != nil && coords.GroupID != "" && coords.ArtifactID != "" {
		if err := p.RebuildIndex(r.Context(), repo, rt); err != nil && rt.Logger != nil {
			rt.Logger.Warn("maven2 metadata rebuild failed after PUT", "repo", repo.Name, "error", err)
		}
	}

	w.Header().Set("ETag", fmt.Sprintf(`"%s"`, ab.Blob.Checksums.SHA256))
	w.WriteHeader(http.StatusCreated)
}

func (p *Plugin) handleDelete(w http.ResponseWriter, r *http.Request, repo *repository.Repository, assetPath string, rt *repository.PluginRuntime) {
	if repo.Type != repository.TypeHosted {
		http.Error(w, "DELETE не поддерживается для proxy-репозитория", http.StatusMethodNotAllowed)
		return
	}
	if assetPath == "" {
		http.Error(w, "не указан путь артефакта", http.StatusBadRequest)
		return
	}
	if err := rt.Content.DeleteAsset(r.Context(), repo, assetPath); err != nil {
		repository.WriteDomainHTTPError(w, err)
		return
	}
	for _, ext := range checksumExts {
		_ = rt.Content.DeleteAsset(r.Context(), repo, assetPath+ext)
	}
	p.OnAssetDeleted(r.Context(), repo, assetPath, rt)
	w.WriteHeader(http.StatusNoContent)
}

func (p *Plugin) HandleUpload(ctx context.Context, repo *repository.Repository, in repository.UploadInput, rt *repository.PluginRuntime) (*repository.Asset, error) {
	if repo.Type != repository.TypeHosted {
		return nil, repository.ErrWriteDenied
	}
	groupID := strings.TrimSpace(in.Fields["group_id"])
	artifactID := strings.TrimSpace(in.Fields["artifact_id"])
	version := strings.TrimSpace(in.Fields["version"])
	classifier := strings.TrimSpace(in.Fields["classifier"])
	ext := strings.TrimPrefix(strings.TrimSpace(in.Fields["extension"]), ".")
	packaging := strings.TrimSpace(in.Fields["packaging"])

	bodyReader := repository.NewLimitedUploadReader(in.Body, repository.DefaultMaxArtifactBytes)
	var pom *POMProject

	// Автозаполнение из расширения файла
	if ext == "" && in.Filename != "" {
		fnameExt := strings.TrimPrefix(path.Ext(in.Filename), ".")
		if fnameExt != "" {
			ext = strings.ToLower(fnameExt)
		}
	}
	if ext == "" {
		if packaging != "" {
			ext = packaging
		} else {
			ext = "jar"
		}
	}

	// Если загружается .pom — парсим координаты автоматически
	if strings.EqualFold(ext, "pom") {
		raw, err := io.ReadAll(io.LimitReader(bodyReader, 2<<20))
		if err != nil {
			return nil, err
		}
		parsed, err := ParsePOM(raw)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", repository.ErrInvalidConfiguration, err)
		}
		pom = parsed
		if groupID == "" {
			groupID = parsed.GroupID
		}
		if artifactID == "" {
			artifactID = parsed.ArtifactID
		}
		if version == "" {
			version = parsed.Version
		}
		bodyReader = bytes.NewReader(raw)
	}

	if groupID == "" || artifactID == "" || version == "" {
		return nil, fmt.Errorf("%w: для загрузки Maven 2 обязательны поля group_id, artifact_id и version", repository.ErrInvalidConfiguration)
	}

	isSnapshot := strings.HasSuffix(version, "-SNAPSHOT")
	if err := checkVersionPolicy(repo, isSnapshot); err != nil {
		return nil, err
	}

	targetPath := BaseArtifactPath(groupID, artifactID, version, classifier, ext)
	clean, err := repository.NormalizeAssetPath(targetPath)
	if err != nil {
		return nil, repository.ErrInvalidPath
	}
	coords, err := ParseMavenPath(clean)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", repository.ErrInvalidPath, err)
	}

	ab, err := rt.Content.PutAsset(ctx, repo, repository.PutAssetRequest{
		Path:      clean,
		Kind:      kindArtifact,
		Body:      bodyReader,
		Component: buildComponentCoord(coords, pom),
		Attributes: map[string]any{
			"maven.group_id":     coords.GroupID,
			"maven.artifact_id":  coords.ArtifactID,
			"maven.version":      coords.Version,
			"maven.full_version": coords.FullVersion,
			"maven.extension":    coords.Extension,
			"maven.classifier":   coords.Classifier,
		},
		CreatedBy:   in.UploadedBy,
		CreatedByIP: in.ClientIP,
	})
	if err != nil {
		return nil, err
	}

	writeChecksumSidecars(ctx, rt, repo, clean, ab.Blob.Checksums, in.UploadedBy, in.ClientIP)
	if err := p.RebuildIndex(ctx, repo, rt); err != nil && rt.Logger != nil {
		rt.Logger.Warn("maven2 metadata rebuild failed after upload", "repo", repo.Name, "error", err)
	}
	return &ab.Asset, nil
}

func (p *Plugin) OnAssetDeleted(ctx context.Context, repo *repository.Repository, assetPath string, rt *repository.PluginRuntime) {
	if repo.Type != repository.TypeHosted {
		return
	}
	coords, err := ParseMavenPath(assetPath)
	if err != nil || coords.IsMetadata || coords.ChecksumExt != "" {
		return
	}
	_ = p.RebuildIndex(ctx, repo, rt)
}

func (p *Plugin) RebuildIndex(ctx context.Context, repo *repository.Repository, rt *repository.PluginRuntime) error {
	if repo.Type != repository.TypeHosted {
		return nil
	}
	mu := p.locks.Mutex(repo.ID)
	mu.Lock()
	defer mu.Unlock()

	assets, err := rt.Content.ListAssetsByRepo(ctx, repo.ID, kindArtifact, "")
	if err != nil {
		return err
	}

	type snapBuild struct {
		timestamp string
		buildNum  int
		ext       string
		clf       string
		updated   time.Time
		value     string
	}
	type artifactMeta struct {
		groupID    string
		artifactID string
		versions   map[string]struct{}
		releases   []string
		snapshots  map[string][]snapBuild
		latestTime time.Time
	}

	groups := make(map[string]*artifactMeta)
	var archetypes []archetypeEntry

	for _, a := range assets {
		c, err := ParseMavenPath(a.Asset.Path)
		if err != nil || c.IsMetadata || c.ChecksumExt != "" || c.GroupID == "" || c.ArtifactID == "" {
			continue
		}
		key := c.GroupID + ":" + c.ArtifactID
		am, ok := groups[key]
		if !ok {
			am = &artifactMeta{
				groupID:    c.GroupID,
				artifactID: c.ArtifactID,
				versions:   make(map[string]struct{}),
				snapshots:  make(map[string][]snapBuild),
			}
			groups[key] = am
		}
		am.versions[c.Version] = struct{}{}
		if a.Asset.UpdatedAt.After(am.latestTime) {
			am.latestTime = a.Asset.UpdatedAt
		}
		if c.IsSnapshot {
			bn, _ := strconv.Atoi(c.BuildNumber)
			am.snapshots[c.Version] = append(am.snapshots[c.Version], snapBuild{
				timestamp: c.Timestamp,
				buildNum:  bn,
				ext:       c.Extension,
				clf:       c.Classifier,
				updated:   a.Asset.UpdatedAt.UTC(),
				value:     c.FullVersion,
			})
		}
		if strings.Contains(strings.ToLower(c.ArtifactID), "archetype") && strings.EqualFold(c.Extension, "jar") && c.Classifier == "" {
			archetypes = append(archetypes, archetypeEntry{
				GroupID:    c.GroupID,
				ArtifactID: c.ArtifactID,
				Version:    c.Version,
			})
		}
	}

	nowStr := time.Now().UTC().Format("20060102150405")
	for _, am := range groups {
		versions := make([]string, 0, len(am.versions))
		releases := make([]string, 0, len(am.versions))
		for v := range am.versions {
			versions = append(versions, v)
			if !strings.HasSuffix(v, "-SNAPSHOT") {
				releases = append(releases, v)
			}
		}
		sort.Strings(versions)
		sort.Strings(releases)

		latest := ""
		if len(versions) > 0 {
			latest = versions[len(versions)-1]
		}
		release := ""
		if len(releases) > 0 {
			release = releases[len(releases)-1]
		}

		lastUpd := nowStr
		if !am.latestTime.IsZero() {
			lastUpd = am.latestTime.UTC().Format("20060102150405")
		}

		meta := mavenMetadataXML{
			ModelVersion: "1.1.0",
			GroupID:      am.groupID,
			ArtifactID:   am.artifactID,
			Versioning: mavenVersioningXML{
				Latest:      latest,
				Release:     release,
				Versions:    versions,
				LastUpdated: lastUpd,
			},
		}
		metaBytes, err := marshalXMLDoc(meta)
		if err != nil {
			return err
		}
		metaPath := fmt.Sprintf("%s/%s/maven-metadata.xml", strings.ReplaceAll(am.groupID, ".", "/"), am.artifactID)
		if err := storeMetadataWithChecksums(ctx, rt, repo, metaPath, metaBytes); err != nil {
			return err
		}

		// Snapshot version-level maven-metadata.xml
		for snapVer, builds := range am.snapshots {
			sort.Slice(builds, func(i, j int) bool {
				if builds[i].timestamp != builds[j].timestamp {
					return builds[i].timestamp > builds[j].timestamp
				}
				return builds[i].buildNum > builds[j].buildNum
			})
			var snapInfo *mavenSnapshotXML
			var snapVersions []mavenSnapshotVersionXML
			for _, b := range builds {
				if snapInfo == nil && b.timestamp != "" {
					snapInfo = &mavenSnapshotXML{
						Timestamp:   b.timestamp,
						BuildNumber: b.buildNum,
					}
				}
				updStr := b.updated.Format("20060102150405")
				if b.timestamp != "" {
					updStr = strings.ReplaceAll(b.timestamp, ".", "")
				}
				snapVersions = append(snapVersions, mavenSnapshotVersionXML{
					Classifier: b.clf,
					Extension:  b.ext,
					Value:      b.value,
					Updated:    updStr,
				})
			}
			sMeta := mavenMetadataXML{
				ModelVersion: "1.1.0",
				GroupID:      am.groupID,
				ArtifactID:   am.artifactID,
				Version:      snapVer,
				Versioning: mavenVersioningXML{
					Snapshot:         snapInfo,
					LastUpdated:      lastUpd,
					SnapshotVersions: snapVersions,
				},
			}
			sBytes, err := marshalXMLDoc(sMeta)
			if err != nil {
				return err
			}
			sPath := fmt.Sprintf("%s/%s/%s/maven-metadata.xml", strings.ReplaceAll(am.groupID, ".", "/"), am.artifactID, snapVer)
			if err := storeMetadataWithChecksums(ctx, rt, repo, sPath, sBytes); err != nil {
				return err
			}
		}
	}

	// Генерируем archetype-catalog.xml (ТЗ §251)
	cat := archetypeCatalogXML{Archetypes: archetypes}
	catBytes, err := marshalXMLDoc(cat)
	if err != nil {
		return err
	}
	if err := storeMetadataWithChecksums(ctx, rt, repo, "archetype-catalog.xml", catBytes); err != nil {
		return err
	}
	return nil
}

// RemoveSnapshotsOptions задаёт правила очистки старых timestamped SNAPSHOT сборок Maven 2.
type RemoveSnapshotsOptions struct {
	RetentionDays    int
	MinRetained      int
	RemoveIfReleased bool
	Now              time.Time
}

// RemoveSnapshots удаляет устаревшие timestamped SNAPSHOT-артефакты и пересобирает maven-metadata.xml.
func RemoveSnapshots(ctx context.Context, rt *repository.PluginRuntime, repo *repository.Repository, opts RemoveSnapshotsOptions) (int, error) {
	if repo.Type != repository.TypeHosted || repo.Format != FormatName {
		return 0, nil
	}
	if opts.Now.IsZero() {
		opts.Now = time.Now().UTC()
	}
	if opts.MinRetained < 0 {
		opts.MinRetained = 0
	}
	cutoff := opts.Now.Add(-time.Duration(opts.RetentionDays) * 24 * time.Hour)

	assets, err := rt.Content.ListAssetsByRepo(ctx, repo.ID, kindArtifact, "")
	if err != nil {
		return 0, err
	}

	released := make(map[string]bool)
	type buildGroup struct {
		key     string
		ts      string
		num     int
		created time.Time
		paths   []string
	}
	// groupKey = groupID:artifactID:baseVersion -> fullVersion -> buildGroup
	snapshots := make(map[string]map[string]*buildGroup)

	for _, a := range assets {
		c, err := ParseMavenPath(a.Asset.Path)
		if err != nil || c.IsMetadata || c.ChecksumExt != "" {
			continue
		}
		if !c.IsSnapshot {
			released[c.GroupID+":"+c.ArtifactID+":"+c.Version] = true
			continue
		}
		if !c.IsTimestamped {
			continue
		}
		gKey := c.GroupID + ":" + c.ArtifactID + ":" + c.Version
		if snapshots[gKey] == nil {
			snapshots[gKey] = make(map[string]*buildGroup)
		}
		bg, ok := snapshots[gKey][c.FullVersion]
		if !ok {
			bn, _ := strconv.Atoi(c.BuildNumber)
			bg = &buildGroup{key: c.FullVersion, ts: c.Timestamp, num: bn, created: a.Asset.CreatedAt.UTC()}
			snapshots[gKey][c.FullVersion] = bg
		}
		if a.Asset.CreatedAt.UTC().After(bg.created) {
			bg.created = a.Asset.CreatedAt.UTC()
		}
		bg.paths = append(bg.paths, a.Asset.Path)
	}

	deleted := 0
	for gKey, buildsMap := range snapshots {
		baseVer := strings.TrimSuffix(gKey[strings.LastIndex(gKey, ":")+1:], "-SNAPSHOT")
		prefix := gKey[:strings.LastIndex(gKey, ":")]
		isReleased := opts.RemoveIfReleased && released[prefix+":"+baseVer]

		builds := make([]*buildGroup, 0, len(buildsMap))
		for _, bg := range buildsMap {
			builds = append(builds, bg)
		}
		sort.Slice(builds, func(i, j int) bool {
			if builds[i].ts != builds[j].ts {
				return builds[i].ts > builds[j].ts
			}
			return builds[i].num > builds[j].num
		})

		for idx, bg := range builds {
			shouldDelete := isReleased || (idx >= opts.MinRetained && (opts.RetentionDays <= 0 || bg.created.Before(cutoff)))
			if !shouldDelete {
				continue
			}
			for _, ap := range bg.paths {
				if err := rt.Content.DeleteAsset(ctx, repo, ap); err == nil {
					deleted++
					for _, ext := range checksumExts {
						_ = rt.Content.DeleteAsset(ctx, repo, ap+ext)
					}
				}
			}
		}
	}

	if deleted > 0 {
		if plug, ok := rt.Manager.Registry().Get(FormatName); ok {
			if err := plug.RebuildIndex(ctx, repo, rt); err != nil {
				return deleted, err
			}
		}
	}
	return deleted, nil
}

func (p *Plugin) BuildSnippets(baseURL string, repo *repository.Repository, asset *repository.Asset) []repository.Snippet {
	return p.buildSnippets(baseURL, repo, asset, true)
}

func (p *Plugin) BuildSnippetsWithContext(ctx context.Context, baseURL string, repo *repository.Repository, asset *repository.Asset, rt *repository.PluginRuntime) []repository.Snippet {
	return p.buildSnippets(baseURL, repo, asset, repository.CanAnonymousReadRepo(ctx, rt, repo))
}

func (p *Plugin) buildSnippets(baseURL string, repo *repository.Repository, asset *repository.Asset, allowAnon bool) []repository.Snippet {
	base := strings.TrimRight(baseURL, "/")
	repoURL := fmt.Sprintf("%s/repository/%s/", base, repo.Name)

	var out []repository.Snippet
	if asset != nil {
		if c, err := ParseMavenPath(asset.Path); err == nil && !c.IsMetadata && c.ChecksumExt == "" && c.GroupID != "" {
			dep := fmt.Sprintf("<dependency>\n  <groupId>%s</groupId>\n  <artifactId>%s</artifactId>\n  <version>%s</version>", c.GroupID, c.ArtifactID, c.Version)
			if c.Classifier != "" {
				dep += fmt.Sprintf("\n  <classifier>%s</classifier>", c.Classifier)
			}
			if c.Extension != "" && c.Extension != "jar" {
				dep += fmt.Sprintf("\n  <type>%s</type>", c.Extension)
			}
			dep += "\n</dependency>"
			out = append(out, repository.Snippet{
				Title:    "Зависимость Maven (pom.xml)",
				Language: "xml",
				Command:  dep,
			})
			return out
		}
	}

	pomSnippet := fmt.Sprintf(`<repositories>
  <repository>
    <id>%s</id>
    <url>%s</url>
  </repository>
</repositories>`, repo.Name, repoURL)
	out = append(out, repository.Snippet{
		Title:    "Подключение в pom.xml (<repositories>)",
		Language: "xml",
		Command:  pomSnippet,
	})

	if !allowAnon {
		out = append(out, repository.Snippet{
			Title:    "Аутентификация в ~/.m2/settings.xml",
			Language: "xml",
			Command: fmt.Sprintf(`<servers>
  <server>
    <id>%s</id>
    <username>YOUR_USER</username>
    <password>YOUR_PAT_OR_PASSWORD</password>
  </server>
</servers>`, repo.Name),
		})
	}

	if repo.Type == repository.TypeHosted {
		out = append(out, repository.Snippet{
			Title:    "Публикация JAR (mvn deploy:deploy-file)",
			Language: "bash",
			Command: fmt.Sprintf(`mvn deploy:deploy-file \
  -Durl=%s \
  -DrepositoryId=%s \
  -DgroupId=com.example \
  -DartifactId=my-lib \
  -Dversion=1.0.0 \
  -Dpackaging=jar \
  -Dfile=my-lib-1.0.0.jar`, repoURL, repo.Name),
		})
	}
	return out
}

func buildComponentCoord(c *GAVCoords, pom *POMProject) *repository.ComponentCoord {
	attrs := map[string]any{
		"maven.group_id":    c.GroupID,
		"maven.artifact_id": c.ArtifactID,
		"maven.extension":   c.Extension,
	}
	if c.Classifier != "" {
		attrs["maven.classifier"] = c.Classifier
	}
	if pom != nil {
		attrs["maven.packaging"] = pom.Packaging
		if pom.Name != "" {
			attrs["maven.name"] = pom.Name
		}
		if pom.Description != "" {
			attrs["maven.description"] = pom.Description
		}
	}
	return &repository.ComponentCoord{
		Namespace:         c.GroupID,
		Name:              c.ArtifactID,
		Version:           c.Version,
		NormalizedVersion: strings.ToLower(c.Version),
		BaseVersion:       strings.TrimSuffix(c.Version, "-SNAPSHOT"),
		Kind:              kindArtifact,
		Prerelease:        c.IsSnapshot,
		Attributes:        attrs,
	}
}

func writeChecksumSidecars(ctx context.Context, rt *repository.PluginRuntime, repo *repository.Repository, basePath string, cs blobstore.Checksums, user, ip string) {
	storeChecksums(ctx, rt, repo, basePath, cs.MD5, cs.SHA1, cs.SHA256, cs.SHA512, user, ip)
}

func storeChecksums(ctx context.Context, rt *repository.PluginRuntime, repo *repository.Repository, basePath string, md5Sum, sha1Sum, sha256Sum, sha512Sum, user, ip string) {
	pairs := []struct {
		ext string
		val string
	}{
		{".md5", md5Sum},
		{".sha1", sha1Sum},
		{".sha256", sha256Sum},
		{".sha512", sha512Sum},
	}
	for _, p := range pairs {
		if p.val == "" {
			continue
		}
		_, _ = rt.Content.PutAsset(ctx, repo, repository.PutAssetRequest{
			Path:             basePath + p.ext,
			Kind:             kindChecksum,
			ContentType:      "text/plain; charset=utf-8",
			Body:             strings.NewReader(p.val),
			CreatedBy:        user,
			CreatedByIP:      ip,
			InternalMetadata: true,
			SkipMIMECheck:    true,
		})
	}
}

func storeMetadataWithChecksums(ctx context.Context, rt *repository.PluginRuntime, repo *repository.Repository, metaPath string, data []byte) error {
	_, err := rt.Content.PutAsset(ctx, repo, repository.PutAssetRequest{
		Path:             metaPath,
		Kind:             kindMetadata,
		ContentType:      "application/xml",
		Body:             bytes.NewReader(data),
		InternalMetadata: true,
		SkipMIMECheck:    true,
	})
	if err != nil {
		return err
	}
	md5h := md5.Sum(data)   //nolint:gosec
	sha1h := sha1.Sum(data) //nolint:gosec
	sha256h := sha256.Sum256(data)
	sha512h := sha512.Sum512(data)
	storeChecksums(ctx, rt, repo, metaPath,
		hex.EncodeToString(md5h[:]),
		hex.EncodeToString(sha1h[:]),
		hex.EncodeToString(sha256h[:]),
		hex.EncodeToString(sha512h[:]),
		"system", "",
	)
	return nil
}

type mavenMetadataXML struct {
	XMLName      xml.Name           `xml:"metadata"`
	ModelVersion string             `xml:"modelVersion,attr,omitempty"`
	GroupID      string             `xml:"groupId,omitempty"`
	ArtifactID   string             `xml:"artifactId,omitempty"`
	Version      string             `xml:"version,omitempty"`
	Versioning   mavenVersioningXML `xml:"versioning"`
}

type mavenVersioningXML struct {
	Latest           string                    `xml:"latest,omitempty"`
	Release          string                    `xml:"release,omitempty"`
	Snapshot         *mavenSnapshotXML         `xml:"snapshot,omitempty"`
	Versions         []string                  `xml:"versions>version,omitempty"`
	LastUpdated      string                    `xml:"lastUpdated,omitempty"`
	SnapshotVersions []mavenSnapshotVersionXML `xml:"snapshotVersions>snapshotVersion,omitempty"`
}

type mavenSnapshotXML struct {
	Timestamp   string `xml:"timestamp"`
	BuildNumber int    `xml:"buildNumber"`
}

type mavenSnapshotVersionXML struct {
	Classifier string `xml:"classifier,omitempty"`
	Extension  string `xml:"extension"`
	Value      string `xml:"value"`
	Updated    string `xml:"updated"`
}

type archetypeCatalogXML struct {
	XMLName    xml.Name         `xml:"archetype-catalog"`
	Archetypes []archetypeEntry `xml:"archetypes>archetype,omitempty"`
}

type archetypeEntry struct {
	GroupID    string `xml:"groupId"`
	ArtifactID string `xml:"artifactId"`
	Version    string `xml:"version"`
}

func marshalXMLDoc(v any) ([]byte, error) {
	body, err := xml.MarshalIndent(v, "", "  ")
	if err != nil {
		return nil, err
	}
	return append([]byte(xml.Header), append(body, '\n')...), nil
}
