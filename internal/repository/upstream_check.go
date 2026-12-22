package repository

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"

	"artifact-registry/internal/httpclient"
)

const (
	upstreamCheckTotalTimeout = 30 * time.Second
	upstreamCheckStepTimeout  = 15 * time.Second
	upstreamCheckMaxMetaBytes = 512 << 10 // 512 KiB
	upstreamCheckSampleBytes  = 64
)

var (
	wwwAuthKVRe = regexp.MustCompile(`(\w+)="([^"]*)"`)
	pypiHrefRe  = regexp.MustCompile(`(?i)href=["']([^"']+\.(?:whl|tar\.gz|zip)(?:#[^"']*)?)["']`)
	helmURLRe   = regexp.MustCompile(`(?m)^\s*-\s+(https?://[^\s"']+\.tgz|[^\s"']+\.tgz)\s*$`)
)

// UpstreamProbeStep описывает один реальный HTTP-запрос получения контента из upstream.
type UpstreamProbeStep struct {
	Label       string   `json:"label"`
	URL         string   `json:"url"`
	FinalURL    string   `json:"final_url,omitempty"`
	Redirects   []string `json:"redirects,omitempty"`
	StatusCode  int      `json:"status_code,omitempty"`
	ContentType string   `json:"content_type,omitempty"`
	BytesRead   int64    `json:"bytes_read"`
	DurationMs  int64    `json:"duration_ms"`
	OK          bool     `json:"ok"`
	Warning     bool     `json:"warning,omitempty"`
	Error       string   `json:"error,omitempty"`
	Detail      string   `json:"detail,omitempty"`
}

// UpstreamCheckResult содержит сводный результат реальной проверки доступности контента upstream.
type UpstreamCheckResult struct {
	Repository  string              `json:"repository"`
	Format      string              `json:"format"`
	Type        string              `json:"type"`
	RemoteURL   string              `json:"remote_url"`
	OK          bool                `json:"ok"`
	HasWarnings bool                `json:"has_warnings"`
	DurationMs  int64               `json:"duration_ms"`
	CheckedAt   time.Time           `json:"checked_at"`
	Summary     string              `json:"summary"`
	Steps       []UpstreamProbeStep `json:"steps"`
}

type upstreamAuth struct {
	authType string
	username string
	password string
}

type probeOutcome struct {
	step UpstreamProbeStep
	body []byte
}

// CheckUpstream выполняет реальную проверку доступности upstream-репозитория (proxy / mirroring)
// через получение небольшого фрагмента метаданных/контента (с отслеживанием всех редиректов).
func CheckUpstream(ctx context.Context, rt *PluginRuntime, repo *Repository) (*UpstreamCheckResult, error) {
	if repo == nil {
		return nil, ErrRepositoryNotFound
	}
	if rt == nil || rt.HTTPClient == nil {
		return nil, errors.New("http client is not initialized")
	}

	var (
		remoteURL string
		auth      upstreamAuth
	)
	switch repo.Type {
	case TypeProxy:
		if repo.Config.Proxy == nil || strings.TrimSpace(repo.Config.Proxy.RemoteURL) == "" {
			return nil, fmt.Errorf("%w: у proxy-репозитория не задан remote_url", ErrInvalidConfiguration)
		}
		remoteURL = strings.TrimRight(strings.TrimSpace(repo.Config.Proxy.RemoteURL), "/")
		auth.authType = repo.Config.Proxy.AuthType
		auth.username = repo.Config.Proxy.Username
		if auth.authType != "" && rt.Manager != nil {
			auth.password, _ = rt.Manager.GetProxyPassword(ctx, repo)
		}
	case TypeMirroring:
		if repo.Config.Mirroring == nil || strings.TrimSpace(repo.Config.Mirroring.RemoteURL) == "" {
			return nil, fmt.Errorf("%w: у mirroring-репозитория не задан remote_url", ErrInvalidConfiguration)
		}
		remoteURL = strings.TrimRight(strings.TrimSpace(repo.Config.Mirroring.RemoteURL), "/")
		auth.authType = repo.Config.Mirroring.AuthType
		auth.username = repo.Config.Mirroring.Username
		if auth.authType != "" && rt.Manager != nil {
			auth.password, _ = rt.Manager.GetMirrorPassword(ctx, repo)
		}
	default:
		return nil, fmt.Errorf("%w: проверка upstream применима только к proxy и mirroring репозиториям", ErrInvalidConfiguration)
	}

	probeCtx, cancel := context.WithTimeout(ctx, upstreamCheckTotalTimeout)
	defer cancel()

	start := time.Now()
	p := &upstreamProber{
		rt:        rt,
		repo:      repo,
		remoteURL: remoteURL,
		auth:      auth,
	}

	var steps []UpstreamProbeStep
	switch repo.Format {
	case "rpm":
		steps = p.checkRPM(probeCtx)
	case "apt":
		steps = p.checkAPT(probeCtx)
	case "pypi":
		steps = p.checkPyPI(probeCtx)
	case "npm":
		steps = p.checkNPM(probeCtx)
	case "oci":
		steps = p.checkOCI(probeCtx)
	case "maven2":
		steps = p.checkMaven2(probeCtx)
	case "helm":
		steps = p.checkHelm(probeCtx)
	case "nuget":
		steps = p.checkNuGet(probeCtx)
	case "go":
		steps = p.checkGo(probeCtx)
	case "cargo":
		steps = p.checkCargo(probeCtx)
	default:
		steps = p.checkRaw(probeCtx)
	}

	ok := len(steps) > 0
	hasWarnings := false
	failCount := 0
	for _, s := range steps {
		if !s.OK {
			ok = false
			failCount++
		}
		if s.Warning {
			hasWarnings = true
		}
	}

	summary := fmt.Sprintf("Все проверки успешны (%d/%d)", len(steps), len(steps))
	if !ok {
		summary = fmt.Sprintf("Обнаружены ошибки доступа к upstream (%d из %d проверок не прошли)", failCount, len(steps))
	} else if hasWarnings {
		summary = fmt.Sprintf("Upstream доступен с предупреждениями (%d проверок)", len(steps))
	}

	return &UpstreamCheckResult{
		Repository:  repo.Name,
		Format:      repo.Format,
		Type:        repo.Type,
		RemoteURL:   stripQueryAndUserinfo(remoteURL),
		OK:          ok,
		HasWarnings: hasWarnings,
		DurationMs:  time.Since(start).Milliseconds(),
		CheckedAt:   time.Now().UTC(),
		Summary:     summary,
		Steps:       steps,
	}, nil
}

