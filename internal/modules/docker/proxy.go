package docker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"artifact-registry/internal/domain"
	"artifact-registry/internal/infrastructure/database"
	"artifact-registry/internal/infrastructure/storage"
	"artifact-registry/pkg/singleflight"

	"github.com/google/uuid"
)

const defaultManifestCacheTTL = 5 * time.Minute

var (
	bearerChallengeRegex = regexp.MustCompile(`([a-zA-Z]+)="([^"]*)"`)
	// Строгие регулярные выражения по спецификации OCI Distribution (защита от Path Traversal и SSRF)
	validOCIImageRegex     = regexp.MustCompile(`^[a-z0-9]+([._-][a-z0-9]+)*(/[a-z0-9]+([._-][a-z0-9]+)*)*$`)
	validOCIReferenceRegex = regexp.MustCompile(`^(sha256:[a-f0-9]{64}|[a-zA-Z0-9_][a-zA-Z0-9._-]{0,127})$`)
)

// UpstreamProxy управляет проксированием и кэшированием образов из внешних OCI-реестров.
type UpstreamProxy struct {
	db         *database.PostgresDB
	blobStore  storage.BlobStore
	httpClient *http.Client
	sfGroup    *singleflight.Group[string]
}

// NewUpstreamProxy инициализирует прокси-клиент для OCI-реестров.
func NewUpstreamProxy(db *database.PostgresDB, blobStore storage.BlobStore) *UpstreamProxy {
	return &UpstreamProxy{
		db:        db,
		blobStore: blobStore,
		httpClient: &http.Client{
			Timeout: 10 * time.Minute,
		},
		sfGroup: singleflight.NewGroup[string](),
	}
}

// buildSafeUpstreamURL валидирует базовый URL репозитория и сегменты пути для предотвращения SSRF.
func buildSafeUpstreamURL(rawBaseURL string, pathSegments ...string) (string, error) {
	parsedBase, err := url.Parse(strings.TrimSpace(rawBaseURL))
	if err != nil {
		return "", fmt.Errorf("invalid upstream base url: %w", err)
	}
	if parsedBase.Scheme != "http" && parsedBase.Scheme != "https" {
		return "", fmt.Errorf("unsupported upstream url scheme: %s", parsedBase.Scheme)
	}
	if parsedBase.Host == "" {
		return "", errors.New("empty upstream host")
	}

	fullPath, err := url.JoinPath(parsedBase.Path, pathSegments...)
	if err != nil {
		return "", fmt.Errorf("join upstream path: %w", err)
	}
	parsedBase.Path = fullPath
	parsedBase.RawQuery = ""
	parsedBase.Fragment = ""

	return parsedBase.String(), nil
}

// FetchBlob гарантирует наличие слоя в локальном BlobStore (скачивает из upstream при отсутствии).
func (p *UpstreamProxy) FetchBlob(ctx context.Context, repo *domain.Repository, imageName, digest string) error {
	if !validOCIImageRegex.MatchString(imageName) {
		return fmt.Errorf("invalid OCI image name: %s", imageName)
	}
	if !validDigestRegex.MatchString(digest) {
		return fmt.Errorf("invalid OCI digest: %s", digest)
	}

	sha256Hex := strings.TrimPrefix(digest, "sha256:")

	exists, err := p.blobStore.Exists(ctx, sha256Hex)
	if err == nil && exists {
		return nil
	}

	sfKey := fmt.Sprintf("blob:%s:%s", repo.Key, digest)
	_, err = p.sfGroup.Do(sfKey, func() (string, error) {
		if ok, _ := p.blobStore.Exists(ctx, sha256Hex); ok {
			return sha256Hex, nil
		}

		normImage := normalizeUpstreamImageName(repo.UpstreamURL, imageName)
		targetURL, err := buildSafeUpstreamURL(repo.UpstreamURL, "v2", normImage, "blobs", digest)
		if err != nil {
			return "", err
		}

		resp, err := p.doAuthenticatedRequest(ctx, http.MethodGet, targetURL, nil)
		if err != nil {
			return "", fmt.Errorf("upstream blob request: %w", err)
		}
		defer func() { _ = resp.Body.Close() }()

		if resp.StatusCode == http.StatusNotFound {
			return "", storage.ErrBlobNotFound
		}
		if resp.StatusCode != http.StatusOK {
			return "", fmt.Errorf("upstream returned unexpected status %d for blob %s", resp.StatusCode, digest)
		}

		actualSHA, md5Hex, sizeBytes, err := p.blobStore.Put(ctx, resp.Body, sha256Hex)
		if err != nil {
			return "", fmt.Errorf("cache upstream blob: %w", err)
		}

		art := &domain.Artifact{
			ID:          uuid.New(),
			SHA256:      actualSHA,
			MD5:         md5Hex,
			SizeBytes:   sizeBytes,
			StoragePath: actualSHA,
		}
		_ = p.db.LinkArtifactToRepository(ctx, repo.ID, fmt.Sprintf("blobs/sha256:%s", actualSHA), art)

		return actualSHA, nil
	})

	return err
}

