package cargo

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"path"
	"strings"
)

const (
	maxIndexJSONBytes   = 2 << 20
	maxCargoTOMLBytes   = 1 << 20
	maxCrateArchiveScan = 64 << 20
	maxCrateBytes       = 100 << 20
)

// IndexEntry — одна строка JSONL в Cargo Sparse HTTP Registry Index (RFC 2789).
type IndexEntry struct {
	Name        string            `json:"name"`
	Vers        string            `json:"vers"`
	Deps        []IndexDep        `json:"deps"`
	Cksum       string            `json:"cksum"`
	Features    map[string][]any  `json:"features"`
	Features2   map[string][]any  `json:"features2,omitempty"`
	Yanked      bool              `json:"yanked"`
	Links       *string           `json:"links,omitempty"`
	RustVersion string            `json:"rust_version,omitempty"`
	V           int               `json:"v,omitempty"`
}

// IndexDep — зависимость в записи Sparse Index.
type IndexDep struct {
	Name               string   `json:"name"`
	Req                string   `json:"req"`
	Features           []string `json:"features"`
	Optional           bool     `json:"optional"`
	DefaultFeatures    bool     `json:"default_features"`
	Target             *string  `json:"target"`
	Kind               string   `json:"kind"`
	Registry           *string  `json:"registry,omitempty"`
	ExplicitNameInToml *string  `json:"explicit_name_in_toml,omitempty"`
}

// PublishMeta — JSON-метаданные, которые `cargo publish` передаёт перед `.crate` в PUT /api/v1/crates/new.
type PublishMeta struct {
	Name         string            `json:"name"`
	Vers         string            `json:"vers"`
	Deps         []PublishDep      `json:"deps"`
	Features     map[string][]any  `json:"features"`
	Authors      []string          `json:"authors"`
	Description  string            `json:"description"`
	Documentation string           `json:"documentation"`
	Homepage     string            `json:"homepage"`
	Repository   string            `json:"repository"`
	Keywords     []string          `json:"keywords"`
	Categories   []string          `json:"categories"`
	License      string            `json:"license"`
	Links        *string           `json:"links"`
	RustVersion  string            `json:"rust_version"`
}

// PublishDep — зависимость из JSON-метаданных `cargo publish`.
type PublishDep struct {
	Name               string   `json:"name"`
	VersionReq         string   `json:"version_req"`
	Features           []string `json:"features"`
	Optional           bool     `json:"optional"`
	DefaultFeatures    bool     `json:"default_features"`
	Target             *string  `json:"target"`
	Kind               string   `json:"kind"`
	Registry           *string  `json:"registry"`
	ExplicitNameInToml *string  `json:"explicit_name_in_toml"`
}

// IndexPath возвращает канонический путь файла в Sparse Index Cargo:
//   - len 1: 1/<name>
//   - len 2: 2/<name>
//   - len 3: 3/<c1>/<name>
//   - len 4+: <c1c2>/<c3c4>/<name>
func IndexPath(name string) (string, error) {
	lower := strings.ToLower(strings.TrimSpace(name))
	if err := ValidateCrateName(lower); err != nil {
		return "", err
	}
	switch len(lower) {
	case 1:
		return "1/" + lower, nil
	case 2:
		return "2/" + lower, nil
	case 3:
		return "3/" + lower[:1] + "/" + lower, nil
	default:
		return lower[:2] + "/" + lower[2:4] + "/" + lower, nil
	}
}

// IsSparseIndexPath проверяет, соответствует ли путь структуре Sparse Index.
func IsSparseIndexPath(clean string) bool {
	parts := strings.Split(strings.Trim(clean, "/"), "/")
	switch len(parts) {
	case 2:
		return (parts[0] == "1" && len(parts[1]) == 1) || (parts[0] == "2" && len(parts[1]) == 2)
	case 3:
		if parts[0] == "3" && len(parts[1]) == 1 && len(parts[2]) == 3 {
			return true
		}
		if len(parts[0]) == 2 && len(parts[1]) == 2 && len(parts[2]) >= 4 {
			low := strings.ToLower(parts[2])
			return parts[0] == low[:2] && parts[1] == low[2:4]
		}
	}
	return false
}

// ValidateCrateName проверяет имя crate на допустимые символы и отсутствие traversal.
func ValidateCrateName(name string) error {
	if name == "" || len(name) > 128 {
		return fmt.Errorf("некорректная длина имени crate: %q", name)
	}
	if strings.ContainsAny(name, "/\\") || strings.Contains(name, "..") {
		return fmt.Errorf("недопустимые символы в имени crate: %q", name)
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		ok := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-'
		if !ok {
			return fmt.Errorf("недопустимый символ %q в имени crate %q", c, name)
		}
	}
	return nil
}

