package nuget

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"path"
	"strings"
)

const (
	maxNuspecBytes  = 1 << 20
	maxZipEntries   = 20000
)

// NuspecMeta описывает метаданные NuGet-пакета из файла *.nuspec внутри *.nupkg.
type NuspecMeta struct {
	ID                       string            `json:"id"`
	Version                  string            `json:"version"`
	Authors                  string            `json:"authors,omitempty"`
	Owners                   string            `json:"owners,omitempty"`
	Title                    string            `json:"title,omitempty"`
	Description              string            `json:"description,omitempty"`
	Summary                  string            `json:"summary,omitempty"`
	ProjectURL               string            `json:"project_url,omitempty"`
	LicenseURL               string            `json:"license_url,omitempty"`
	IconURL                  string            `json:"icon_url,omitempty"`
	Tags                     string            `json:"tags,omitempty"`
	RequireLicenseAcceptance bool              `json:"require_license_acceptance,omitempty"`
	DependencyGroups         []DependencyGroup `json:"dependency_groups,omitempty"`
	RawXML                   []byte            `json:"-"`
}

// DependencyGroup — группа зависимостей для конкретного TargetFramework.
type DependencyGroup struct {
	TargetFramework string       `json:"target_framework,omitempty"`
	Dependencies    []Dependency `json:"dependencies,omitempty"`
}

// Dependency — зависимость NuGet-пакета.
type Dependency struct {
	ID    string `json:"id"`
	Range string `json:"range,omitempty"`
}

type nuspecXML struct {
	XMLName  xml.Name `xml:"package"`
	Metadata struct {
		ID                       string `xml:"id"`
		Version                  string `xml:"version"`
		Title                    string `xml:"title"`
		Authors                  string `xml:"authors"`
		Owners                   string `xml:"owners"`
		Description              string `xml:"description"`
		Summary                  string `xml:"summary"`
		ProjectURL               string `xml:"projectUrl"`
		LicenseURL               string `xml:"licenseUrl"`
		IconURL                  string `xml:"iconUrl"`
		Tags                     string `xml:"tags"`
		RequireLicenseAcceptance bool   `xml:"requireLicenseAcceptance"`
		Dependencies             struct {
			Direct []struct {
				ID      string `xml:"id,attr"`
				Version string `xml:"version,attr"`
			} `xml:"dependency"`
			Groups []struct {
				TargetFramework string `xml:"targetFramework,attr"`
				Dependencies    []struct {
					ID      string `xml:"id,attr"`
					Version string `xml:"version,attr"`
				} `xml:"dependency"`
			} `xml:"group"`
		} `xml:"dependencies"`
	} `xml:"metadata"`
}

// ParseNupkg извлекает и разбирает корневой *.nuspec из ZIP-архива *.nupkg.
func ParseNupkg(data []byte) (*NuspecMeta, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("некорректный ZIP-архив .nupkg: %w", err)
	}
	if len(zr.File) > maxZipEntries {
		return nil, fmt.Errorf("превышен лимит записей в .nupkg (%d)", maxZipEntries)
	}
	for _, f := range zr.File {
		clean := strings.TrimPrefix(path.Clean("/"+strings.ReplaceAll(f.Name, "\\", "/")), "/")
		if strings.Contains(clean, "/") {
			continue
		}
		if !strings.HasSuffix(strings.ToLower(clean), ".nuspec") {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return nil, fmt.Errorf("ошибка открытия %s: %w", clean, err)
		}
		raw, err := io.ReadAll(io.LimitReader(rc, maxNuspecBytes+1))
		_ = rc.Close()
		if err != nil {
			return nil, fmt.Errorf("ошибка чтения %s: %w", clean, err)
		}
		if len(raw) > maxNuspecBytes {
			return nil, fmt.Errorf("файл .nuspec превышает %d байт", maxNuspecBytes)
		}
		return ParseNuspec(raw)
	}
	return nil, fmt.Errorf("в архиве .nupkg не найден корневой файл .nuspec")
}

// ParseNuspec разбирает XML-содержимое *.nuspec.
func ParseNuspec(raw []byte) (*NuspecMeta, error) {
	var doc nuspecXML
	if err := xml.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("ошибка разбора .nuspec: %w", err)
	}
	id := strings.TrimSpace(doc.Metadata.ID)
	ver := strings.TrimSpace(doc.Metadata.Version)
	if id == "" || ver == "" {
		return nil, fmt.Errorf("в .nuspec обязательны поля id и version")
	}
	if strings.ContainsAny(id, "/\\") || strings.ContainsAny(ver, "/\\") ||
		strings.Contains(id, "..") || strings.Contains(ver, "..") {
		return nil, fmt.Errorf("недопустимые символы в id/version .nuspec")
	}

	meta := &NuspecMeta{
		ID:                       id,
		Version:                  ver,
		Title:                    strings.TrimSpace(doc.Metadata.Title),
		Authors:                  strings.TrimSpace(doc.Metadata.Authors),
		Owners:                   strings.TrimSpace(doc.Metadata.Owners),
		Description:              strings.TrimSpace(doc.Metadata.Description),
		Summary:                  strings.TrimSpace(doc.Metadata.Summary),
		ProjectURL:               strings.TrimSpace(doc.Metadata.ProjectURL),
		LicenseURL:               strings.TrimSpace(doc.Metadata.LicenseURL),
		IconURL:                  strings.TrimSpace(doc.Metadata.IconURL),
		Tags:                     strings.TrimSpace(doc.Metadata.Tags),
		RequireLicenseAcceptance: doc.Metadata.RequireLicenseAcceptance,
		RawXML:                   raw,
	}

	if len(doc.Metadata.Dependencies.Direct) > 0 {
		grp := DependencyGroup{}
		for _, d := range doc.Metadata.Dependencies.Direct {
			grp.Dependencies = append(grp.Dependencies, Dependency{ID: d.ID, Range: d.Version})
		}
		meta.DependencyGroups = append(meta.DependencyGroups, grp)
	}
	for _, g := range doc.Metadata.Dependencies.Groups {
		grp := DependencyGroup{TargetFramework: g.TargetFramework}
		for _, d := range g.Dependencies {
			grp.Dependencies = append(grp.Dependencies, Dependency{ID: d.ID, Range: d.Version})
		}
		meta.DependencyGroups = append(meta.DependencyGroups, grp)
	}
	return meta, nil
}
