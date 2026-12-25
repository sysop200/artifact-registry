package repository

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"artifact-registry/internal/events"
	"artifact-registry/internal/httpclient"

	"github.com/google/uuid"
	"github.com/maypok86/otter"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"golang.org/x/sync/singleflight"
)

var (
	proxyMetaCacheHits = promauto.NewCounter(prometheus.CounterOpts{
		Name: "artifact_registry_proxy_meta_cache_hits_total",
		Help: "Количество попаданий в in-memory кэш метаданных прокси-репозиториев",
	})
	proxyMetaCacheMisses = promauto.NewCounter(prometheus.CounterOpts{
		Name: "artifact_registry_proxy_meta_cache_misses_total",
		Help: "Количество промахов in-memory кэша метаданных прокси-репозиториев",
	})
)

const (
	autoBlockInitialBackoff = 40 * time.Second
	autoBlockMaxBackoff     = 1 * time.Hour
	autoBlockThreshold      = 2 // количество последовательных сбоев для включения Auto-Block
	metaCacheMaxTTL         = 60 * time.Second
)

type negCacheEntry struct {
	cacheToken string
	expiresAt  time.Time
}

type metaCacheEntry struct {
	asset      *AssetWithBlob
	cacheToken string
	expiresAt  time.Time
}

type autoBlockState struct {
	consecutiveErrors int
	blockedUntil      time.Time
	lastError         string
}

// ProxyEngine реализует кэширующее проксирование upstream с singleflight, двухуровневым TTL,
// условными запросами 304, Negative Cache (otter), Auto-Block и graceful fallback на устаревший кэш.
type ProxyEngine struct {
	manager *Manager
	content *ContentService
	client  *httpclient.Client
	logger  *slog.Logger

	sf        singleflight.Group
	negCache  otter.Cache[string, negCacheEntry]
	metaCache otter.Cache[string, metaCacheEntry]

	abMu   sync.RWMutex
	blocks map[uuid.UUID]*autoBlockState
}

func NewProxyEngine(mgr *Manager, content *ContentService, client *httpclient.Client, logger *slog.Logger) (*ProxyEngine, error) {
	nc, err := otter.MustBuilder[string, negCacheEntry](20_000).Build()
	if err != nil {
		return nil, fmt.Errorf("init negative cache: %w", err)
	}
	mc, err := otter.MustBuilder[string, metaCacheEntry](10_000).Build()
	if err != nil {
		nc.Close()
		return nil, fmt.Errorf("init meta cache: %w", err)
	}
	pe := &ProxyEngine{
		manager:   mgr,
		content:   content,
		client:    client,
		logger:    logger,
		negCache:  nc,
		metaCache: mc,
		blocks:    make(map[uuid.UUID]*autoBlockState),
	}
	mgr.SetProxyHooks(pe.Status, pe.InvalidateRepository)
	return pe, nil
}

// SetEventBus подписывает кэш метаданных на события обновления/удаления ассетов для немедленной инвалидации.
func (p *ProxyEngine) SetEventBus(bus *events.Bus) {
	if bus == nil {
		return
	}
	invalidate := func(ev events.Event) {
		payload, ok := ev.Payload.(AssetEventPayload)
		if !ok || payload.Path == "" {
			return
		}
		p.metaCache.Delete(payload.RepositoryID.String() + ":" + payload.Path)
	}
	bus.Subscribe("asset.stored", invalidate)
	bus.Subscribe("asset.deleted", invalidate)
}

// Close освобождает ресурсы кэшей.
func (p *ProxyEngine) Close() {
	p.negCache.Close()
	p.metaCache.Close()
}

// Status возвращает текущее состояние Auto-Block для proxy-репозитория.
func (p *ProxyEngine) Status(repoID uuid.UUID) *ProxyStatus {
	p.abMu.RLock()
	st, ok := p.blocks[repoID]
	if !ok {
		p.abMu.RUnlock()
		return &ProxyStatus{}
	}
	now := time.Now().UTC()
	out := &ProxyStatus{
		AutoBlocked:       st.blockedUntil.After(now),
		ConsecutiveErrors: st.consecutiveErrors,
		LastError:         st.lastError,
	}
	if st.blockedUntil.After(now) {
		t := st.blockedUntil
		out.BlockedUntil = &t
	}
	p.abMu.RUnlock()
	return out
}

