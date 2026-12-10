package support

import (
	"archive/zip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"

	"artifact-registry/internal/blobstore"
	"artifact-registry/internal/config"
	"artifact-registry/internal/events"
	"artifact-registry/internal/repository"
)

// LogEntry — запись кольцевого буфера системных логов для Log Viewer и Support ZIP.
type LogEntry struct {
	Time    time.Time      `json:"time"`
	Level   string         `json:"level"`
	Message string         `json:"message"`
	Attrs   map[string]any `json:"attrs,omitempty"`
}

// LogHub хранит последние N лог-записей, управляет динамическим slog.LevelVar и транслирует логи по SSE.
type LogHub struct {
	levelVar *slog.LevelVar
	mu       sync.RWMutex
	entries  []LogEntry
	maxSize  int
	bus      *events.Bus
}

func NewLogHub(initialLevel slog.Level, maxSize int) *LogHub {
	if maxSize <= 0 {
		maxSize = 1000
	}
	lv := &slog.LevelVar{}
	lv.Set(initialLevel)
	return &LogHub{
		levelVar: lv,
		entries:  make([]LogEntry, 0, maxSize),
		maxSize:  maxSize,
	}
}

func (h *LogHub) SetBus(b *events.Bus) {
	h.mu.Lock()
	h.bus = b
	h.mu.Unlock()
}

func (h *LogHub) LevelVar() *slog.LevelVar { return h.levelVar }

func (h *LogHub) LevelString() string {
	return strings.ToLower(h.levelVar.Level().String())
}

func (h *LogHub) SetLevel(level string) error {
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "debug":
		h.levelVar.Set(slog.LevelDebug)
	case "info":
		h.levelVar.Set(slog.LevelInfo)
	case "warn", "warning":
		h.levelVar.Set(slog.LevelWarn)
	case "error":
		h.levelVar.Set(slog.LevelError)
	default:
		return fmt.Errorf("неизвестный уровень логирования %q (допустимы: debug, info, warn, error)", level)
	}
	return nil
}

func (h *LogHub) Record(e LogEntry) {
	h.mu.Lock()
	if len(h.entries) >= h.maxSize {
		copy(h.entries, h.entries[1:])
		h.entries[len(h.entries)-1] = e
	} else {
		h.entries = append(h.entries, e)
	}
	bus := h.bus
	h.mu.Unlock()

	if bus != nil {
		bus.Publish("log.entry", e)
	}
}

func (h *LogHub) Recent(limit int) []LogEntry {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if limit <= 0 || limit > len(h.entries) {
		limit = len(h.entries)
	}
	start := len(h.entries) - limit
	out := make([]LogEntry, limit)
	copy(out, h.entries[start:])
	return out
}

// TeeHandler оборачивает базовый slog.Handler и параллельно отправляет записи в LogHub.
type TeeHandler struct {
	base slog.Handler
	hub  *LogHub
}

func NewTeeHandler(base slog.Handler, hub *LogHub) *TeeHandler {
	return &TeeHandler{base: base, hub: hub}
}

func (t *TeeHandler) Enabled(ctx context.Context, lvl slog.Level) bool {
	return t.base.Enabled(ctx, lvl)
}

func (t *TeeHandler) Handle(ctx context.Context, r slog.Record) error {
	attrs := make(map[string]any)
	r.Attrs(func(a slog.Attr) bool {
		v := a.Value.Resolve().Any()
		if errVal, ok := v.(error); ok {
			v = errVal.Error()
		}
		attrs[a.Key] = v
		return true
	})
	t.hub.Record(LogEntry{
		Time:    r.Time.UTC(),
		Level:   r.Level.String(),
		Message: r.Message,
		Attrs:   attrs,
	})
	return t.base.Handle(ctx, r)
}

func (t *TeeHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return &TeeHandler{base: t.base.WithAttrs(attrs), hub: t.hub}
}

func (t *TeeHandler) WithGroup(name string) slog.Handler {
	return &TeeHandler{base: t.base.WithGroup(name), hub: t.hub}
}

