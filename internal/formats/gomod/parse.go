package gomod

import (
	"archive/zip"
	"bufio"
	"bytes"
	"fmt"
	"io"
	"path"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	maxGoModBytes = 1 << 20
	maxZipEntries = 50000
)

// EscapePath кодирует путь модуля или версию согласно правилам GOPROXY:
// каждая заглавная ASCII-буква заменяется на '!' + строчную букву.
func EscapePath(s string) (string, error) {
	var b strings.Builder
	for _, r := range s {
		if r == '!' {
			return "", fmt.Errorf("недопустимый символ '!' в пути Go-модуля %q", s)
		}
		if r >= 'A' && r <= 'Z' {
			b.WriteByte('!')
			b.WriteRune(unicode.ToLower(r))
		} else {
			b.WriteRune(r)
		}
	}
	return b.String(), nil
}

// UnescapePath декодирует GOPROXY case-encoding (!a -> A).
func UnescapePath(s string) (string, error) {
	var b strings.Builder
	bang := false
	for _, r := range s {
		if bang {
			bang = false
			if r < 'a' || r > 'z' {
				return "", fmt.Errorf("некорректная escape-последовательность '!%c' в %q", r, s)
			}
			b.WriteRune(unicode.ToUpper(r))
			continue
		}
		if r == '!' {
			bang = true
			continue
		}
		if r >= 'A' && r <= 'Z' {
			return "", fmt.Errorf("неэкранированная заглавная буква '%c' в %q", r, s)
		}
		if !utf8.ValidRune(r) {
			return "", fmt.Errorf("некорректный символ UTF-8 в %q", s)
		}
		b.WriteRune(r)
	}
	if bang {
		return "", fmt.Errorf("незавершённая escape-последовательность '!' в %q", s)
	}
	return b.String(), nil
}

// RequestKind описывает тип GOPROXY HTTP-запроса.
type RequestKind string

const (
	ReqList   RequestKind = "list"
	ReqInfo   RequestKind = "info"
	ReqMod    RequestKind = "mod"
	ReqZip    RequestKind = "zip"
	ReqLatest RequestKind = "latest"
)

// ParsedRequest хранит разобранный путь GOPROXY.
type ParsedRequest struct {
	EscapedModule  string
	Module         string
	EscapedVersion string
	Version        string
	Kind           RequestKind
}

// ParseGoProxyPath разбирает пути:
//   - <module>/@v/list
//   - <module>/@v/<ver>.info
//   - <module>/@v/<ver>.mod
//   - <module>/@v/<ver>.zip
//   - <module>/@latest
func ParseGoProxyPath(rawPath string) (*ParsedRequest, error) {
	clean := strings.Trim(strings.TrimSpace(rawPath), "/")
	if clean == "" {
		return nil, fmt.Errorf("пустой путь GOPROXY")
	}
	if strings.HasSuffix(clean, "/@latest") {
		escMod := strings.TrimSuffix(clean, "/@latest")
		mod, err := UnescapePath(escMod)
		if err != nil || mod == "" {
			return nil, fmt.Errorf("некорректный путь модуля в %q: %v", rawPath, err)
		}
		if err := validateModulePath(mod); err != nil {
			return nil, err
		}
		return &ParsedRequest{
			EscapedModule: escMod,
			Module:        mod,
			Kind:          ReqLatest,
		}, nil
	}

	idx := strings.Index(clean, "/@v/")
	if idx <= 0 {
		return nil, fmt.Errorf("неподдерживаемый путь GOPROXY: %q", rawPath)
	}
	escMod := clean[:idx]
	tail := clean[idx+len("/@v/"):]
	mod, err := UnescapePath(escMod)
	if err != nil || mod == "" {
		return nil, fmt.Errorf("некорректный путь модуля в %q: %v", rawPath, err)
	}
	if err := validateModulePath(mod); err != nil {
		return nil, err
	}

	if tail == "list" {
		return &ParsedRequest{
			EscapedModule: escMod,
			Module:        mod,
			Kind:          ReqList,
		}, nil
	}

	var (
		escVer string
		kind   RequestKind
	)
	switch {
	case strings.HasSuffix(tail, ".info"):
		escVer = strings.TrimSuffix(tail, ".info")
		kind = ReqInfo
	case strings.HasSuffix(tail, ".mod"):
		escVer = strings.TrimSuffix(tail, ".mod")
		kind = ReqMod
	case strings.HasSuffix(tail, ".zip"):
		escVer = strings.TrimSuffix(tail, ".zip")
		kind = ReqZip
	default:
		return nil, fmt.Errorf("неподдерживаемый суффикс GOPROXY: %q", rawPath)
	}

	ver, err := UnescapePath(escVer)
	if err != nil || ver == "" {
		return nil, fmt.Errorf("некорректная версия в %q: %v", rawPath, err)
	}
	if !strings.HasPrefix(ver, "v") || strings.ContainsAny(ver, "/\\") || strings.Contains(ver, "..") {
		return nil, fmt.Errorf("некорректный формат версии Go-модуля: %q", ver)
	}

	return &ParsedRequest{
		EscapedModule:  escMod,
		Module:         mod,
		EscapedVersion: escVer,
		Version:        ver,
		Kind:           kind,
	}, nil
}