// InvalidateRepository сбрасывает Auto-Block и очищает Negative Cache для репозитория.
func (p *ProxyEngine) InvalidateRepository(repoID uuid.UUID) {
	p.abMu.Lock()
	delete(p.blocks, repoID)
	p.abMu.Unlock()
	// Negative cache и meta cache записи также проверяют repo.CacheToken, поэтому при смене cache_token
	// старые записи автоматически перестают действовать; дополнительно очищаем для экономии памяти.
	p.negCache.Clear()
	p.metaCache.Clear()
}

func (p *ProxyEngine) metaCacheTTL(repo *Repository, isMetadata bool) time.Duration {
	if repo.Config.Proxy == nil {
		return 0
	}
	maxAgeMin := repo.Config.Proxy.ContentMaxAgeMinutes
	if isMetadata {
		maxAgeMin = repo.Config.Proxy.MetadataMaxAgeMinutes
	}
	if maxAgeMin == 0 {
		return 0
	}
	if maxAgeMin < 0 {
		return metaCacheMaxTTL
	}
	ttl := time.Duration(maxAgeMin) * time.Minute
	if ttl > metaCacheMaxTTL {
		return metaCacheMaxTTL
	}
	return ttl
}

func (p *ProxyEngine) putMetaCache(repo *Repository, cleanPath string, ab *AssetWithBlob, isMetadata bool) {
	if ab == nil {
		return
	}
	ttl := p.metaCacheTTL(repo, isMetadata)
	if ttl <= 0 {
		return
	}
	p.metaCache.Set(repo.ID.String()+":"+cleanPath, metaCacheEntry{
		asset:      ab,
		cacheToken: repo.CacheToken,
		expiresAt:  time.Now().UTC().Add(ttl),
	})
}

// ProxyFetchOptions задаёт форматные параметры при проксировании.
type ProxyFetchOptions struct {
	IsMetadata        bool
	Kind              string
	Component         *ComponentCoord
	OverrideURL       string // явный upstream URL (например, files.pythonhosted.org для PyPI или CDN для npm)
	Headers           map[string]string
	Transform         func(body io.Reader, contentType string) (io.Reader, error)
	RejectHTML        bool // отклонять text/html ответы upstream (не кэшировать HTML-листинги и HTML-заглушки)
	RejectDirRedirect bool // отклонять text/html ответы, если finalURL после редиректа оканчивается на '/'
}

// Fetch получает артефакт из локального кэша или запрашивает его у upstream через singleflight.
func (p *ProxyEngine) Fetch(ctx context.Context, repo *Repository, assetPath, rawQuery string, opts ProxyFetchOptions) (*AssetWithBlob, error) {
	if repo.Type != TypeProxy || repo.Config.Proxy == nil {
		return nil, ErrInvalidConfiguration
	}
	cleanPath, err := NormalizeAssetPath(assetPath)
	if err != nil || cleanPath == "" {
		return nil, ErrInvalidPath
	}

	// 1. Проверяем in-memory кэш горячих метаданных, затем локальный кэш в БД
	metaKey := repo.ID.String() + ":" + cleanPath
	if entry, ok := p.metaCache.Get(metaKey); ok {
		if entry.cacheToken == repo.CacheToken && time.Now().UTC().Before(entry.expiresAt) && p.isFresh(repo, entry.asset, opts.IsMetadata) {
			proxyMetaCacheHits.Inc()
			return entry.asset, nil
		}
		p.metaCache.Delete(metaKey)
	}
	proxyMetaCacheMisses.Inc()

	cached, cacheErr := p.content.GetAssetByPath(ctx, repo.ID, cleanPath)
	hasCached := cacheErr == nil && cached != nil

	if hasCached && p.isFresh(repo, cached, opts.IsMetadata) {
		p.putMetaCache(repo, cleanPath, cached, opts.IsMetadata)
		return cached, nil
	}

	// 2. Ручная блокировка или активный Auto-Block → graceful fallback на stale-кэш
	if repo.Config.Proxy.Blocked || p.isAutoBlocked(repo.ID) {
		if hasCached {
			p.logger.Warn("serving stale cached artifact while proxy is blocked", "repo", repo.Name, "path", cleanPath)
			return cached, nil
		}
		p.logger.Warn("proxy request rejected: upstream is blocked and no cached copy exists",
			"repo", repo.Name,
			"path", cleanPath,
			"manual_blocked", repo.Config.Proxy.Blocked,
			"auto_blocked", p.isAutoBlocked(repo.ID),
		)
		return nil, ErrUpstreamUnavailable
	}

	// 3. Negative Cache (404)
	negKey := repo.ID.String() + ":" + cleanPath
	if repo.Config.Proxy.NegativeCacheEnabled && !hasCached {
		if entry, ok := p.negCache.Get(negKey); ok {
			if entry.cacheToken == repo.CacheToken && time.Now().UTC().Before(entry.expiresAt) {
				return nil, ErrAssetNotFound
			}
		}
	}

	// 4. Singleflight защита от Thundering Herd
	sfKey := repo.ID.String() + ":" + cleanPath + "?" + rawQuery
	res, err, _ := p.sf.Do(sfKey, func() (any, error) {
		// Повторная проверка кэша внутри singleflight (если соседняя горутина только что загрузила файл)
		if fresh, fErr := p.content.GetAssetByPath(ctx, repo.ID, cleanPath); fErr == nil && p.isFresh(repo, fresh, opts.IsMetadata) {
			return fresh, nil
		}
		return p.fetchFromUpstream(ctx, repo, cleanPath, rawQuery, cached, opts, negKey)
	})
	if err != nil {
		return nil, err
	}
	return res.(*AssetWithBlob), nil
}

