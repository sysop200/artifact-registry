package helm

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"path"
	"strings"

	"go.yaml.in/yaml/v3"
)

const (
	maxChartYAMLBytes        = 1 << 20
	maxChartArchiveScanBytes = 64 << 20
)

// ChartMeta описывает основные поля Chart.yaml (Helm v2/v3).
type ChartMeta struct {
	APIVersion   string            `yaml:"apiVersion" json:"apiVersion,omitempty"`
	Name         string            `yaml:"name" json:"name"`
	Version      string            `yaml:"version" json:"version"`
	AppVersion   string            `yaml:"appVersion,omitempty" json:"appVersion,omitempty"`
	Description  string            `yaml:"description,omitempty" json:"description,omitempty"`
	Type         string            `yaml:"type,omitempty" json:"type,omitempty"`
	Home         string            `yaml:"home,omitempty" json:"home,omitempty"`
	Icon         string            `yaml:"icon,omitempty" json:"icon,omitempty"`
	Sources      []string          `yaml:"sources,omitempty" json:"sources,omitempty"`
	Keywords     []string          `yaml:"keywords,omitempty" json:"keywords,omitempty"`
	Maintainers  []ChartMaintainer `yaml:"maintainers,omitempty" json:"maintainers,omitempty"`
	Dependencies []ChartDep        `yaml:"dependencies,omitempty" json:"dependencies,omitempty"`
	Deprecated   bool              `yaml:"deprecated,omitempty" json:"deprecated,omitempty"`
	Annotations  map[string]string `yaml:"annotations,omitempty" json:"annotations,omitempty"`
}

// ChartMaintainer — запись сопровождающего чарта.
type ChartMaintainer struct {
	Name  string `yaml:"name" json:"name"`
	Email string `yaml:"email,omitempty" json:"email,omitempty"`
	URL   string `yaml:"url,omitempty" json:"url,omitempty"`
}

// ChartDep — зависимость чарта.
type ChartDep struct {
	Name       string `yaml:"name" json:"name"`
	Version    string `yaml:"version" json:"version"`
	Repository string `yaml:"repository,omitempty" json:"repository,omitempty"`
	Condition  string `yaml:"condition,omitempty" json:"condition,omitempty"`
}

// ParseChartArchive извлекает и валидирует корневой Chart.yaml из .tgz архива Helm.
func ParseChartArchive(data []byte) (*ChartMeta, error) {
	gr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("некорректный gzip-архив чарта: %w", err)
	}
	defer func() { _ = gr.Close() }()

	tr := tar.NewReader(io.LimitReader(gr, maxChartArchiveScanBytes))
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("ошибка чтения tar-архива чарта: %w", err)
		}
		clean := strings.TrimPrefix(path.Clean("/"+hdr.Name), "/")
		parts := strings.Split(clean, "/")
		// Корневой Chart.yaml находится строго на уровне <chartName>/Chart.yaml (игнорируем charts/*/Chart.yaml)
		if len(parts) == 2 && parts[1] == "Chart.yaml" {
			raw, err := io.ReadAll(io.LimitReader(tr, maxChartYAMLBytes+1))
			if err != nil {
				return nil, fmt.Errorf("ошибка чтения Chart.yaml: %w", err)
			}
			if len(raw) > maxChartYAMLBytes {
				return nil, fmt.Errorf("Chart.yaml превышает допустимый размер %d байт", maxChartYAMLBytes)
			}
			var meta ChartMeta
			if err := yaml.Unmarshal(raw, &meta); err != nil {
				return nil, fmt.Errorf("ошибка разбора Chart.yaml: %w", err)
			}
			meta.Name = strings.TrimSpace(meta.Name)
			meta.Version = strings.TrimSpace(meta.Version)
			if meta.Name == "" || meta.Version == "" {
				return nil, fmt.Errorf("в Chart.yaml обязательны поля name и version")
			}
			if strings.ContainsAny(meta.Name, "/\\") || strings.ContainsAny(meta.Version, "/\\") ||
				strings.Contains(meta.Name, "..") || strings.Contains(meta.Version, "..") {
				return nil, fmt.Errorf("недопустимые символы в name/version чарта")
			}
			if meta.APIVersion == "" {
				meta.APIVersion = "v2"
			}
			return &meta, nil
		}
	}
	return nil, fmt.Errorf("в архиве чарта не найден корневой Chart.yaml")
}

// IndexFile представляет структуру классического index.yaml Helm.
type IndexFile struct {
	APIVersion string                  `yaml:"apiVersion" json:"apiVersion"`
	Entries    map[string][]IndexEntry `yaml:"entries" json:"entries"`
	Generated  string                  `yaml:"generated,omitempty" json:"generated,omitempty"`
}

// IndexEntry описывает одну версию чарта в index.yaml.
type IndexEntry struct {
	ChartMeta `yaml:",inline" json:",inline"`
	URLs      []string `yaml:"urls" json:"urls"`
	Created   string   `yaml:"created,omitempty" json:"created,omitempty"`
	Removed   bool     `yaml:"removed,omitempty" json:"removed,omitempty"`
	Digest    string   `yaml:"digest,omitempty" json:"digest,omitempty"`
}
