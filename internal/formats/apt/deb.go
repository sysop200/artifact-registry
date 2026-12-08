package apt

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/klauspost/compress/zstd"
	"github.com/ulikunitz/xz"
)

// DebMetadata содержит разобранные поля из control-файла пакета .deb.
type DebMetadata struct {
	Package       string
	Version       string
	Architecture  string
	Maintainer    string
	Section       string
	Priority      string
	Depends       string
	Provides      string
	InstalledSize string
	Description   string
	RawControl    string
	Fields        map[string]string
}

const (
	maxDebControlArchiveSize      = 64 * 1024 * 1024
	maxDebControlDecompressedSize = 128 * 1024 * 1024
)

var (
	arMagic = []byte("!<arch>\n")
)

// ParseDebFile разбирает .deb-пакет с диска (формат ar -> control.tar.{,gz,xz,zst} -> ./control).
func ParseDebFile(filePath string) (*DebMetadata, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return ParseDeb(f)
}

// ParseDeb разбирает .deb-пакет из потока io.Reader на чистом Go.
func ParseDeb(r io.Reader) (*DebMetadata, error) {
	magic := make([]byte, len(arMagic))
	if _, err := io.ReadFull(r, magic); err != nil {
		return nil, fmt.Errorf("read ar magic: %w", err)
	}
	if !bytes.Equal(magic, arMagic) {
		return nil, errors.New("invalid .deb file: missing !<arch> magic header")
	}

	hdr := make([]byte, 60)
	for {
		_, err := io.ReadFull(r, hdr)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("read ar member header: %w", err)
		}
		if hdr[58] != '`' || hdr[59] != '\n' {
			return nil, errors.New("invalid ar member header terminator")
		}

		name := strings.TrimSpace(string(hdr[0:16]))
		name = strings.TrimSuffix(name, "/")
		sizeStr := strings.TrimSpace(string(hdr[48:58]))
		size, err := strconv.ParseInt(sizeStr, 10, 64)
		if err != nil || size < 0 {
			return nil, fmt.Errorf("invalid ar member size %q: %w", sizeStr, err)
		}

		if strings.HasPrefix(name, "control.tar") {
			if size > maxDebControlArchiveSize {
				return nil, fmt.Errorf("deb %s size %d exceeds maximum allowed %d bytes", name, size, maxDebControlArchiveSize)
			}
			data := make([]byte, size)
			if _, err := io.ReadFull(r, data); err != nil {
				return nil, fmt.Errorf("read %s: %w", name, err)
			}
			return extractControlTar(name, data)
		}

		// Пропускаем ненужный элемент (debian-binary, data.tar.*) + выравнивание до чётного размера
		skip := size
		if size%2 == 1 {
			skip++
		}
		if _, err := io.CopyN(io.Discard, r, skip); err != nil {
			return nil, fmt.Errorf("skip ar member %s: %w", name, err)
		}
	}

	return nil, errors.New("control.tar archive not found in .deb package")
}

func extractControlTar(memberName string, data []byte) (*DebMetadata, error) {
	var tr *tar.Reader

	switch {
	case strings.HasSuffix(memberName, ".gz"):
		gz, err := gzip.NewReader(bytes.NewReader(data))
		if err != nil {
			return nil, fmt.Errorf("open control.tar.gz: %w", err)
		}
		defer func() { _ = gz.Close() }()
		tr = tar.NewReader(io.LimitReader(gz, maxDebControlDecompressedSize))

	case strings.HasSuffix(memberName, ".xz"):
		xr, err := xz.NewReader(bytes.NewReader(data))
		if err != nil {
			return nil, fmt.Errorf("open control.tar.xz: %w", err)
		}
		tr = tar.NewReader(io.LimitReader(xr, maxDebControlDecompressedSize))

	case strings.HasSuffix(memberName, ".zst"):
		zr, err := zstd.NewReader(bytes.NewReader(data))
		if err != nil {
			return nil, fmt.Errorf("open control.tar.zst: %w", err)
		}
		defer zr.Close()
		tr = tar.NewReader(io.LimitReader(zr, maxDebControlDecompressedSize))

	case memberName == "control.tar":
		tr = tar.NewReader(io.LimitReader(bytes.NewReader(data), maxDebControlDecompressedSize))

	default:
		return nil, fmt.Errorf("unsupported control archive compression: %s", memberName)
	}

	for {
		hdr, nextErr := tr.Next()
		if errors.Is(nextErr, io.EOF) {
			break
		}
		if nextErr != nil {
			return nil, fmt.Errorf("read control tar: %w", nextErr)
		}
		clean := strings.TrimPrefix(hdr.Name, "./")
		if clean == "control" {
			raw, err := io.ReadAll(io.LimitReader(tr, 2*1024*1024))
			if err != nil {
				return nil, fmt.Errorf("read control file: %w", err)
			}
			return parseControlText(string(raw))
		}
	}

	return nil, fmt.Errorf("control file not found inside %s", memberName)
}

func parseControlText(raw string) (*DebMetadata, error) {
	fields := make(map[string]string)
	var lastKey string

	sc := bufio.NewScanner(strings.NewReader(raw))
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		line := strings.TrimRight(sc.Text(), "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		if (strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t")) && lastKey != "" {
			fields[lastKey] = fields[lastKey] + "\n" + line
			continue
		}
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key := strings.TrimSpace(k)
		fields[key] = strings.TrimSpace(v)
		lastKey = key
	}

	meta := &DebMetadata{
		Package:       fields["Package"],
		Version:       fields["Version"],
		Architecture:  fields["Architecture"],
		Maintainer:    fields["Maintainer"],
		Section:       fields["Section"],
		Priority:      fields["Priority"],
		Depends:       fields["Depends"],
		Provides:      fields["Provides"],
		InstalledSize: fields["Installed-Size"],
		Description:   fields["Description"],
		RawControl:    strings.TrimSpace(raw),
		Fields:        fields,
	}
	if meta.Package == "" || meta.Version == "" || meta.Architecture == "" {
		return nil, fmt.Errorf("invalid Debian control file: Package=%q Version=%q Architecture=%q", meta.Package, meta.Version, meta.Architecture)
	}
	return meta, nil
}
