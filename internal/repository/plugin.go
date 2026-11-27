package repository

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"sort"
	"sync"

	"artifact-registry/internal/blobstore"
	"artifact-registry/internal/events"
	"artifact-registry/internal/httpclient"
	"artifact-registry/internal/security"

	"github.com/google/uuid"
)

// UploadInput описывает данные, поступающие при загрузке артефакта через REST API / Web UI.
type UploadInput struct {
	Filename   string
	Directory  string
	Path       string
	Fields     map[string]string
	Body       io.Reader
	UploadedBy string
	ClientIP   string
}

// PluginRuntime предоставляет плагинам форматов доступ ко всем сервисам ядра репозиториев.
type PluginRuntime struct {
	Manager    *Manager
	Content    *ContentService
	Proxy      *ProxyEngine
	Browse     *BrowseService
	BlobMgr    *blobstore.Manager
	HTTPClient *httpclient.Client
	Sec        *security.Service
	Bus        *events.Bus
	Logger     *slog.Logger
	BaseURL    string
}

// FormatPlugin — единый контракт для всех форматов пакетов (v1: raw, apt, rpm, pypi, npm, oci; v2: maven2, helm, nuget).
type FormatPlugin interface {
	// Name возвращает канонический идентификатор формата ("raw", "apt", "rpm", ...).
	Name() string
	// Info возвращает метаданные формата для UI и OpenAPI.
	Info() FormatInfo
	// ValidateConfig проверяет и дополняет значениями по умолчанию конфигурацию репозитория.
	ValidateConfig(repoType string, cfg *RepositoryConfig) error
	// HandleHTTP обрабатывает протокольный запрос на /repository/{repo}/{path}.
	HandleHTTP(w http.ResponseWriter, r *http.Request, repo *Repository, assetPath string, rt *PluginRuntime)
	// HandleUpload обрабатывает загрузку артефакта через REST API / Web UI (/api/v1/components).
	HandleUpload(ctx context.Context, repo *Repository, in UploadInput, rt *PluginRuntime) (*Asset, error)
	// RebuildIndex выполняет полную пересборку форматных индексов/метаданных (например, APT Release, RPM repodata).
	RebuildIndex(ctx context.Context, repo *Repository, rt *PluginRuntime) error
	// OnAssetDeleted вызывается при удалении ассета (например, для триггера пересборки метаданных).
	OnAssetDeleted(ctx context.Context, repo *Repository, assetPath string, rt *PluginRuntime)
	// BuildSnippets формирует готовые сниппеты подключения/установки для карточки ассета/репозитория в UI.
	BuildSnippets(baseURL string, repo *Repository, asset *Asset) []Snippet
}

// PluginRegistry хранит зарегистрированные форматные плагины.
type PluginRegistry struct {
	mu      sync.RWMutex
	plugins map[string]FormatPlugin
}

func NewPluginRegistry() *PluginRegistry {
	return &PluginRegistry{
		plugins: make(map[string]FormatPlugin),
	}
}

func (r *PluginRegistry) Register(p FormatPlugin) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.plugins[p.Name()] = p
}

func (r *PluginRegistry) Get(format string) (FormatPlugin, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	p, ok := r.plugins[format]
	return p, ok
}

func (r *PluginRegistry) List() []FormatInfo {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]FormatInfo, 0, len(r.plugins))
	for _, p := range r.plugins {
		out = append(out, p.Info())
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// KVEntry — запись из таблицы format_kv.
type KVEntry struct {
	RepositoryID uuid.UUID
	Category     string
	Key          string
	Value        string
}