func validateModulePath(mod string) error {
	if strings.ContainsAny(mod, "\\ ") || strings.Contains(mod, "..") || strings.HasPrefix(mod, "/") || strings.HasSuffix(mod, "/") {
		return fmt.Errorf("недопустимый путь Go-модуля: %q", mod)
	}
	return nil
}

// ParseGoModDirective извлекает имя модуля из директивы `module ...` в файле go.mod.
func ParseGoModDirective(raw []byte) (string, error) {
	sc := bufio.NewScanner(bytes.NewReader(raw))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if idx := strings.Index(line, "//"); idx >= 0 {
			line = strings.TrimSpace(line[:idx])
		}
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "module ") || strings.HasPrefix(line, "module\t") {
			rest := strings.TrimSpace(strings.TrimPrefix(line, "module"))
			rest = strings.Trim(rest, `"`)
			if rest == "" {
				return "", fmt.Errorf("пустая директива module в go.mod")
			}
			return rest, nil
		}
	}
	if err := sc.Err(); err != nil {
		return "", err
	}
	return "", fmt.Errorf("в go.mod не найдена директива module")
}

// ModuleArchiveInfo содержит метаданные, извлечённые из ZIP-архива Go-модуля.
type ModuleArchiveInfo struct {
	Module  string
	Version string
	GoMod   []byte
}

// ParseModuleZip разбирает Go-архив формата `<module>@<version>/...` и извлекает go.mod.
func ParseModuleZip(data []byte) (*ModuleArchiveInfo, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("некорректный ZIP-архив Go-модуля: %w", err)
	}
	if len(zr.File) == 0 {
		return nil, fmt.Errorf("ZIP-архив Go-модуля пуст")
	}
	if len(zr.File) > maxZipEntries {
		return nil, fmt.Errorf("превышен лимит записей в ZIP-архиве (%d)", maxZipEntries)
	}

	var prefix string
	var goModBytes []byte
	for _, f := range zr.File {
		name := strings.ReplaceAll(f.Name, "\\", "/")
		atIdx := strings.IndexByte(name, '@')
		if atIdx <= 0 {
			continue
		}
		slashAfterAt := strings.IndexByte(name[atIdx+1:], '/')
		if slashAfterAt <= 0 {
			continue
		}
		curPrefix := name[:atIdx+1+slashAfterAt]
		if prefix == "" {
			prefix = curPrefix
		}
		rel := name[len(curPrefix)+1:]
		if rel == "go.mod" {
			rc, err := f.Open()
			if err != nil {
				return nil, fmt.Errorf("ошибка открытия go.mod: %w", err)
			}
			raw, rerr := io.ReadAll(io.LimitReader(rc, maxGoModBytes+1))
			_ = rc.Close()
			if rerr != nil {
				return nil, fmt.Errorf("ошибка чтения go.mod: %w", rerr)
			}
			if len(raw) > maxGoModBytes {
				return nil, fmt.Errorf("файл go.mod превышает %d байт", maxGoModBytes)
			}
			goModBytes = raw
		}
	}

	if prefix == "" {
		return nil, fmt.Errorf("ZIP-архив не соответствует формату Go-модуля (<module>@<version>/...)")
	}
	mod, ver, ok := strings.Cut(prefix, "@")
	if !ok || mod == "" || ver == "" {
		return nil, fmt.Errorf("некорректный префикс модуля в архиве: %q", prefix)
	}
	if err := validateModulePath(mod); err != nil {
		return nil, err
	}
	if !strings.HasPrefix(ver, "v") {
		return nil, fmt.Errorf("некорректная версия в архиве: %q", ver)
	}
	if len(goModBytes) == 0 {
		goModBytes = []byte(fmt.Sprintf("module %s\n", mod))
	} else if parsedMod, err := ParseGoModDirective(goModBytes); err == nil && parsedMod != mod {
		// Проверяем совместимость с major-суффиксом /v2+ или точным именем
		if path.Dir(parsedMod) != mod && parsedMod != mod {
			return nil, fmt.Errorf("имя модуля в go.mod (%q) не совпадает с путём в архиве (%q)", parsedMod, mod)
		}
	}
	return &ModuleArchiveInfo{
		Module:  mod,
		Version: ver,
		GoMod:   goModBytes,
	}, nil
}

func splitModuleNamespace(mod string) (ns, name string) {
	idx := strings.LastIndexByte(mod, '/')
	if idx <= 0 {
		return "", mod
	}
	return mod[:idx], mod[idx+1:]
}