// ParsePublishPayload разбирает бинарный payload Cargo `PUT /api/v1/crates/new`:
// [uint32 LE jsonLen][JSON][uint32 LE crateLen][.crate tar.gz bytes].
func ParsePublishPayload(r io.Reader) (*PublishMeta, []byte, error) {
	var jsonLen uint32
	if err := binary.Read(r, binary.LittleEndian, &jsonLen); err != nil {
		return nil, nil, fmt.Errorf("ошибка чтения длины JSON-метаданных: %w", err)
	}
	if jsonLen == 0 || jsonLen > maxIndexJSONBytes {
		return nil, nil, fmt.Errorf("некорректный размер JSON-метаданных: %d", jsonLen)
	}
	jsonBuf := make([]byte, jsonLen)
	if _, err := io.ReadFull(r, jsonBuf); err != nil {
		return nil, nil, fmt.Errorf("ошибка чтения JSON-метаданных: %w", err)
	}
	var meta PublishMeta
	if err := json.Unmarshal(jsonBuf, &meta); err != nil {
		return nil, nil, fmt.Errorf("ошибка разбора JSON-метаданных crate: %w", err)
	}
	meta.Name = strings.TrimSpace(meta.Name)
	meta.Vers = strings.TrimSpace(meta.Vers)
	if err := ValidateCrateName(meta.Name); err != nil {
		return nil, nil, err
	}
	if meta.Vers == "" || strings.ContainsAny(meta.Vers, "/\\") || strings.Contains(meta.Vers, "..") {
		return nil, nil, fmt.Errorf("некорректная версия crate: %q", meta.Vers)
	}

	var crateLen uint32
	if err := binary.Read(r, binary.LittleEndian, &crateLen); err != nil {
		return nil, nil, fmt.Errorf("ошибка чтения длины архива .crate: %w", err)
	}
	if crateLen == 0 || crateLen > maxCrateBytes {
		return nil, nil, fmt.Errorf("некорректный размер архива .crate: %d", crateLen)
	}
	crateBuf := make([]byte, crateLen)
	if _, err := io.ReadFull(r, crateBuf); err != nil {
		return nil, nil, fmt.Errorf("ошибка чтения архива .crate: %w", err)
	}
	return &meta, crateBuf, nil
}

// ParseCrateArchive извлекает name, version и description из <crate>-<ver>/Cargo.toml внутри .crate (.tar.gz).
func ParseCrateArchive(data []byte) (*PublishMeta, error) {
	gr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("некорректный gzip-архив .crate: %w", err)
	}
	defer func() { _ = gr.Close() }()

	tr := tar.NewReader(io.LimitReader(gr, maxCrateArchiveScan))
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("ошибка чтения tar-архива .crate: %w", err)
		}
		clean := strings.TrimPrefix(path.Clean("/"+hdr.Name), "/")
		parts := strings.Split(clean, "/")
		if len(parts) == 2 && parts[1] == "Cargo.toml" {
			raw, err := io.ReadAll(io.LimitReader(tr, maxCargoTOMLBytes+1))
			if err != nil {
				return nil, fmt.Errorf("ошибка чтения Cargo.toml: %w", err)
			}
			if len(raw) > maxCargoTOMLBytes {
				return nil, fmt.Errorf("Cargo.toml превышает %d байт", maxCargoTOMLBytes)
			}
			return parseCargoTOMLBasic(raw)
		}
	}
	return nil, fmt.Errorf("в архиве .crate не найден корневой Cargo.toml")
}

// parseCargoTOMLBasic извлекает основные поля секции [package] без внешних TOML-зависимостей.
func parseCargoTOMLBasic(raw []byte) (*PublishMeta, error) {
	meta := &PublishMeta{Features: map[string][]any{}}
	inPkg := false
	sc := bufio.NewScanner(bytes.NewReader(raw))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			inPkg = strings.TrimSpace(line[1:len(line)-1]) == "package"
			continue
		}
		if !inPkg {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if hashIdx := strings.Index(v, "#"); hashIdx >= 0 && !strings.HasPrefix(v, `"`) {
			v = strings.TrimSpace(v[:hashIdx])
		}
		unq := strings.Trim(v, `"'`)
		switch k {
		case "name":
			meta.Name = unq
		case "version":
			meta.Vers = unq
		case "description":
			meta.Description = unq
		case "license":
			meta.License = unq
		case "repository":
			meta.Repository = unq
		case "homepage":
			meta.Homepage = unq
		case "documentation":
			meta.Documentation = unq
		case "rust-version":
			meta.RustVersion = unq
		}
	}
	if err := ValidateCrateName(meta.Name); err != nil {
		return nil, err
	}
	if meta.Vers == "" || strings.ContainsAny(meta.Vers, "/\\") || strings.Contains(meta.Vers, "..") {
		return nil, fmt.Errorf("некорректная или отсутствующая version в Cargo.toml")
	}
	return meta, nil
}

func toIndexEntry(meta *PublishMeta, cksum string, yanked bool) IndexEntry {
	deps := make([]IndexDep, 0, len(meta.Deps))
	for _, d := range meta.Deps {
		kind := d.Kind
		if kind == "" {
			kind = "normal"
		}
		feats := d.Features
		if feats == nil {
			feats = []string{}
		}
		deps = append(deps, IndexDep{
			Name:               d.Name,
			Req:                d.VersionReq,
			Features:           feats,
			Optional:           d.Optional,
			DefaultFeatures:    d.DefaultFeatures,
			Target:             d.Target,
			Kind:               kind,
			Registry:           d.Registry,
			ExplicitNameInToml: d.ExplicitNameInToml,
		})
	}
	feats := meta.Features
	if feats == nil {
		feats = map[string][]any{}
	}
	return IndexEntry{
		Name:        meta.Name,
		Vers:        meta.Vers,
		Deps:        deps,
		Cksum:       cksum,
		Features:    feats,
		Yanked:      yanked,
		Links:       meta.Links,
		RustVersion: meta.RustVersion,
	}
}