// GenerateSupportZIP формирует диагностический архив Support ZIP (без секретов и паролей!).
func GenerateSupportZIP(
	ctx context.Context,
	w io.Writer,
	version string,
	startedAt time.Time,
	cfg *config.Config,
	blobMgr *blobstore.Manager,
	repoMgr *repository.Manager,
	logHub *LogHub,
	auditLogs ...any,
) error {
	zw := zip.NewWriter(w)

	writeJSON := func(name string, v any) error {
		f, err := zw.Create(name)
		if err != nil {
			return err
		}
		enc := json.NewEncoder(f)
		enc.SetIndent("", "  ")
		return enc.Encode(v)
	}

	// 1. sysinfo.json
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	if err := writeJSON("sysinfo.json", map[string]any{
		"version":         version,
		"generated_at":    time.Now().UTC().Format(time.RFC3339),
		"uptime_seconds":  int64(time.Since(startedAt).Seconds()),
		"go_version":      runtime.Version(),
		"os":              runtime.GOOS,
		"arch":            runtime.GOARCH,
		"cpus":            runtime.NumCPU(),
		"goroutines":      runtime.NumGoroutine(),
		"alloc_bytes":     mem.Alloc,
		"sys_bytes":       mem.Sys,
		"num_gc":          mem.NumGC,
	}); err != nil {
		return err
	}

	// 2. config.sanitized.json (все секреты и DSN замаскированы!)
	if cfg != nil {
		logLevel := ""
		if logHub != nil {
			logLevel = logHub.LevelString()
		}
		sanitized := map[string]any{
			"server": map[string]any{
				"host":        cfg.Server.Host,
				"port":        cfg.Server.Port,
				"base_url":    cfg.Server.BaseURL,
				"tls_enabled": cfg.Server.TLS.Enabled,
			},
			"database": map[string]any{
				"dsn":       "***REDACTED***",
				"max_conns": cfg.Database.MaxConns,
				"min_conns": cfg.Database.MinConns,
			},
			"storage": map[string]any{
				"data_dir":               cfg.Storage.DataDir,
				"default_blobstore_name": cfg.Storage.DefaultBlobStoreName,
				"fsync_writes":           cfg.Storage.FsyncWrites,
			},
			"security": map[string]any{
				"master_key":   "***REDACTED***",
				"jwt_secret":   "***REDACTED***",
				"csrf_enabled": cfg.Security.CSRFEnabled,
				"session_ttl":  cfg.Security.SessionTTL.String(),
			},
			"logging": map[string]any{
				"level":  logLevel,
				"format": cfg.Logging.Format,
			},
		}
		if err := writeJSON("config.sanitized.json", sanitized); err != nil {
			_ = zw.Close()
			return err
		}
	}

	// 3. blobstores.json & repositories.json
	if blobMgr != nil {
		if stores, err := blobMgr.List(ctx); err == nil {
			_ = writeJSON("blobstores.json", stores)
		}
	}
	if repoMgr != nil {
		_ = writeJSON("repositories.json", repoMgr.List())
	}

	// 4. goroutines.txt
	if f, err := zw.Create("goroutines.txt"); err == nil {
		buf := make([]byte, 2*1024*1024)
		n := runtime.Stack(buf, true)
		_, _ = f.Write(buf[:n])
	}

	// 5. recent.log (буфер в памяти) и хвост основного файла лога (до 2 МБ)
	if logHub != nil {
		if f, err := zw.Create("recent.log"); err == nil {
			for _, e := range logHub.Recent(500) {
				attrsJSON, _ := json.Marshal(e.Attrs)
				_, _ = fmt.Fprintf(f, "%s [%s] %s %s\n", e.Time.Format(time.RFC3339), e.Level, e.Message, string(attrsJSON))
			}
		}
	}
	if cfg != nil && strings.TrimSpace(cfg.Logging.File) != "" {
		if lf, err := os.Open(cfg.Logging.File); err == nil {
			defer func() { _ = lf.Close() }()
			if st, err := lf.Stat(); err == nil {
				const maxLogTail int64 = 2 * 1024 * 1024
				offset := int64(0)
				if st.Size() > maxLogTail {
					offset = st.Size() - maxLogTail
				}
				if _, err := lf.Seek(offset, io.SeekStart); err == nil {
					if f, err := zw.Create("registry.log"); err == nil {
						_, _ = io.CopyN(f, lf, maxLogTail)
					}
				}
			}
		}
	}

	// 6. audit_logs.json (журнал аудита)
	if len(auditLogs) > 0 && auditLogs[0] != nil {
		if err := writeJSON("audit_logs.json", auditLogs[0]); err != nil {
			_ = zw.Close()
			return err
		}
	}

	return zw.Close()
}