// FetchManifest возвращает манифест из локального кэша или загружает его из upstream-реестра.
func (p *UpstreamProxy) FetchManifest(ctx context.Context, repo *domain.Repository, imageName, reference string, acceptHeaders []string) (*database.OCIManifest, error) {
	if !validOCIImageRegex.MatchString(imageName) {
		return nil, fmt.Errorf("invalid OCI image name: %s", imageName)
	}
	if !validOCIReferenceRegex.MatchString(reference) {
		return nil, fmt.Errorf("invalid OCI manifest reference: %s", reference)
	}

	isDigestRef := strings.HasPrefix(reference, "sha256:")

	cached, err := p.db.GetOCIManifest(ctx, repo.ID, imageName, reference)
	if err == nil && cached != nil {
		if isDigestRef || time.Since(cached.CreatedAt) < defaultManifestCacheTTL {
			if ok, _ := p.blobStore.Exists(ctx, cached.BlobSHA256); ok {
				return cached, nil
			}
		}
	}

	sfKey := fmt.Sprintf("manifest:%s:%s:%s", repo.Key, imageName, reference)
	_, sfErr := p.sfGroup.Do(sfKey, func() (string, error) {
		normImage := normalizeUpstreamImageName(repo.UpstreamURL, imageName)
		targetURL, err := buildSafeUpstreamURL(repo.UpstreamURL, "v2", normImage, "manifests", reference)
		if err != nil {
			return "", err
		}

		headers := make(http.Header)
		if len(acceptHeaders) > 0 {
			for _, h := range acceptHeaders {
				headers.Add("Accept", h)
			}
		} else {
			headers.Add("Accept", "application/vnd.oci.image.manifest.v1+json")
			headers.Add("Accept", "application/vnd.oci.image.index.v1+json")
			headers.Add("Accept", "application/vnd.docker.distribution.manifest.v2+json")
			headers.Add("Accept", "application/vnd.docker.distribution.manifest.list.v2+json")
		}

		resp, err := p.doAuthenticatedRequest(ctx, http.MethodGet, targetURL, headers)
		if err != nil {
			return "", fmt.Errorf("upstream manifest request: %w", err)
		}
		defer func() { _ = resp.Body.Close() }()

		if resp.StatusCode == http.StatusNotFound {
			return "", domain.ErrArtifactNotFound
		}
		if resp.StatusCode != http.StatusOK {
			return "", fmt.Errorf("upstream returned status %d for manifest %s", resp.StatusCode, reference)
		}

		limitedBody := io.LimitReader(resp.Body, 4*1024*1024)
		sha256Hex, md5Hex, sizeBytes, err := p.blobStore.Put(ctx, limitedBody, "")
		if err != nil {
			return "", fmt.Errorf("store upstream manifest blob: %w", err)
		}

		digest := "sha256:" + sha256Hex
		mediaType := resp.Header.Get("Content-Type")
		if mediaType == "" {
			mediaType = "application/vnd.oci.image.manifest.v1+json"
		}

		manifestRecord := &database.OCIManifest{
			RepositoryID: repo.ID,
			ImageName:    imageName,
			Reference:    reference,
			Digest:       digest,
			MediaType:    mediaType,
			SizeBytes:    sizeBytes,
			BlobSHA256:   sha256Hex,
		}

		if err := p.db.SaveOCIManifest(ctx, manifestRecord, false); err != nil {
			return "", fmt.Errorf("save cached manifest metadata: %w", err)
		}

		art := &domain.Artifact{
			ID:          uuid.New(),
			SHA256:      sha256Hex,
			MD5:         md5Hex,
			SizeBytes:   sizeBytes,
			StoragePath: sha256Hex,
		}
		_ = p.db.LinkArtifactToRepository(ctx, repo.ID, fmt.Sprintf("manifests/%s/%s", imageName, reference), art)

		return digest, nil
	})

	if sfErr != nil {
		if cached != nil && !errors.Is(sfErr, domain.ErrArtifactNotFound) {
			if ok, _ := p.blobStore.Exists(ctx, cached.BlobSHA256); ok {
				return cached, nil
			}
		}
		return nil, sfErr
	}

	return p.db.GetOCIManifest(ctx, repo.ID, imageName, reference)
}

