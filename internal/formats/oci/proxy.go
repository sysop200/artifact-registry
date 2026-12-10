package oci

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"artifact-registry/internal/httpclient"
	"artifact-registry/internal/repository"
)

var wwwAuthParamRe = regexp.MustCompile(`(\w+)="([^"]*)"`)

func isDockerHub(repo *repository.Repository) bool {
	if repo.Config.OCI != nil && strings.EqualFold(repo.Config.OCI.IndexType, "HUB") {
		return true
	}
	if repo.Config.Proxy != nil {
		u := strings.ToLower(repo.Config.Proxy.RemoteURL)
		return strings.Contains(u, "registry-1.docker.io") || strings.Contains(u, "docker.io")
	}
	return false
}

func mapUpstreamImageName(repo *repository.Repository, image string) string {
	// Для Docker Hub официальные образы без слэша (например "alpine") находятся в пространстве library/alpine
	if isDockerHub(repo) && !strings.Contains(image, "/") {
		return "library/" + image
	}
	return image
}

func (h *Handler) fetchUpstreamWithAuth(ctx context.Context, repo *repository.Repository, method, upstreamPath, accept string) (*http.Response, error) {
	base := strings.TrimRight(repo.Config.Proxy.RemoteURL, "/")
	targetURL := base + upstreamPath

	doReq := func(bearer string) (*http.Response, error) {
		req, err := http.NewRequestWithContext(ctx, method, targetURL, nil)
		if err != nil {
			return nil, err
		}
		if accept != "" {
			req.Header.Set("Accept", accept)
		}
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		} else if repo.Config.Proxy.AuthType != "" {
			pass, _ := h.rt.Manager.GetProxyPassword(ctx, repo)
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
		return h.rt.HTTPClient.Do(req)
	}

	resp, err := doReq("")
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusUnauthorized {
		return resp, nil
	}

	// Обработка OCI / Docker Hub Bearer challenge (WWW-Authenticate: Bearer realm="...",service="...",scope="...")
	challenge := resp.Header.Get("WWW-Authenticate")
	_ = resp.Body.Close()
	if !strings.HasPrefix(strings.ToLower(challenge), "bearer ") {
		return nil, fmt.Errorf("upstream authentication required (%s)", challenge)
	}
	tok, err := h.exchangeUpstreamBearerToken(ctx, repo, challenge)
	if err != nil {
		return nil, err
	}
	return doReq(tok)
}