func (p *ProxyEngine) isFresh(repo *Repository, ab *AssetWithBlob, isMetadata bool) bool {
	if ab == nil || repo.Config.Proxy == nil {
		return false
	}
	// Сброс кэша через InvalidateCache меняет repo.CacheToken
	if tok, _ := ab.Asset.Attributes["cache_token"].(string); tok != repo.CacheToken {
		return false
	}
	maxAgeMin := repo.Config.Proxy.ContentMaxAgeMinutes
	if isMetadata {
		maxAgeMin = repo.Config.Proxy.MetadataMaxAgeMinutes
	}
	if maxAgeMin < 0 {
		// -1 = кэшировать бесконечно (иммутабельные релизы)
		return true
	}
	lastVerified := ab.Asset.UpdatedAt
	if lvStr, ok := ab.Asset.Attributes["last_verified"].(string); ok {
		if parsed, err := time.Parse(time.RFC3339Nano, lvStr); err == nil {
			lastVerified = parsed
		}
	}
	return time.Since(lastVerified) < time.Duration(maxAgeMin)*time.Minute
}

func (p *ProxyEngine) isAutoBlocked(repoID uuid.UUID) bool {
	p.abMu.RLock()
	st, ok := p.blocks[repoID]
	blocked := ok && st.blockedUntil.After(time.Now().UTC())
	p.abMu.RUnlock()
	return blocked
}

func (p *ProxyEngine) recordUpstreamSuccess(repoID uuid.UUID) {
	p.abMu.Lock()
	delete(p.blocks, repoID)
	p.abMu.Unlock()
}

func (p *ProxyEngine) recordUpstreamFailure(repo *Repository, err error) {
	if repo.Config.Proxy == nil || !repo.Config.Proxy.AutoBlock {
		return
	}
	p.abMu.Lock()
	defer p.abMu.Unlock()
	st, ok := p.blocks[repo.ID]
	if !ok {
		st = &autoBlockState{}
		p.blocks[repo.ID] = st
	}
	st.consecutiveErrors++
	st.lastError = err.Error()
	if st.consecutiveErrors >= autoBlockThreshold {
		shift := st.consecutiveErrors - autoBlockThreshold
		if shift > 8 {
			shift = 8
		}
		backoff := autoBlockInitialBackoff << shift
		if backoff > autoBlockMaxBackoff {
			backoff = autoBlockMaxBackoff
		}
		st.blockedUntil = time.Now().UTC().Add(backoff)
		p.logger.Warn("proxy repository auto-blocked", "repo", repo.Name, "backoff", backoff, "error", err)
	}
}

