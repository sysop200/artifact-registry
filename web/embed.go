package web

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var distFiles embed.FS

// DistFS возвращает файловую систему собранного React SPA (web/dist).
func DistFS() (fs.FS, error) {
	return fs.Sub(distFiles, "dist")
}