func (h *Handler) exchangeUpstreamBearerToken(ctx context.Context, repo *repository.Repository, challenge string) (string, error) {
	params := make(map[string]string)
	for _, m := range wwwAuthParamRe.FindAllStringSubmatch(challenge, -1) {
		if len(m) == 3 {
			params[strings.ToLower(m[1])] = m[2]
		}
	}
	realm := params["realm"]
	if realm == "" {
		return "", fmt.Errorf("missing realm in WWW-Authenticate header")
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
	if repo.Config.Proxy != nil && strings.EqualFold(repo.Config.Proxy.AuthType, "basic") && repo.Config.Proxy.Username != "" {
		pass, _ := h.rt.Manager.GetProxyPassword(ctx, repo)
		creds := base64.StdEncoding.EncodeToString([]byte(repo.Config.Proxy.Username + ":" + pass))
		req.Header.Set("Authorization", "Basic "+creds)
	}
	resp, err := h.rt.HTTPClient.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("upstream token exchange returned HTTP %d", resp.StatusCode)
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

func (h *Handler) handleProxyManifest(w http.ResponseWriter, r *http.Request, repo *repository.Repository, image, ref string) {
	cachePath := fmt.Sprintf("v2/%s/manifests/%s", image, ref)

	// Проверяем локальный кэш
	cached, cacheErr := h.rt.Content.GetAssetByPath(r.Context(), repo.ID, cachePath)
	if cacheErr == nil && cached != nil {
		if tok, _ := cached.Asset.Attributes["cache_token"].(string); tok == repo.CacheToken {
			isDigest := strings.HasPrefix(ref, "sha256:")
			maxAge := repo.Config.Proxy.MetadataMaxAgeMinutes
			if isDigest {
				maxAge = -1 // Манифесты по digest иммутабельны
			}
			if maxAge < 0 || time.Since(cached.Asset.UpdatedAt) < time.Duration(maxAge)*time.Minute {
				h.serveManifestAsset(w, r, cached)
				return
			}
		}
	}

	upstreamImg := mapUpstreamImageName(repo, image)
	upstreamPath := fmt.Sprintf("/v2/%s/manifests/%s", upstreamImg, ref)
	accept := r.Header.Get("Accept")
	if accept == "" {
		accept = strings.Join([]string{
			"application/vnd.oci.image.manifest.v1+json",
			"application/vnd.oci.image.index.v1+json",
			"application/vnd.docker.distribution.manifest.v2+json",
			"application/vnd.docker.distribution.manifest.list.v2+json",
		}, ", ")
	}

	sfKey := fmt.Sprintf("oci-manifest:%s:%s:%s", repo.ID, image, ref)
	val, err, _ := h.sf.Do(sfKey, func() (any, error) {
		resp, err := h.fetchUpstreamWithAuth(r.Context(), repo, http.MethodGet, upstreamPath, accept)
		if err != nil {
			if cached != nil {
				return cached, nil
			}
			return nil, err
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode == http.StatusNotFound {
			return nil, repository.ErrAssetNotFound
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			if cached != nil {
				return cached, nil
			}
			return nil, fmt.Errorf("upstream manifest HTTP %d", resp.StatusCode)
		}
		raw, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
		if err != nil {
			return nil, err
		}
		ct := resp.Header.Get("Content-Type")
		if ct == "" {
			ct = "application/vnd.oci.image.manifest.v1+json"
		}
		sum := sha256.Sum256(raw)
		digest := "sha256:" + hex.EncodeToString(sum[:])

		attrs := map[string]any{
			"cache_token":    repo.CacheToken,
			"oci.image":      image,
			"oci.tag":        ref,
			"oci.digest":     digest,
			"oci.media_type": ct,
		}
		// Сохраняем по digest
		digestPath := fmt.Sprintf("v2/%s/manifests/%s", image, digest)
		ab, err := h.rt.Content.PutAsset(r.Context(), repo, repository.PutAssetRequest{
			Path:             digestPath,
			Kind:             "oci_manifest",
			ContentType:      ct,
			Body:             bytes.NewReader(raw),
			Attributes:       attrs,
			CreatedBy:        "proxy:" + repo.Name,
			InternalMetadata: true,
			SkipMIMECheck:    true,
		})
		if err != nil {
			return nil, err
		}
		if ref != digest {
			ab, err = h.rt.Content.PutAsset(r.Context(), repo, repository.PutAssetRequest{
				Path:        cachePath,
				Kind:        "oci_manifest",
				ContentType: ct,
				Body:        bytes.NewReader(raw),
				Component: &repository.ComponentCoord{
					Namespace: image,
					Name:      image,
					Version:   ref,
					Kind:      "oci",
					Attributes: map[string]any{
						"digest":     digest,
						"media_type": ct,
					},
				},
				Attributes:       attrs,
				CreatedBy:        "proxy:" + repo.Name,
				InternalMetadata: true,
				SkipMIMECheck:    true,
			})
			if err != nil {
				return nil, err
			}
		}
		return ab, nil
	})
	if err != nil {
		if err == repository.ErrAssetNotFound {
			writeOCIError(w, http.StatusNotFound, "MANIFEST_UNKNOWN", "manifest unknown")
			return
		}
		if errors.Is(err, httpclient.ErrSSRFBlocked) || errors.Is(err, httpclient.ErrMetadataAccess) {
			h.rt.Logger.Warn("oci proxy manifest request blocked by Anti-SSRF policy",
				"repo", repo.Name, "image", image, "ref", ref, "error", err)
			writeOCIError(w, http.StatusForbidden, "DENIED", err.Error())
			return
		}
		h.rt.Logger.Error("oci proxy manifest fetch failed",
			"repo", repo.Name, "image", image, "ref", ref, "error", err)
		writeOCIError(w, http.StatusBadGateway, "UNKNOWN", err.Error())
		return
	}
	h.serveManifestAsset(w, r, val.(*repository.AssetWithBlob))
}

func (h *Handler) handleProxyBlob(w http.ResponseWriter, r *http.Request, repo *repository.Repository, image, digest string) {
	cachePath := fmt.Sprintf("v2/%s/blobs/%s", image, digest)
	if cached, err := h.rt.Content.GetAssetByPath(r.Context(), repo.ID, cachePath); err == nil {
		h.serveBlobAsset(w, r, cached, digest)
		return
	}
	// Проверяем, нет ли этого же digest в другом образе того же репозитория
	if cached, err := h.rt.Content.FindAssetBySHA256(r.Context(), repo.ID, digest); err == nil {
		h.serveBlobAsset(w, r, cached, digest)
		return
	}

	upstreamImg := mapUpstreamImageName(repo, image)
	upstreamPath := fmt.Sprintf("/v2/%s/blobs/%s", upstreamImg, digest)
	sfKey := fmt.Sprintf("oci-blob:%s:%s", repo.ID, digest)

	val, err, _ := h.sf.Do(sfKey, func() (any, error) {
		tmpFile, cleanup, err := h.fetchVerifiedUpstreamBlob(r.Context(), repo, upstreamPath, digest)
		if err != nil {
			return nil, err
		}
		defer cleanup()

		return h.rt.Content.PutAsset(r.Context(), repo, repository.PutAssetRequest{
			Path:        cachePath,
			Kind:        "oci_blob",
			ContentType: "application/octet-stream",
			Body:        tmpFile,
			Attributes: map[string]any{
				"cache_token": repo.CacheToken,
				"oci.image":   image,
				"oci.digest":  digest,
			},
			CreatedBy:        "proxy:" + repo.Name,
			InternalMetadata: true,
			SkipMIMECheck:    true,
		})
	})
	if err != nil {
		if err == repository.ErrAssetNotFound {
			writeOCIError(w, http.StatusNotFound, "BLOB_UNKNOWN", "blob unknown")
			return
		}
		if errors.Is(err, httpclient.ErrSSRFBlocked) || errors.Is(err, httpclient.ErrMetadataAccess) {
			h.rt.Logger.Warn("oci proxy blob request blocked by Anti-SSRF policy",
				"repo", repo.Name, "image", image, "digest", digest, "error", err)
			writeOCIError(w, http.StatusForbidden, "DENIED", err.Error())
			return
		}
		h.rt.Logger.Error("oci proxy blob fetch failed",
			"repo", repo.Name, "image", image, "digest", digest, "error", err)
		writeOCIError(w, http.StatusBadGateway, "UNKNOWN", err.Error())
		return
	}
	h.serveBlobAsset(w, r, val.(*repository.AssetWithBlob), digest)
}

func (h *Handler) fetchVerifiedUpstreamBlob(ctx context.Context, repo *repository.Repository, upstreamPath, digest string) (*os.File, func(), error) {
	if !strings.HasPrefix(strings.ToLower(digest), "sha256:") {
		return nil, func() {}, fmt.Errorf("unsupported oci blob digest algorithm: %s", digest)
	}
	resp, err := h.fetchUpstreamWithAuth(ctx, repo, http.MethodGet, upstreamPath, "")
	if err != nil {
		return nil, func() {}, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNotFound {
		return nil, func() {}, repository.ErrAssetNotFound
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, func() {}, fmt.Errorf("upstream blob HTTP %d", resp.StatusCode)
	}
	tmpFile, err := os.CreateTemp("", "ar-oci-proxy-blob-*")
	if err != nil {
		return nil, func() {}, fmt.Errorf("create temp file for oci blob: %w", err)
	}
	tmpPath := tmpFile.Name()
	cleanup := func() {
		_ = tmpFile.Close()
		_ = os.Remove(tmpPath)
	}

	hasher := sha256.New()
	if _, err := io.Copy(io.MultiWriter(tmpFile, hasher), resp.Body); err != nil {
		cleanup()
		return nil, func() {}, fmt.Errorf("stream upstream oci blob: %w", err)
	}
	actualDigest := "sha256:" + hex.EncodeToString(hasher.Sum(nil))
	if !strings.EqualFold(actualDigest, digest) {
		cleanup()
		return nil, func() {}, fmt.Errorf("upstream oci blob digest mismatch: expected %s, got %s", digest, actualDigest)
	}
	if _, err := tmpFile.Seek(0, io.SeekStart); err != nil {
		cleanup()
		return nil, func() {}, fmt.Errorf("rewind verified oci blob: %w", err)
	}
	return tmpFile, cleanup, nil
}
