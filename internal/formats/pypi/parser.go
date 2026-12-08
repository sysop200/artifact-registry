package pypi

import (
	"archive/tar"
	"archive/zip"
	"bufio"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"regexp"
	"strings"
)

var pep503NormRe = regexp.MustCompile(`[-_.]+`)

// NormalizeName приводит имя пакета PyPI к каноническому виду по PEP 503.
func NormalizeName(name string) string {
	return pep503NormRe.ReplaceAllString(strings.ToLower(strings.TrimSpace(name)), "-")
}

// PackageMetadata содержит метаданные Python-пакета (.whl / .tar.gz / .zip).
type PackageMetadata struct {
	Name           string   `json:"name"`
	NormalizedName string   `json:"normalized_name"`
	Version        string   `json:"version"`
	Summary        string   `json:"summary,omitempty"`
	RequiresPython string   `json:"requires_python,omitempty"`
	Author         string   `json:"author,omitempty"`
	HomePage       string   `json:"home_page,omitempty"`
	License        string   `json:"license,omitempty"`
	Classifiers    []string `json:"classifiers,omitempty"`
}

// ParseDistributionFile разбирает метаданные из файла .whl, .tar.gz/.tgz или .zip на диске.
func ParseDistributionFile(filePath, filename string) (*PackageMetadata, error) {
	lower := strings.ToLower(filename)
	switch {
	case strings.HasSuffix(lower, ".whl") || strings.HasSuffix(lower, ".zip"):
		return parseZipDist(filePath, filename)
	case strings.HasSuffix(lower, ".tar.gz") || strings.HasSuffix(lower, ".tgz"):
		return parseTarGzDist(filePath, filename)
	default:
		return parseFromFilename(filename)
	}
}

func parseZipDist(filePath, filename string) (*PackageMetadata, error) {
	zr, err := zip.OpenReader(filePath)
	if err != nil {
		return nil, fmt.Errorf("open zip/wheel: %w", err)
	}
	defer func() { _ = zr.Close() }()

	for _, f := range zr.File {
		clean := strings.TrimPrefix(f.Name, "./")
		base := path.Base(clean)
		if (strings.Contains(clean, ".dist-info/") && base == "METADATA") ||
			base == "PKG-INFO" {
			rc, err := f.Open()
			if err != nil {
				return nil, err
			}
			raw, readErr := io.ReadAll(io.LimitReader(rc, 2*1024*1024))
			_ = rc.Close()
			if readErr != nil {
				return nil, readErr
			}
			return parseCoreMetadata(string(raw), filename)
		}
	}
	return parseFromFilename(filename)
}

func parseTarGzDist(filePath, filename string) (*PackageMetadata, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()

	gz, err := gzip.NewReader(f)
	if err != nil {
		return nil, fmt.Errorf("open sdist gzip: %w", err)
	}
	defer func() { _ = gz.Close() }()

	tr := tar.NewReader(io.LimitReader(gz, 256*1024*1024))
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("read sdist tar: %w", err)
		}
		clean := strings.TrimPrefix(hdr.Name, "./")
		parts := strings.Split(clean, "/")
		// Ищем корневой PKG-INFO (обычно <pkg>-<ver>/PKG-INFO)
		if (len(parts) <= 2 && parts[len(parts)-1] == "PKG-INFO") || clean == "PKG-INFO" {
			raw, readErr := io.ReadAll(io.LimitReader(tr, 2*1024*1024))
			if readErr != nil {
				return nil, readErr
			}
			return parseCoreMetadata(string(raw), filename)
		}
	}
	return parseFromFilename(filename)
}

func parseCoreMetadata(raw, filename string) (*PackageMetadata, error) {
	meta := &PackageMetadata{}
	sc := bufio.NewScanner(strings.NewReader(raw))
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		line := strings.TrimRight(sc.Text(), "\r")
		if line == "" {
			// Пустая строка отделяет заголовки от long description
			break
		}
		if strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") {
			continue
		}
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(k))
		val := strings.TrimSpace(v)
		switch key {
		case "name":
			meta.Name = val
		case "version":
			meta.Version = val
		case "summary":
			meta.Summary = val
		case "requires-python":
			meta.RequiresPython = val
		case "author":
			meta.Author = val
		case "home-page":
			meta.HomePage = val
		case "license":
			meta.License = val
		case "classifier":
			if val != "" {
				meta.Classifiers = append(meta.Classifiers, val)
			}
		}
	}
	if meta.Name == "" || meta.Version == "" {
		fb, err := parseFromFilename(filename)
		if err != nil {
			return nil, fmt.Errorf("missing Name/Version in metadata")
		}
		if meta.Name == "" {
			meta.Name = fb.Name
		}
		if meta.Version == "" {
			meta.Version = fb.Version
		}
	}
	meta.NormalizedName = NormalizeName(meta.Name)
	return meta, nil
}

func parseFromFilename(filename string) (*PackageMetadata, error) {
	base := path.Base(filename)
	for _, suf := range []string{".tar.gz", ".tgz", ".zip", ".whl"} {
		if strings.HasSuffix(strings.ToLower(base), suf) {
			stem := base[:len(base)-len(suf)]
			parts := strings.Split(stem, "-")
			if len(parts) >= 2 {
				return &PackageMetadata{
					Name:           parts[0],
					NormalizedName: NormalizeName(parts[0]),
					Version:        parts[1],
				}, nil
			}
		}
	}
	return nil, fmt.Errorf("cannot determine package name and version from %q", filename)
}