// doAuthenticatedRequest выполняет запрос к upstream и при получении 401 выполняет OCI Bearer Token handshake.
func (p *UpstreamProxy) doAuthenticatedRequest(ctx context.Context, method, targetURL string, headers http.Header) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, targetURL, nil) // #nosec G107 G704 -- Базовый URL задан администратором, сегменты пути прошли строгую валидацию OCI
	if err != nil {
		return nil, err
	}
	for k, vals := range headers {
		for _, v := range vals {
			req.Header.Add(k, v)
		}
	}

	resp, err := p.httpClient.Do(req) // #nosec G107 G704 -- Запрос строго к настроенному upstream-реестру
	if err != nil {
		return nil, err
	}

	if resp.StatusCode != http.StatusUnauthorized {
		return resp, nil
	}

	wwwAuth := resp.Header.Get("WWW-Authenticate")
	_ = resp.Body.Close()

	if !strings.HasPrefix(wwwAuth, "Bearer ") {
		return nil, fmt.Errorf("unsupported upstream WWW-Authenticate challenge: %s", wwwAuth)
	}

	token, err := p.fetchBearerToken(ctx, wwwAuth)
	if err != nil {
		return nil, fmt.Errorf("fetch upstream bearer token: %w", err)
	}

	retryReq, err := http.NewRequestWithContext(ctx, method, targetURL, nil) // #nosec G107 G704 -- Повторный запрос на валидированный URL
	if err != nil {
		return nil, err
	}
	for k, vals := range headers {
		for _, v := range vals {
			retryReq.Header.Add(k, v)
		}
	}
	retryReq.Header.Set("Authorization", "Bearer "+token)

	return p.httpClient.Do(retryReq) // #nosec G107 G704 -- Повторный запрос с полученным Bearer-токеном
}

// fetchBearerToken запрашивает анонимный pull-токен по параметрам из заголовка WWW-Authenticate.
func (p *UpstreamProxy) fetchBearerToken(ctx context.Context, wwwAuth string) (string, error) {
	params := make(map[string]string)
	matches := bearerChallengeRegex.FindAllStringSubmatch(wwwAuth, -1)
	for _, m := range matches {
		if len(m) == 3 {
			params[strings.ToLower(m[1])] = m[2]
		}
	}

	realm, ok := params["realm"]
	if !ok || realm == "" {
		return "", errors.New("missing realm in WWW-Authenticate header")
	}

	tokenURL, err := url.Parse(realm)
	if err != nil {
		return "", fmt.Errorf("parse realm url: %w", err)
	}
	if tokenURL.Scheme != "http" && tokenURL.Scheme != "https" {
		return "", fmt.Errorf("invalid realm scheme: %s", tokenURL.Scheme)
	}

	q := tokenURL.Query()
	if service, ok := params["service"]; ok && service != "" {
		q.Set("service", service)
	}
	if scope, ok := params["scope"]; ok && scope != "" {
		q.Set("scope", scope)
	}
	tokenURL.RawQuery = q.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, tokenURL.String(), nil) // #nosec G107 G704 -- Realm URL получен из заголовка WWW-Authenticate доверенного upstream
	if err != nil {
		return "", err
	}

	resp, err := p.httpClient.Do(req) // #nosec G107 G704 -- Запрос токена аутентификации OCI
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("token endpoint returned status %d", resp.StatusCode)
	}

	var tokenPayload struct {
		Token       string `json:"token"`
		AccessToken string `json:"access_token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&tokenPayload); err != nil {
		return "", fmt.Errorf("decode token response: %w", err)
	}

	if tokenPayload.Token != "" {
		return tokenPayload.Token, nil
	}
	if tokenPayload.AccessToken != "" {
		return tokenPayload.AccessToken, nil
	}

	return "", errors.New("empty token in auth response")
}

// normalizeUpstreamImageName добавляет префикс "library/" для официальных образов Docker Hub при запросе без namespace.
func normalizeUpstreamImageName(upstreamURL, imageName string) string {
	if strings.Contains(upstreamURL, "docker.io") && !strings.Contains(imageName, "/") {
		return "library/" + imageName
	}
	return imageName
}