type upstreamProber struct {
	rt        *PluginRuntime
	repo      *Repository
	remoteURL string
	auth      upstreamAuth
}

func (p *upstreamProber) doProbe(ctx context.Context, label, targetURL, accept, bearerOverride string, rangeOnly bool, maxBytes int64) (out probeOutcome) {
	out.step = UpstreamProbeStep{
		Label: label,
		URL:   targetURL,
	}
	start := time.Now()
	defer func() {
		out.step.DurationMs = time.Since(start).Milliseconds()
	}()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		out.step.Error = err.Error()
		return out
	}
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	if rangeOnly {
		req.Header.Set("Range", fmt.Sprintf("bytes=0-%d", upstreamCheckSampleBytes-1))
		if maxBytes <= 0 || maxBytes > upstreamCheckSampleBytes {
			maxBytes = upstreamCheckSampleBytes
		}
	} else if maxBytes <= 0 {
		maxBytes = upstreamCheckMaxMetaBytes
	}

	if bearerOverride != "" {
		req.Header.Set("Authorization", "Bearer "+bearerOverride)
	} else if sameHost(targetURL, p.remoteURL) && p.auth.authType != "" {
		switch strings.ToLower(p.auth.authType) {
		case "basic":
			creds := base64.StdEncoding.EncodeToString([]byte(p.auth.username + ":" + p.auth.password))
			req.Header.Set("Authorization", "Basic "+creds)
		case "bearer":
			if p.auth.password != "" {
				req.Header.Set("Authorization", "Bearer "+p.auth.password)
			}
		}
	}

	resp, redirects, err := p.rt.HTTPClient.DoWithRedirectTrace(req, upstreamCheckStepTimeout)
	out.step.Redirects = redirects
	if err != nil {
		out.step.Error = describeProbeError(err)
		return out
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.Request != nil && resp.Request.URL != nil {
		out.step.FinalURL = resp.Request.URL.String()
	} else {
		out.step.FinalURL = targetURL
	}
	out.step.StatusCode = resp.StatusCode
	out.step.ContentType = resp.Header.Get("Content-Type")

	data, rErr := io.ReadAll(io.LimitReader(resp.Body, maxBytes))
	out.step.BytesRead = int64(len(data))
	out.body = data

	// Сервер может вернуть 206 Partial Content или 200 OK (игнорируя Range)
	if resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusPartialContent {
		if rErr != nil && !errors.Is(rErr, io.EOF) {
			out.step.Error = describeProbeError(rErr)
			return out
		}
		if out.step.BytesRead == 0 && resp.ContentLength > 0 {
			out.step.Error = "сервер вернул пустое тело ответа"
			out.body = nil
			return out
		}
		out.step.OK = true
		if len(redirects) > 0 {
			if parsed, pErr := url.Parse(out.step.FinalURL); pErr == nil && parsed.Host != "" {
				out.step.Detail = fmt.Sprintf("редирект → %s", parsed.Host)
			}
		}
		return out
	}

	// Специальный случай для Range на 0-байтовом файле
	if rangeOnly && resp.StatusCode == http.StatusRequestedRangeNotSatisfiable {
		out.step.OK = true
		out.step.Warning = true
		out.step.Detail = "сервер не поддержал Range (HTTP 416)"
		return out
	}

	out.step.Error = fmt.Sprintf("HTTP %d %s", resp.StatusCode, http.StatusText(resp.StatusCode))
	if resp.StatusCode == http.StatusForbidden && len(redirects) > 0 {
		if parsed, pErr := url.Parse(out.step.FinalURL); pErr == nil && parsed.Host != "" {
			out.step.Detail = fmt.Sprintf("доступ заблокирован на хосте после редиректа: %s (проверьте правила корп. прокси/CDN)", parsed.Host)
		}
	}
	return out
}

