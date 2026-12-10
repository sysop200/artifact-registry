package rpm

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

const (
	rpmTypeInt32       = 4
	rpmTypeString      = 6
	rpmTypeStringArray = 8
	rpmTypeI18NString  = 9

	tagName          = 1000
	tagVersion       = 1001
	tagRelease       = 1002
	tagEpoch         = 1003
	tagSummary       = 1004
	tagDescription   = 1005
	tagBuildTime     = 1006
	tagBuildHost     = 1007
	tagSize          = 1009
	tagLicense       = 1014
	tagPackager      = 1015
	tagGroup         = 1016
	tagURL           = 1020
	tagArch          = 1022
	tagSourceRPM     = 1044
	tagProvideName   = 1047
	tagRequireFlags  = 1048
	tagRequireName   = 1049
	tagRequireVer    = 1050
	tagChangelogTime = 1080
	tagChangelogName = 1081
	tagChangelogText = 1082
	tagProvideFlags  = 1112
	tagProvideVer    = 1113
	tagDirIndexes    = 1116
	tagBaseNames     = 1117
	tagDirNames      = 1118
)

var (
	rpmLeadMagic   = []byte{0xed, 0xab, 0xee, 0xdb}
	rpmHeaderMagic = []byte{0x8e, 0xad, 0xe8}
)

// Dependency описывает Provides/Requires запись RPM.
type Dependency struct {
	Name    string `json:"name"`
	Flags   uint32 `json:"flags,omitempty"`
	Version string `json:"version,omitempty"`
}

// ChangelogEntry описывает запись истории изменений RPM (для other.xml).
type ChangelogEntry struct {
	Author string `json:"author"`
	Date   int64  `json:"date"`
	Text   string `json:"text"`
}

// RPMMetadata содержит метаданные, извлечённые из бинарного заголовка .rpm на чистом Go.
type RPMMetadata struct {
	Name          string           `json:"name"`
	Epoch         uint64           `json:"epoch"`
	Version       string           `json:"version"`
	Release       string           `json:"release"`
	Arch          string           `json:"arch"`
	Summary       string           `json:"summary"`
	Description   string           `json:"description"`
	License       string           `json:"license"`
	Packager      string           `json:"packager"`
	Group         string           `json:"group"`
	URL           string           `json:"url"`
	SourceRPM     string           `json:"source_rpm"`
	BuildHost     string           `json:"build_host"`
	BuildTime     int64            `json:"build_time"`
	InstalledSize int64            `json:"installed_size"`
	HeaderStart   int64            `json:"header_start"`
	HeaderEnd     int64            `json:"header_end"`
	Provides      []Dependency     `json:"provides,omitempty"`
	Requires      []Dependency     `json:"requires,omitempty"`
	Files         []string         `json:"files,omitempty"`
	Changelogs    []ChangelogEntry `json:"changelogs,omitempty"`
}

// FullVersion возвращает EVR вида "1.0.0-1.el9" (или "2:1.0.0-1.el9" при Epoch > 0).
func (m *RPMMetadata) FullVersion() string {
	vr := m.Version
	if m.Release != "" {
		vr += "-" + m.Release
	}
	if m.Epoch > 0 {
		return fmt.Sprintf("%d:%s", m.Epoch, vr)
	}
	return vr
}

// ParseRPMFile разбирает .rpm-файл с диска.
func ParseRPMFile(filePath string) (*RPMMetadata, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return ParseRPM(f)
}

type rpmIndexEntry struct {
	tag    uint32
	typ    uint32
	offset uint32
	count  uint32
}

