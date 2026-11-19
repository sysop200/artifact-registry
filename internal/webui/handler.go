package webui

import (
	"embed"
	"io/fs"
	"net/http"
)

//go:embed index.html
var embeddedFiles embed.FS

// Handler обслуживает встроенный одностраничный Web UI.
type Handler struct {
	fileServer http.Handler
}

// NewHandler инициализирует HTTP-обработчик статических ресурсов Web UI из //go:embed.
func NewHandler() (*Handler, error) {
	sub, err := fs.Sub(embeddedFiles, ".")
	if err != nil {
		return nil, err
	}
	return &Handler{
		fileServer: http.FileServer(http.FS(sub)),
	}, nil
}

// ServeHTTP отдает главную страницу SPA-интерфейса с защитными заголовками.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; script-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src 'self'")

	if r.URL.Path == "/" || r.URL.Path == "/ui" || r.URL.Path == "/ui/" {
		data, err := embeddedFiles.ReadFile("index.html")
		if err != nil {
			http.Error(w, "UI template not found", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(data) // #nosec G705 -- Статический встроенный HTML-шаблон из //go:embed
		return
	}

	h.fileServer.ServeHTTP(w, r)
}