func (p *upstreamProber) checkRPM(ctx context.Context) []UpstreamProbeStep {
	subpaths := []string{""}
	if p.repo.Type == TypeProxy {
		if p.repo.Config.RPM != nil {
			if explicit := NormalizeSubpaths(p.repo.Config.RPM.Subpaths); len(explicit) > 0 {
				subpaths = explicit
			}
		}
		if len(subpaths) == 1 && subpaths[0] == "" && p.rt.Manager != nil {
			if entries, err := p.rt.Manager.ListKV(ctx, p.repo.ID, "rpm_proxy_sources"); err == nil && len(entries) > 0 {
				var discovered []string
				for _, kv := range entries {
					discovered = append(discovered, strings.Trim(kv.Value, "/"))
				}
				sort.Strings(discovered)
				subpaths = discovered
			}
		}
	}

	var steps []UpstreamProbeStep
	for _, sp := range subpaths {
		base := p.remoteURL
		labelSuffix := ""
		if sp != "" {
			base = p.remoteURL + "/" + strings.Trim(sp, "/")
			labelSuffix = " (" + sp + ")"
		}
		mdURL := base + "/repodata/repomd.xml"
		out := p.doProbe(ctx, "Индекс repomd.xml"+labelSuffix, mdURL, "application/xml, text/xml, */*", "", false, upstreamCheckMaxMetaBytes)
		if !out.step.OK {
			// Для proxy без известных subpaths даём диагностический fallback на корень
			if sp == "" && p.repo.Type == TypeProxy && out.step.StatusCode == http.StatusNotFound {
				out.step.Warning = true
				out.step.Detail = "в корне репозитория нет repodata/repomd.xml — укажите subpaths (например, 8.0/x86_64/os)"
				rootOut := p.doProbe(ctx, "Корневая страница upstream", p.remoteURL+"/", "text/html, */*", "", false, 64<<10)
				if rootOut.step.OK {
					out.step.OK = true
					rootOut.step.Detail = appendDetail(rootOut.step.Detail, "корень доступен; для полной проверки метаданных укажите subpaths в настройках")
				}
				steps = append(steps, out.step, rootOut.step)
				continue
			}
			steps = append(steps, out.step)
			continue
		}

		// Парсим repomd.xml и выбираем самый крупный файл (обычно filelists.xml.zst/.gz),
		// чтобы гарантированно проверить CDN-редиректы вроде mirror.yandex.ru → *.cdn.yandex.net
		var md struct {
			Data []struct {
				Type     string `xml:"type,attr"`
				Size     int64  `xml:"size"`
				Location struct {
					Href string `xml:"href,attr"`
				} `xml:"location"`
			} `xml:"data"`
		}
		if err := xml.Unmarshal(out.body, &md); err != nil {
			out.step.OK = false
			out.step.Error = "некорректный XML repomd.xml: " + err.Error()
			steps = append(steps, out.step)
			continue
		}
		out.step.Detail = appendDetail(out.step.Detail, fmt.Sprintf("секций: %d", len(md.Data)))
		steps = append(steps, out.step)

		var (
			bestHref string
			bestType string
			bestSize int64 = -1
		)
		for _, d := range md.Data {
			href := strings.TrimLeft(strings.TrimSpace(d.Location.Href), "/")
			if href == "" {
				continue
			}
			if d.Size > bestSize || (d.Size == bestSize && d.Type == "filelists") {
				bestHref = href
				bestType = d.Type
				bestSize = d.Size
			}
		}
		if bestHref != "" {
			dataURL := base + "/" + bestHref
			lbl := fmt.Sprintf("Контент %s%s", bestType, labelSuffix)
			if bestType == "" {
				lbl = "Файл метаданных" + labelSuffix
			}
			sample := p.doProbe(ctx, lbl, dataURL, "*/*", "", true, upstreamCheckSampleBytes)
			if bestSize > 0 {
				sample.step.Detail = appendDetail(sample.step.Detail, fmt.Sprintf("полный размер: %.1f МБ", float64(bestSize)/(1024*1024)))
			}
			steps = append(steps, sample.step)
		}
	}
	return steps
}