func (p *ProxyEngine) fetchFromUpstream(
	ctx context.Context,
	repo *Repository,
	cleanPath, rawQuery string,
	cached *AssetWithBlob,
	opts ProxyFetchOptions,
	negKey string,
) (*AssetWithBlob, error) {
	targetURL := repo.Config.Proxy.RemoteURL + "/" + strings.TrimPrefix(cleanPath, "/")
	if opts.OverrideURL != "" {
		targetURL = opts.OverrideURL
	} else if rawQuery != "" {
		targetURL += "?" + rawQuery
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, fmt.Errorf("build upstream request: %w", err)
	}
	for k, v := range opts.Headers {
		req.Header.Set(k, v)
	}

	// Аутентификация на upstream (если настроена)
	if repo.Config.Proxy.AuthType != "" {
		pass, _ := p.manager.GetProxyPassword(ctx, repo)
		switch strings.ToLower(repo.Config.Proxy.AuthType) {
		case "basic":
			creds := base64.StdEncoding.EncodeToString([]byte(repo.Config.Proxy.Username + ":" + pass))
			req.Header.Set("Authorization", "Basic "+creds)
		case "bearer":
			if pass != "" {
				req.Header.Set("Authorization", "Bearer "+pass)
			}
		}
	}

	// Conditional Upstream Fetch (304 Not Modified)
	if cached != nil {
		if etag, _ := cached.Asset.Attributes["etag"].(string); etag != "" {
			req.Header.Set("If-None-Match", etag)
		}
		if lm, _ := cached.Asset.Attributes["last_modified"].(string); lm != "" {
			req.Header.Set("If-Modified-Since", lm)
		}
	}

	var (
		resp *http.Response
	)
	if opts.IsMetadata {
		resp, err = p.client.Do(req)
	} else {
		resp, err = p.client.DoStream(req)
	}
	if err != nil {
		p.recordUpstreamFailure(repo, err)
		if cached != nil {
			p.logger.Warn("upstream error, falling back to stale cache", "repo", repo.Name, "path", cleanPath, "url", targetURL, "error", err)
			return cached, nil
		}
		if errors.Is(err, httpclient.ErrSSRFBlocked) || errors.Is(err, httpclient.ErrMetadataAccess) {
			p.logger.Warn("proxy upstream request blocked by Anti-SSRF policy",
				"repo", repo.Name,
				"path", cleanPath,
				"url", targetURL,
				"error", err,
			)
			return nil, err
		}
		p.logger.Error("proxy upstream request failed",
			"repo", repo.Name,
			"path", cleanPath,
			"url", targetURL,
			"error", err,
		)
		return nil, fmt.Errorf("%w: %v", ErrUpstreamUnavailable, err)
	}
	defer func() { _ = resp.Body.Close() }()

	// 304 Not Modified — продлеваем свежесть кэша без повторного скачивания
	if resp.StatusCode == http.StatusNotModified && cached != nil {
		p.recordUpstreamSuccess(repo.ID)
		nowStr := time.Now().UTC().Format(time.RFC3339Nano)
		patch := map[string]any{
			"last_verified": nowStr,
			"cache_token":   repo.CacheToken,
		}
		if et := resp.Header.Get("ETag"); et != "" {
			patch["etag"] = et
		}
		_ = p.content.UpdateAssetAttributes(ctx, cached.Asset.ID, patch)
		cached.Asset.Attributes["last_verified"] = nowStr
		cached.Asset.Attributes["cache_token"] = repo.CacheToken
		p.putMetaCache(repo, cleanPath, cached, opts.IsMetadata)
		return cached, nil
	}

	// 404 / 410 — записываем в Negative Cache
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone {
		p.recordUpstreamSuccess(repo.ID)
		if repo.Config.Proxy.NegativeCacheEnabled {
			ttl := time.Duration(repo.Config.Proxy.NegativeCacheTTLMinutes) * time.Minute
			p.negCache.Set(negKey, negCacheEntry{
				cacheToken: repo.CacheToken,
				expiresAt:  time.Now().UTC().Add(ttl),
			})
		}
		return nil, ErrAssetNotFound
	}

	finalURL := targetURL
	finalHost := ""
	if resp.Request != nil && resp.Request.URL != nil {
		finalURL = resp.Request.URL.String()
		finalHost = resp.Request.URL.Host
	} else if parsed, pErr := url.Parse(targetURL); pErr == nil {
		finalHost = parsed.Host
	}

	// 5xx — ошибка upstream → Auto-Block + stale fallback
	if resp.StatusCode >= 500 {
		upErr := fmt.Errorf("upstream returned HTTP %d", resp.StatusCode)
		if finalHost != "" {
			upErr = fmt.Errorf("upstream returned HTTP %d (%s)", resp.StatusCode, finalHost)
		}
		p.recordUpstreamFailure(repo, upErr)
		if cached != nil {
			p.logger.Warn("upstream 5xx, falling back to stale cache", "repo", repo.Name, "path", cleanPath, "url", targetURL, "final_url", finalURL, "status", resp.StatusCode)
			return cached, nil
		}
		p.logger.Error("proxy upstream returned 5xx",
			"repo", repo.Name,
			"path", cleanPath,
			"url", targetURL,
			"final_url", finalURL,
			"status", resp.StatusCode,
		)
		return nil, fmt.Errorf("%w: %v", ErrUpstreamUnavailable, upErr)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		p.logger.Warn("proxy upstream returned unexpected HTTP status",
			"repo", repo.Name,
			"path", cleanPath,
			"url", targetURL,
			"final_url", finalURL,
			"status", resp.StatusCode,
		)
		if finalHost != "" {
			return nil, fmt.Errorf("%w: upstream returned HTTP %d (%s)", ErrUpstreamUnavailable, resp.StatusCode, finalHost)
		}
		return nil, fmt.Errorf("%w: upstream returned HTTP %d", ErrUpstreamUnavailable, resp.StatusCode)
	}

	respCT := strings.ToLower(strings.TrimSpace(strings.Split(resp.Header.Get("Content-Type"), ";")[0]))
	isHTMLResp := respCT == "text/html" || respCT == "application/xhtml+xml"
	isDirFinalURL := strings.HasSuffix(strings.Split(finalURL, "?")[0], "/")
	if isHTMLResp && (opts.RejectHTML || (opts.RejectDirRedirect && isDirFinalURL)) {
		p.recordUpstreamSuccess(repo.ID)
		p.logger.Warn("proxy rejected HTML directory/unexpected response",
			"repo", repo.Name,
			"path", cleanPath,
			"url", targetURL,
			"final_url", finalURL,
			"content_type", resp.Header.Get("Content-Type"),
		)
		if repo.Config.Proxy.NegativeCacheEnabled {
			ttl := time.Duration(repo.Config.Proxy.NegativeCacheTTLMinutes) * time.Minute
			p.negCache.Set(negKey, negCacheEntry{
				cacheToken: repo.CacheToken,
				expiresAt:  time.Now().UTC().Add(ttl),
			})
		}
		return nil, ErrAssetNotFound
	}

	p.recordUpstreamSuccess(repo.ID)

	var body io.Reader = resp.Body
	if opts.Transform != nil {
		transformed, tErr := opts.Transform(body, resp.Header.Get("Content-Type"))
		if tErr != nil {
			p.logger.Error("proxy response transform failed", "repo", repo.Name, "path", cleanPath, "url", targetURL, "final_url", finalURL, "error", tErr)
			return nil, tErr
		}
		body = transformed
	}

	attrs := map[string]any{
		"cache_token":   repo.CacheToken,
		"last_verified": time.Now().UTC().Format(time.RFC3339Nano),
		"upstream_url":  targetURL,
	}
	if et := resp.Header.Get("ETag"); et != "" {
		attrs["etag"] = et
	}
	if lm := resp.Header.Get("Last-Modified"); lm != "" {
		attrs["last_modified"] = lm
	}

	stored, err := p.content.PutAsset(ctx, repo, PutAssetRequest{
		Path:          cleanPath,
		Kind:          opts.Kind,
		ContentType:   resp.Header.Get("Content-Type"),
		Body:          NewLimitedUploadReader(body, DefaultMaxArtifactBytes),
		Component:     opts.Component,
		Attributes:    attrs,
		CreatedBy:     "proxy:" + repo.Name,
		SkipMIMECheck: opts.IsMetadata,
	})
	if err != nil {
		p.logger.Error("proxy failed to store fetched asset", "repo", repo.Name, "path", cleanPath, "url", targetURL, "final_url", finalURL, "error", err)
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, fmt.Errorf("%w: %v", ErrUpstreamUnavailable, err)
		}
		return nil, err
	}
	p.putMetaCache(repo, cleanPath, stored, opts.IsMetadata)
	return stored, nil
}
