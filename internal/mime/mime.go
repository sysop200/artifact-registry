package mime

import (
	"bytes"
	"fmt"
	stdmime "mime"
	"net/http"
	"path/filepath"
	"strings"
)

var extMap = map[string]string{
	".deb":   "application/vnd.debian.binary-package",
	".udeb":  "application/vnd.debian.binary-package",
	".rpm":   "application/x-rpm",
	".gz":    "application/gzip",
	".tgz":   "application/gzip",
	".bz2":   "application/x-bzip2",
	".xz":    "application/x-xz",
	".zst":   "application/zstd",
	".tar":   "application/x-tar",
	".zip":    "application/zip",
	".whl":    "application/zip",
	".egg":    "application/zip",
	".jar":    "application/java-archive",
	".war":    "application/java-archive",
	".ear":    "application/java-archive",
	".nupkg":  "application/zip",
	".snupkg": "application/zip",
	".crate":  "application/gzip",
	".mod":    "text/plain; charset=utf-8",
	".info":   "application/json",
	".pom":    "application/xml",
	".nuspec": "application/xml",
	".xml":    "application/xml",
	".json":  "application/json",
	".yaml":  "application/yaml",
	".yml":   "application/yaml",
	".asc":   "application/pgp-signature",
	".gpg":   "application/pgp-signature",
	".sig":   "application/pgp-signature",
	".txt":   "text/plain; charset=utf-8",
	".md":    "text/markdown; charset=utf-8",
	".html":  "text/html; charset=utf-8",
	".htm":   "text/html; charset=utf-8",
	".css":   "text/css; charset=utf-8",
	".js":    "application/javascript; charset=utf-8",
	".svg":   "image/svg+xml",
	".png":   "image/png",
	".jpg":   "image/jpeg",
	".jpeg":  "image/jpeg",
	".pdf":   "application/pdf",
	".sha512": "text/plain; charset=utf-8",
	".sha256": "text/plain; charset=utf-8",
	".sha1":   "text/plain; charset=utf-8",
	".md5":    "text/plain; charset=utf-8",
}

func detect(filename string, head []byte) string {
	base := filepath.Base(filename)
	lower := strings.ToLower(base)

	// Специальные файлы APT без расширения
	switch base {
	case "Packages", "Sources", "Release", "InRelease":
		return "text/plain; charset=utf-8"
	}

	ext := strings.ToLower(filepath.Ext(lower))
	if ct, ok := extMap[ext]; ok {
		return ct
	}
	if ext != "" {
		if ct := stdmime.TypeByExtension(ext); ct != "" {
			return ct
		}
	}
	if len(head) > 0 {
		return http.DetectContentType(head)
	}
	return "application/octet-stream"
}

// Validate проверяет соответствие magic bytes расширению и формату при strict == true.
func Validate(format, filename string, head []byte, strict bool) (string, error) {
	detected := detect(filename, head)
	if !strict || len(head) == 0 {
		return detected, nil
	}

	ext := strings.ToLower(filepath.Ext(filename))
	switch {
	case ext == ".deb" || ext == ".udeb":
		if len(head) < 8 || !bytes.Equal(head[:8], []byte("!<arch>\n")) {
			return "", fmt.Errorf("strict MIME check failed: %q is not a valid .deb archive (missing ar magic)", filename)
		}
	case ext == ".rpm":
		if len(head) < 4 || !bytes.Equal(head[:4], []byte{0xed, 0xab, 0xee, 0xdb}) {
			return "", fmt.Errorf("strict MIME check failed: %q is not a valid .rpm package (missing rpm lead magic)", filename)
		}
	case ext == ".gz" || ext == ".tgz" || ext == ".crate":
		if len(head) < 2 || head[0] != 0x1f || head[1] != 0x8b {
			return "", fmt.Errorf("strict MIME check failed: %q is not a valid gzip stream", filename)
		}
	case ext == ".zip" || ext == ".whl" || ext == ".jar" || ext == ".war" || ext == ".ear" || ext == ".nupkg" || ext == ".snupkg":
		if len(head) < 2 || head[0] != 'P' || head[1] != 'K' {
			return "", fmt.Errorf("strict MIME check failed: %q is not a valid zip archive", filename)
		}
	}
	return detected, nil
}