func (p *upstreamProber) checkAPT(ctx context.Context) []UpstreamProbeStep {
	type aptTarget struct {
		subpath string
		dist    string
	}
	var targets []aptTarget
	if p.repo.Config.APT != nil && p.repo.Config.APT.Flat {
		out := p.doProbe(ctx, "Индекс InRelease (flat)", p.remoteURL+"/InRelease", "text/plain, */*", "", false, upstreamCheckMaxMetaBytes)
		if !out.step.OK && out.step.StatusCode == http.StatusNotFound {
			out = p.doProbe(ctx, "Индекс Release (flat)", p.remoteURL+"/Release", "text/plain, */*", "", false, upstreamCheckMaxMetaBytes)
		}
		return []UpstreamProbeStep{out.step}
	}

	if p.repo.Type == TypeProxy && p.rt.Manager != nil {
		if entries, err := p.rt.Manager.ListKV(ctx, p.repo.ID, "apt_proxy_sources"); err == nil {
			for _, kv := range entries {
				var src struct {
					Subpath      string `json:"subpath"`
					Distribution string `json:"distribution"`
				}
				if json.Unmarshal([]byte(kv.Value), &src) == nil && src.Distribution != "" {
					targets = append(targets, aptTarget{
						subpath: strings.Trim(src.Subpath, "/"),
						dist:    strings.Trim(src.Distribution, "/"),
					})
				}
			}
		}
	}
	if len(targets) == 0 {
		dist := ""
		if p.repo.Config.APT != nil {
			dist = strings.TrimSpace(p.repo.Config.APT.Distribution)
		}
		if dist == "" && p.repo.Type == TypeMirroring {
			dist = "stable"
		}
		subpaths := []string{""}
		if p.repo.Config.APT != nil {
			if explicit := NormalizeSubpaths(p.repo.Config.APT.Subpaths); len(explicit) > 0 {
				subpaths = explicit
			}
		}
		if dist != "" {
			for _, sp := range subpaths {
				targets = append(targets, aptTarget{subpath: sp, dist: dist})
			}
		} else {
			// Для нового APT proxy без сохранённого dist пробуем dists/ или корень
			rootOut := p.doProbe(ctx, "Каталог dists/", p.remoteURL+"/dists/", "text/html, */*", "", false, 64<<10)
			if !rootOut.step.OK {
				rootOut = p.doProbe(ctx, "Корневая страница upstream", p.remoteURL+"/", "text/html, */*", "", false, 64<<10)
			}
			if rootOut.step.OK {
				rootOut.step.Warning = true
				rootOut.step.Detail = appendDetail(rootOut.step.Detail, "укажите distribution/subpaths в настройках для проверки InRelease")
			}
			return []UpstreamProbeStep{rootOut.step}
		}
	}

	sort.Slice(targets, func(i, j int) bool {
		if targets[i].subpath != targets[j].subpath {
			return targets[i].subpath < targets[j].subpath
		}
		return targets[i].dist < targets[j].dist
	})

	var steps []UpstreamProbeStep
	for _, t := range targets {
		base := p.remoteURL
		labelSuffix := fmt.Sprintf(" (%s)", t.dist)
		if t.subpath != "" {
			base = p.remoteURL + "/" + t.subpath
			labelSuffix = fmt.Sprintf(" (%s · %s)", t.subpath, t.dist)
		}
		distURL := fmt.Sprintf("%s/dists/%s", base, t.dist)
		out := p.doProbe(ctx, "Индекс InRelease"+labelSuffix, distURL+"/InRelease", "text/plain, */*", "", false, upstreamCheckMaxMetaBytes)
		if !out.step.OK && out.step.StatusCode == http.StatusNotFound {
			out = p.doProbe(ctx, "Индекс Release"+labelSuffix, distURL+"/Release", "text/plain, */*", "", false, upstreamCheckMaxMetaBytes)
		}
		steps = append(steps, out.step)
		if !out.step.OK {
			continue
		}
		if pkgPath := findFirstAPTPackagesFile(string(out.body)); pkgPath != "" {
			sample := p.doProbe(ctx, "Фрагмент "+pkgPath+labelSuffix, distURL+"/"+pkgPath, "*/*", "", true, upstreamCheckSampleBytes)
			steps = append(steps, sample.step)
		}
	}
	return steps
}

func findFirstAPTPackagesFile(releaseText string) string {
	sc := bufio.NewScanner(strings.NewReader(releaseText))
	inSHA := false
	best := ""
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, "SHA256:") || strings.HasPrefix(line, "SHA512:") || strings.HasPrefix(line, "MD5Sum:") {
			inSHA = true
			continue
		}
		if inSHA && !strings.HasPrefix(line, " ") && !strings.HasPrefix(line, "\t") {
			inSHA = false
			continue
		}
		if !inSHA {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		rel := strings.TrimLeft(fields[2], "/")
		if strings.HasSuffix(rel, "/Packages.xz") || strings.HasSuffix(rel, "/Packages.gz") || strings.HasSuffix(rel, "/Packages") {
			if best == "" || strings.HasSuffix(rel, "/Packages.xz") {
				best = rel
				if strings.HasSuffix(rel, "/Packages.xz") {
					return best
				}
			}
		}
	}
	return best
}