// ParseRPM разбирает бинарный RPM-заголовок (Lead + Signature Header + Main Header) из io.Reader.
func ParseRPM(r io.Reader) (*RPMMetadata, error) {
	// 1. Lead (96 байт)
	lead := make([]byte, 96)
	if _, err := io.ReadFull(r, lead); err != nil {
		return nil, fmt.Errorf("read rpm lead: %w", err)
	}
	if !bytes.Equal(lead[:4], rpmLeadMagic) {
		return nil, errors.New("invalid .rpm file: missing lead magic 0xEDABEEDB")
	}

	var offset int64 = 96

	// 2. Signature Header (выровнен по 8 байт)
	_, sigStoreLen, sigTotal, err := readHeaderSection(r)
	if err != nil {
		return nil, fmt.Errorf("read rpm signature header: %w", err)
	}
	offset += sigTotal
	pad := (8 - (sigStoreLen % 8)) % 8
	if pad > 0 {
		if _, err := io.CopyN(io.Discard, r, int64(pad)); err != nil {
			return nil, fmt.Errorf("skip signature padding: %w", err)
		}
		offset += int64(pad)
	}

	// 3. Main Header
	headerStart := offset
	entries, store, mainTotal, err := readHeaderSectionFull(r)
	if err != nil {
		return nil, fmt.Errorf("read rpm main header: %w", err)
	}
	headerEnd := headerStart + mainTotal

	meta := &RPMMetadata{
		HeaderStart: headerStart,
		HeaderEnd:   headerEnd,
	}

	var (
		provNames, provVers []string
		provFlags           []uint32
		reqNames, reqVers   []string
		reqFlags            []uint32
		dirNames, baseNames []string
		dirIndexes          []uint32
		clTimes             []uint32
		clNames, clTexts    []string
	)

	for _, e := range entries {
		switch e.tag {
		case tagName:
			meta.Name = readCString(store, e.offset)
		case tagVersion:
			meta.Version = readCString(store, e.offset)
		case tagRelease:
			meta.Release = readCString(store, e.offset)
		case tagEpoch:
			if v, ok := readInt32(store, e.offset); ok {
				meta.Epoch = uint64(v)
			}
		case tagSummary:
			meta.Summary = readCString(store, e.offset)
		case tagDescription:
			meta.Description = readCString(store, e.offset)
		case tagBuildTime:
			if v, ok := readInt32(store, e.offset); ok {
				meta.BuildTime = int64(v)
			}
		case tagBuildHost:
			meta.BuildHost = readCString(store, e.offset)
		case tagSize:
			if v, ok := readInt32(store, e.offset); ok {
				meta.InstalledSize = int64(v)
			}
		case tagLicense:
			meta.License = readCString(store, e.offset)
		case tagPackager:
			meta.Packager = readCString(store, e.offset)
		case tagGroup:
			meta.Group = readCString(store, e.offset)
		case tagURL:
			meta.URL = readCString(store, e.offset)
		case tagArch:
			meta.Arch = readCString(store, e.offset)
		case tagSourceRPM:
			meta.SourceRPM = readCString(store, e.offset)
		case tagProvideName:
			provNames = readStringArray(store, e.offset, e.count)
		case tagProvideFlags:
			provFlags = readInt32Array(store, e.offset, e.count)
		case tagProvideVer:
			provVers = readStringArray(store, e.offset, e.count)
		case tagRequireName:
			reqNames = readStringArray(store, e.offset, e.count)
		case tagRequireFlags:
			reqFlags = readInt32Array(store, e.offset, e.count)
		case tagRequireVer:
			reqVers = readStringArray(store, e.offset, e.count)
		case tagDirNames:
			dirNames = readStringArray(store, e.offset, e.count)
		case tagBaseNames:
			baseNames = readStringArray(store, e.offset, e.count)
		case tagDirIndexes:
			dirIndexes = readInt32Array(store, e.offset, e.count)
		case tagChangelogTime:
			clTimes = readInt32Array(store, e.offset, e.count)
		case tagChangelogName:
			clNames = readStringArray(store, e.offset, e.count)
		case tagChangelogText:
			clTexts = readStringArray(store, e.offset, e.count)
		}
	}

	if meta.Name == "" || meta.Version == "" {
		return nil, fmt.Errorf("invalid rpm metadata: Name=%q Version=%q", meta.Name, meta.Version)
	}
	if meta.Arch == "" {
		meta.Arch = "noarch"
	}

	for i, n := range provNames {
		dep := Dependency{Name: n}
		if i < len(provFlags) {
			dep.Flags = provFlags[i]
		}
		if i < len(provVers) {
			dep.Version = provVers[i]
		}
		meta.Provides = append(meta.Provides, dep)
	}
	for i, n := range reqNames {
		if strings.HasPrefix(n, "rpmlib(") {
			continue
		}
		dep := Dependency{Name: n}
		if i < len(reqFlags) {
			dep.Flags = reqFlags[i]
		}
		if i < len(reqVers) {
			dep.Version = reqVers[i]
		}
		meta.Requires = append(meta.Requires, dep)
	}
	for i, base := range baseNames {
		dir := ""
		if i < len(dirIndexes) && int(dirIndexes[i]) < len(dirNames) {
			dir = dirNames[dirIndexes[i]]
		}
		meta.Files = append(meta.Files, dir+base)
	}
	for i := 0; i < len(clTimes) && i < len(clNames) && i < len(clTexts); i++ {
		meta.Changelogs = append(meta.Changelogs, ChangelogEntry{
			Date:   int64(clTimes[i]),
			Author: clNames[i],
			Text:   clTexts[i],
		})
	}

	return meta, nil
}