func (p *upstreamProber) checkPyPI(ctx context.Context) []UpstreamProbeStep {
	simpleURL := p.remoteURL + "/simple/pip/"
	out := p.doProbe(ctx, "PyPI Simple API (/simple/pip/)", simpleURL, "application/vnd.pypi.simple.v1+json, text/html;q=0.9", "", false, upstreamCheckMaxMetaBytes)
	if !out.step.OK && out.step.StatusCode == http.StatusNotFound {
		fallback := p.doProbe(ctx, "PyPI индекс (/simple/)", p.remoteURL+"/simple/", "text/html, */*", "", false, 128<<10)
		return []UpstreamProbeStep{out.step, fallback.step}
	}
	steps := []UpstreamProbeStep{out.step}
	if !out.step.OK {
		return steps
	}

	// Извлекаем реальный URL файла (для pypi.org это files.pythonhosted.org)
	fileURL := extractPyPIFileURL(out.body, simpleURL)
	if fileURL != "" {
		sample := p.doProbe(ctx, "Фрагмент пакета PyPI (CDN)", fileURL, "*/*", "", true, upstreamCheckSampleBytes)
		steps = append(steps, sample.step)
	}
	return steps
}

func extractPyPIFileURL(body []byte, baseURL string) string {
	trimmed := bytes.TrimSpace(body)
	if bytes.HasPrefix(trimmed, []byte("{")) {
		var parsed struct {
			Files []struct {
				URL string `json:"url"`
			} `json:"files"`
		}
		if json.Unmarshal(trimmed, &parsed) == nil && len(parsed.Files) > 0 {
			return resolveRelativeURL(baseURL, parsed.Files[len(parsed.Files)-1].URL)
		}
	}
	matches := pypiHrefRe.FindAllStringSubmatch(string(body), 5)
	if len(matches) > 0 {
		raw := matches[len(matches)-1][1]
		if idx := strings.IndexByte(raw, '#'); idx >= 0 {
			raw = raw[:idx]
		}
		return resolveRelativeURL(baseURL, raw)
	}
	return ""
}

func (p *upstreamProber) checkNPM(ctx context.Context) []UpstreamProbeStep {
	pkgURL := p.remoteURL + "/abbrev"
	out := p.doProbe(ctx, "Packument npm (/abbrev)", pkgURL, "application/vnd.npm.install-v1+json, application/json", "", false, upstreamCheckMaxMetaBytes)
	if !out.step.OK && out.step.StatusCode == http.StatusNotFound {
		ping := p.doProbe(ctx, "npm /-/ping", p.remoteURL+"/-/ping", "application/json", "", false, 16<<10)
		return []UpstreamProbeStep{ping.step}
	}
	steps := []UpstreamProbeStep{out.step}
	if !out.step.OK {
		return steps
	}

	var pack struct {
		DistTags map[string]string `json:"dist-tags"`
		Versions map[string]struct {
			Dist struct {
				Tarball string `json:"tarball"`
			} `json:"dist"`
		} `json:"versions"`
	}
	if json.Unmarshal(out.body, &pack) == nil {
		ver := pack.DistTags["latest"]
		if v, ok := pack.Versions[ver]; ok && v.Dist.Tarball != "" {
			sample := p.doProbe(ctx, "Фрагмент tarball npm", v.Dist.Tarball, "*/*", "", true, upstreamCheckSampleBytes)
			steps = append(steps, sample.step)
		}
	}
	return steps
}

func (p *upstreamProber) checkOCI(ctx context.Context) []UpstreamProbeStep {
	var steps []UpstreamProbeStep

	v2URL := p.remoteURL + "/v2/"
	tok, stepV2 := p.probeOCIWithChallenge(ctx, "OCI /v2/ API", v2URL, "", false, 16<<10)
	steps = append(steps, stepV2.step)
	if !stepV2.step.OK {
		return steps
	}

	// Выбираем образ: сначала из уже закэшированных манифестов, иначе hello-world для Docker Hub
	imageName, ref := p.findCachedOCIManifest(ctx)
	if imageName != "" && p.isDockerHub() && !strings.Contains(imageName, "/") {
		imageName = "library/" + imageName
	}
	if imageName == "" && p.isDockerHub() {
		imageName = "library/hello-world"
		ref = "latest"
	}
	if imageName == "" {
		stepV2.step.Detail = appendDetail(stepV2.step.Detail, "для проверки скачивания слоёв сначала выполните docker pull любого образа через этот прокси")
		steps[0] = stepV2.step
		return steps
	}

	manURL := fmt.Sprintf("%s/v2/%s/manifests/%s", p.remoteURL, imageName, ref)
	accept := strings.Join([]string{
		"application/vnd.oci.image.index.v1+json",
		"application/vnd.docker.distribution.manifest.list.v2+json",
		"application/vnd.oci.image.manifest.v1+json",
		"application/vnd.docker.distribution.manifest.v2+json",
	}, ", ")
	manTok, manOut := p.probeOCIWithChallenge(ctx, fmt.Sprintf("Манифест OCI (%s:%s)", imageName, ref), manURL, accept, false, upstreamCheckMaxMetaBytes)
	steps = append(steps, manOut.step)
	if !manOut.step.OK {
		return steps
	}
	if manTok == "" {
		manTok = tok
	}

	// Если получили OCI Index / Manifest List — забираем первый amd64/первый манифест, чтобы дойти до слоя (CDN/S3)
	blobDigest := extractFirstOCIDigest(manOut.body)
	if blobDigest == "" {
		if subDigest := extractFirstChildManifestDigest(manOut.body); subDigest != "" {
			subURL := fmt.Sprintf("%s/v2/%s/manifests/%s", p.remoteURL, imageName, subDigest)
			_, subOut := p.probeOCIWithChallenge(ctx, "Дочерний манифест OCI", subURL, accept, false, upstreamCheckMaxMetaBytes)
			if subOut.step.OK {
				blobDigest = extractFirstOCIDigest(subOut.body)
			}
		}
	}
	if blobDigest != "" {
		blobURL := fmt.Sprintf("%s/v2/%s/blobs/%s", p.remoteURL, imageName, blobDigest)
		_, blobOut := p.probeOCIWithChallenge(ctx, "Фрагмент слоя OCI (CDN)", blobURL, "*/*", true, upstreamCheckSampleBytes)
		if !blobOut.step.OK && manTok != "" && blobOut.step.StatusCode == http.StatusUnauthorized {
			retry := p.doProbe(ctx, "Фрагмент слоя OCI (CDN)", blobURL, "*/*", manTok, true, upstreamCheckSampleBytes)
			blobOut = retry
		}
		steps = append(steps, blobOut.step)
	}
	return steps
}

func (p *upstreamProber) isDockerHub() bool {
	if p.repo.Config.OCI != nil && strings.EqualFold(p.repo.Config.OCI.IndexType, "HUB") {
		return true
	}
	u := strings.ToLower(p.remoteURL)
	return strings.Contains(u, "registry-1.docker.io") || strings.Contains(u, "docker.io")
}

func (p *upstreamProber) probeOCIWithChallenge(ctx context.Context, label, targetURL, accept string, rangeOnly bool, maxBytes int64) (string, probeOutcome) {
	out := p.doProbe(ctx, label, targetURL, accept, "", rangeOnly, maxBytes)
	if out.step.StatusCode != http.StatusUnauthorized {
		return "", out
	}
	// Повторяем запрос, чтобы получить WWW-Authenticate для обмена Bearer-токена
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return "", out
	}
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	resp, _, err := p.rt.HTTPClient.DoWithRedirectTrace(req, upstreamCheckStepTimeout)
	if err != nil {
		return "", out
	}
	challenge := resp.Header.Get("WWW-Authenticate")
	_ = resp.Body.Close()
	if !strings.HasPrefix(strings.ToLower(challenge), "bearer ") {
		return "", out
	}
	tok, err := p.exchangeOCIToken(ctx, challenge)
	if err != nil {
		out.step.Detail = appendDetail(out.step.Detail, "ошибка обмена OCI-токена: "+err.Error())
		return "", out
	}
	retry := p.doProbe(ctx, label, targetURL, accept, tok, rangeOnly, maxBytes)
	return tok, retry
}