func readHeaderIntro(r io.Reader) (nindex, hsize uint32, err error) {
	intro := make([]byte, 16)
	if _, err := io.ReadFull(r, intro); err != nil {
		return 0, 0, err
	}
	if !bytes.Equal(intro[:3], rpmHeaderMagic) {
		return 0, 0, errors.New("missing rpm header magic 0x8EADE8")
	}
	nindex = binary.BigEndian.Uint32(intro[8:12])
	hsize = binary.BigEndian.Uint32(intro[12:16])
	if nindex > 100_000 || hsize > 64*1024*1024 {
		return 0, 0, fmt.Errorf("rpm header size out of bounds (nindex=%d hsize=%d)", nindex, hsize)
	}
	return nindex, hsize, nil
}

func readHeaderSection(r io.Reader) (nindex, hsize uint32, total int64, err error) {
	nindex, hsize, err = readHeaderIntro(r)
	if err != nil {
		return 0, 0, 0, err
	}
	bodyLen := int64(nindex)*16 + int64(hsize)
	if _, err := io.CopyN(io.Discard, r, bodyLen); err != nil {
		return 0, 0, 0, err
	}
	return nindex, hsize, 16 + bodyLen, nil
}

func readHeaderSectionFull(r io.Reader) ([]rpmIndexEntry, []byte, int64, error) {
	nindex, hsize, err := readHeaderIntro(r)
	if err != nil {
		return nil, nil, 0, err
	}
	idxBuf := make([]byte, int(nindex)*16)
	if _, err := io.ReadFull(r, idxBuf); err != nil {
		return nil, nil, 0, err
	}
	entries := make([]rpmIndexEntry, nindex)
	for i := uint32(0); i < nindex; i++ {
		off := i * 16
		entries[i] = rpmIndexEntry{
			tag:    binary.BigEndian.Uint32(idxBuf[off : off+4]),
			typ:    binary.BigEndian.Uint32(idxBuf[off+4 : off+8]),
			offset: binary.BigEndian.Uint32(idxBuf[off+8 : off+12]),
			count:  binary.BigEndian.Uint32(idxBuf[off+12 : off+16]),
		}
	}
	store := make([]byte, hsize)
	if _, err := io.ReadFull(r, store); err != nil {
		return nil, nil, 0, err
	}
	return entries, store, 16 + int64(len(idxBuf)) + int64(len(store)), nil
}

func readCString(store []byte, off uint32) string {
	if int(off) >= len(store) {
		return ""
	}
	sub := store[off:]
	if idx := bytes.IndexByte(sub, 0); idx >= 0 {
		return string(sub[:idx])
	}
	return string(sub)
}

const maxRPMArrayElements = 250_000

func readStringArray(store []byte, off, count uint32) []string {
	if count == 0 || count > maxRPMArrayElements || int(off) < 0 || int(off) >= len(store) {
		return nil
	}
	rem := len(store) - int(off)
	if int(count) > rem {
		return nil
	}
	out := make([]string, 0, count)
	pos := int(off)
	for i := uint32(0); i < count && pos < len(store); i++ {
		end := bytes.IndexByte(store[pos:], 0)
		if end < 0 {
			out = append(out, string(store[pos:]))
			break
		}
		out = append(out, string(store[pos:pos+end]))
		pos += end + 1
	}
	return out
}

func readInt32(store []byte, off uint32) (uint32, bool) {
	if int(off)+4 > len(store) {
		return 0, false
	}
	return binary.BigEndian.Uint32(store[off : off+4]), true
}

func readInt32Array(store []byte, off, count uint32) []uint32 {
	if count == 0 || count > maxRPMArrayElements || int(off) < 0 || int(off) >= len(store) {
		return nil
	}
	rem := len(store) - int(off)
	if int(count)*4 > rem {
		return nil
	}
	out := make([]uint32, 0, count)
	pos := int(off)
	for i := uint32(0); i < count && pos+4 <= len(store); i++ {
		out = append(out, binary.BigEndian.Uint32(store[pos:pos+4]))
		pos += 4
	}
	return out
}