func (p *upstreamProber) exchangeOCIToken(ctx context.Context, challenge string) (string, error) {
	params := make(map[string]string)
	for _, m := range wwwAuthKVRe.FindAllStringSubmatch(challenge, -1) {
		if len(m) == 3 {
			params[strings.ToLower(m[1])] = m[2]
		}
	}
	realm := params["realm"]
	if realm == "" {
		return "", errors.New("нет realm в WWW-Authenticate")
	}
	u, err := url.Parse(realm)
	if err != nil {
		return "", err
	}
	q := u.Query()
	if svc := params["service"]; svc != "" {
		q.Set("service", svc)
	}
	if sc := params["scope"]; sc != "" {
		q.Set("scope", sc)
	}
	u.RawQuery = q.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return "", err
	}
	if strings.EqualFold(p.auth.authType, "basic") && p.auth.username != "" {
		creds := base64.StdEncoding.EncodeToString([]byte(p.auth.username + ":" + p.auth.password))
		req.Header.Set("Authorization", "Basic "+creds)
	}
	resp, _, err := p.rt.HTTPClient.DoWithRedirectTrace(req, upstreamCheckStepTimeout)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	var payload struct {
		Token       string `json:"token"`
		AccessToken string `json:"access_token"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&payload); err != nil {
		return "", err
	}
	if payload.Token != "" {
		return payload.Token, nil
	}
	return payload.AccessToken, nil
}

func (p *upstreamProber) findCachedOCIManifest(ctx context.Context) (imageName, ref string) {
	if p.rt.Content == nil {
		return "", ""
	}
	assets, err := p.rt.Content.ListAssetsByRepo(ctx, p.repo.ID, "oci_manifest", "v2/")
	if err != nil {
		return "", ""
	}
	for _, a := range assets {
		trimmed := strings.TrimPrefix(a.Asset.Path, "v2/")
		idx := strings.LastIndex(trimmed, "/manifests/")
		if idx <= 0 {
			continue
		}
		img := trimmed[:idx]
		r := trimmed[idx+len("/manifests/"):]
		if img != "" && r != "" {
			return img, r
		}
	}
	return "", ""
}

func extractFirstOCIDigest(raw []byte) string {
	var m struct {
		Config *struct {
			Digest string `json:"digest"`
		} `json:"config"`
		Layers []struct {
			Digest string `json:"digest"`
		} `json:"layers"`
	}
	if json.Unmarshal(raw, &m) != nil {
		return ""
	}
	if len(m.Layers) > 0 && m.Layers[0].Digest != "" {
		return m.Layers[0].Digest
	}
	if m.Config != nil && m.Config.Digest != "" {
		return m.Config.Digest
	}
	return ""
}

func extractFirstChildManifestDigest(raw []byte) string {
	var idx struct {
		Manifests []struct {
			Digest   string `json:"digest"`
			Platform struct {
				Architecture string `json:"architecture"`
				OS           string `json:"os"`
			} `json:"platform"`
		} `json:"manifests"`
	}
	if json.Unmarshal(raw, &idx) != nil || len(idx.Manifests) == 0 {
		return ""
	}
	for _, m := range idx.Manifests {
		if m.Platform.OS == "linux" && m.Platform.Architecture == "amd64" && m.Digest != "" {
			return m.Digest
		}
	}
	return idx.Manifests[0].Digest
}

func (p *upstreamProber) checkMaven2(ctx context.Context) []UpstreamProbeStep {
	if cached := p.firstCachedAssetPath(ctx); cached != "" {
		out := p.doProbe(ctx, "Фрагмент кэшированного артефакта", p.remoteURL+"/"+cached, "*/*", "", true, upstreamCheckSampleBytes)
		return []UpstreamProbeStep{out.step}
	}
	metaURL := p.remoteURL + "/org/slf4j/slf4j-api/maven-metadata.xml"
	out := p.doProbe(ctx, "Метаданные Maven (slf4j-api)", metaURL, "application/xml, text/xml, */*", "", false, upstreamCheckMaxMetaBytes)
	if !out.step.OK && out.step.StatusCode == http.StatusNotFound {
		rootOut := p.doProbe(ctx, "Корневая страница Maven", p.remoteURL+"/", "text/html, */*", "", false, 64<<10)
		return []UpstreamProbeStep{rootOut.step}
	}
	return []UpstreamProbeStep{out.step}
}

func (p *upstreamProber) checkHelm(ctx context.Context) []UpstreamProbeStep {
	idxURL := p.remoteURL + "/index.yaml"
	out := p.doProbe(ctx, "Индекс Helm (index.yaml)", idxURL, "application/yaml, text/yaml, text/plain, */*", "", false, upstreamCheckMaxMetaBytes)
	steps := []UpstreamProbeStep{out.step}
	if !out.step.OK {
		return steps
	}
	if m := helmURLRe.FindStringSubmatch(string(out.body)); len(m) == 2 {
		chartURL := resolveRelativeURL(idxURL, strings.TrimSpace(m[1]))
		if chartURL != "" {
			sample := p.doProbe(ctx, "Фрагмент Helm-чарта (.tgz)", chartURL, "*/*", "", true, upstreamCheckSampleBytes)
			steps = append(steps, sample.step)
		}
	}
	return steps
}

func (p *upstreamProber) checkNuGet(ctx context.Context) []UpstreamProbeStep {
	idxURL := p.remoteURL
	if !strings.HasSuffix(strings.ToLower(idxURL), "index.json") {
		idxURL += "/v3/index.json"
	}
	out := p.doProbe(ctx, "NuGet v3 Service Index", idxURL, "application/json", "", false, upstreamCheckMaxMetaBytes)
	steps := []UpstreamProbeStep{out.step}
	if !out.step.OK {
		return steps
	}
	var idx struct {
		Resources []struct {
			ID   string `json:"@id"`
			Type string `json:"@type"`
		} `json:"resources"`
	}
	if json.Unmarshal(out.body, &idx) != nil {
		return steps
	}
	var pkgBase, searchURL string
	for _, r := range idx.Resources {
		if pkgBase == "" && strings.HasPrefix(r.Type, "PackageBaseAddress") {
			pkgBase = strings.TrimRight(r.ID, "/")
		}
		if searchURL == "" && strings.HasPrefix(r.Type, "SearchQueryService") {
			searchURL = r.ID
		}
	}
	if pkgBase != "" {
		pkgProbe := p.doProbe(ctx, "NuGet PackageBaseAddress", pkgBase+"/newtonsoft.json/index.json", "application/json", "", false, 64<<10)
		if !pkgProbe.step.OK && pkgProbe.step.StatusCode == http.StatusNotFound && searchURL != "" {
			pkgProbe = p.doProbe(ctx, "NuGet SearchQueryService", searchURL+"?q=a&take=1", "application/json", "", false, 64<<10)
		}
		steps = append(steps, pkgProbe.step)
	} else if searchURL != "" {
		sProbe := p.doProbe(ctx, "NuGet SearchQueryService", searchURL+"?q=a&take=1", "application/json", "", false, 64<<10)
		steps = append(steps, sProbe.step)
	}
	return steps
}

func (p *upstreamProber) checkGo(ctx context.Context) []UpstreamProbeStep {
	if cached := p.firstCachedAssetPath(ctx); cached != "" {
		out := p.doProbe(ctx, "Кэшированный артефакт GOPROXY", p.remoteURL+"/"+cached, "application/json, */*", "", true, upstreamCheckSampleBytes)
		return []UpstreamProbeStep{out.step}
	}
	out := p.doProbe(ctx, "GOPROXY (golang.org/x/text/@latest)", p.remoteURL+"/golang.org/x/text/@latest", "application/json", "", false, 64<<10)
	if !out.step.OK && out.step.StatusCode == http.StatusNotFound {
		rootOut := p.doProbe(ctx, "Корневая страница GOPROXY", p.remoteURL+"/", "text/plain, text/html, */*", "", false, 64<<10)
		return []UpstreamProbeStep{rootOut.step}
	}
	return []UpstreamProbeStep{out.step}
}

func (p *upstreamProber) checkCargo(ctx context.Context) []UpstreamProbeStep {
	cfgOut := p.doProbe(ctx, "Cargo config.json", p.remoteURL+"/config.json", "application/json", "", false, 64<<10)
	steps := []UpstreamProbeStep{cfgOut.step}
	if !cfgOut.step.OK {
		return steps
	}
	var cfg struct {
		DL string `json:"dl"`
	}
	_ = json.Unmarshal(cfgOut.body, &cfg)

	if strings.Contains(strings.ToLower(p.remoteURL), "crates.io") {
		idxOut := p.doProbe(ctx, "Индекс Cargo (it/oa/itoa)", p.remoteURL+"/it/oa/itoa", "text/plain, */*", "", false, 64<<10)
		steps = append(steps, idxOut.step)
		if idxOut.step.OK && cfg.DL != "" {
			dlBase := strings.TrimRight(cfg.DL, "/")
			dlURL := dlBase + "/itoa/1.0.11/download"
			if strings.Contains(dlBase, "{crate}") {
				dlURL = strings.NewReplacer("{crate}", "itoa", "{version}", "1.0.11").Replace(dlBase)
			}
			sample := p.doProbe(ctx, "Фрагмент crate (dl CDN)", dlURL, "*/*", "", true, upstreamCheckSampleBytes)
			steps = append(steps, sample.step)
		}
	}
	return steps
}

func (p *upstreamProber) checkRaw(ctx context.Context) []UpstreamProbeStep {
	if cached := p.firstCachedAssetPath(ctx); cached != "" {
		out := p.doProbe(ctx, "Фрагмент кэшированного файла", p.remoteURL+"/"+cached, "*/*", "", true, upstreamCheckSampleBytes)
		return []UpstreamProbeStep{out.step}
	}
	out := p.doProbe(ctx, "Корневая страница upstream", p.remoteURL+"/", "*/*", "", false, 64<<10)
	if !out.step.OK && (out.step.StatusCode == http.StatusForbidden || out.step.StatusCode == http.StatusNotFound) {
		out.step.Warning = true
		out.step.Detail = appendDetail(out.step.Detail, "листинг корня может быть отключён на стороне upstream; загрузите один файл через прокси для точной проверки пути")
	}
	return []UpstreamProbeStep{out.step}
}

func (p *upstreamProber) firstCachedAssetPath(ctx context.Context) string {
	if p.rt.Content == nil {
		return ""
	}
	assets, err := p.rt.Content.ListAssetsByRepo(ctx, p.repo.ID, "", "")
	if err != nil || len(assets) == 0 {
		return ""
	}
	return strings.TrimLeft(assets[0].Asset.Path, "/")
}

func sameHost(a, b string) bool {
	ua, ea := url.Parse(a)
	ub, eb := url.Parse(b)
	return ea == nil && eb == nil && strings.EqualFold(ua.Host, ub.Host)
}

func resolveRelativeURL(baseStr, refStr string) string {
	base, err := url.Parse(baseStr)
	if err != nil {
		return ""
	}
	ref, err := url.Parse(refStr)
	if err != nil {
		return ""
	}
	return base.ResolveReference(ref).String()
}

func stripQueryAndUserinfo(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	u.User = nil
	u.RawQuery = ""
	return u.String()
}

func appendDetail(existing, add string) string {
	if existing == "" {
		return add
	}
	return existing + " · " + add
}

func describeProbeError(err error) string {
	switch {
	case errors.Is(err, httpclient.ErrMetadataAccess):
		return "заблокировано политикой безопасности (cloud metadata)"
	case errors.Is(err, httpclient.ErrSSRFBlocked):
		return "заблокировано Anti-SSRF (" + err.Error() + ")"
	case errors.Is(err, context.DeadlineExceeded):
		return "превышено время ожидания ответа от upstream"
	default:
		return err.Error()
	}
}
