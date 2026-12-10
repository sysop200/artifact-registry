package rpm

import (
	"bytes"
	"encoding/binary"
	"strings"
	"testing"
)

func buildSyntheticRPM(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer

	// 1. Lead (96 bytes)
	lead := make([]byte, 96)
	copy(lead[:4], rpmLeadMagic)
	buf.Write(lead)

	// 2. Empty Signature Header (16 bytes intro, 0 index, 0 store -> already 8-byte aligned)
	buf.Write([]byte{0x8e, 0xad, 0xe8, 0x01, 0, 0, 0, 0})
	_ = binary.Write(&buf, binary.BigEndian, uint32(0))
	_ = binary.Write(&buf, binary.BigEndian, uint32(0))

	// 3. Main Header
	var store bytes.Buffer
	var entries []rpmIndexEntry

	addString := func(tag uint32, val string) {
		off := uint32(store.Len())
		store.WriteString(val)
		store.WriteByte(0)
		entries = append(entries, rpmIndexEntry{tag: tag, typ: rpmTypeString, offset: off, count: 1})
	}
	addInt32 := func(tag uint32, vals ...uint32) {
		for store.Len()%4 != 0 {
			store.WriteByte(0)
		}
		off := uint32(store.Len())
		for _, v := range vals {
			_ = binary.Write(&store, binary.BigEndian, v)
		}
		entries = append(entries, rpmIndexEntry{tag: tag, typ: rpmTypeInt32, offset: off, count: uint32(len(vals))})
	}
	addStringArray := func(tag uint32, vals []string) {
		off := uint32(store.Len())
		for _, v := range vals {
			store.WriteString(v)
			store.WriteByte(0)
		}
		entries = append(entries, rpmIndexEntry{tag: tag, typ: rpmTypeStringArray, offset: off, count: uint32(len(vals))})
	}

	addString(tagName, "demo-rpm")
	addString(tagVersion, "2.5.0")
	addString(tagRelease, "1.el9")
	addInt32(tagEpoch, 1)
	addString(tagArch, "x86_64")
	addString(tagSummary, "Demo RPM package")
	addString(tagDescription, "Pure Go parsed RPM")
	addString(tagLicense, "MIT")
	addInt32(tagSize, 4096)
	addInt32(tagBuildTime, 1700000000)
	addStringArray(tagDirNames, []string{"/usr/bin/"})
	addStringArray(tagBaseNames, []string{"demo"})
	addInt32(tagDirIndexes, 0)
	addStringArray(tagProvideName, []string{"demo-rpm"})
	addInt32(tagProvideFlags, 0x08)
	addStringArray(tagProvideVer, []string{"1:2.5.0-1.el9"})

	// Header intro
	buf.Write([]byte{0x8e, 0xad, 0xe8, 0x01, 0, 0, 0, 0})
	_ = binary.Write(&buf, binary.BigEndian, uint32(len(entries)))
	_ = binary.Write(&buf, binary.BigEndian, uint32(store.Len()))
	for _, e := range entries {
		_ = binary.Write(&buf, binary.BigEndian, e.tag)
		_ = binary.Write(&buf, binary.BigEndian, e.typ)
		_ = binary.Write(&buf, binary.BigEndian, e.offset)
		_ = binary.Write(&buf, binary.BigEndian, e.count)
	}
	buf.Write(store.Bytes())
	return buf.Bytes()
}

func TestParseRPM(t *testing.T) {
	raw := buildSyntheticRPM(t)
	meta, err := ParseRPM(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("ParseRPM failed: %v", err)
	}
	if meta.Name != "demo-rpm" || meta.Version != "2.5.0" || meta.Release != "1.el9" || meta.Epoch != 1 || meta.Arch != "x86_64" {
		t.Fatalf("unexpected rpm metadata: %+v", meta)
	}
	if meta.FullVersion() != "1:2.5.0-1.el9" {
		t.Fatalf("unexpected FullVersion: %s", meta.FullVersion())
	}
	if len(meta.Files) != 1 || meta.Files[0] != "/usr/bin/demo" {
		t.Fatalf("unexpected files: %v", meta.Files)
	}
	if len(meta.Provides) != 1 || meta.Provides[0].Name != "demo-rpm" {
		t.Fatalf("unexpected provides: %+v", meta.Provides)
	}

	fl := renderFilelistsPackage(meta, strings.Repeat("a", 64))
	if !strings.Contains(fl, "<file>/usr/bin/demo</file>") {
		t.Fatalf("unexpected filelists xml: %s", fl)
	}
}

func TestRPMParserBoundsCheck(t *testing.T) {
	store := []byte("one\x00two\x00")
	if got := readStringArray(store, 0, 0xFFFFFFFF); got != nil {
		t.Fatalf("expected nil for out-of-bounds string count, got %v", got)
	}
	if got := readInt32Array(make([]byte, 8), 0, 0xFFFFFFFF); got != nil {
		t.Fatalf("expected nil for out-of-bounds int32 count, got %v", got)
	}
	if got := readStringArray(store, 0, 2); len(got) != 2 || got[0] != "one" || got[1] != "two" {
		t.Fatalf("unexpected valid string array: %v", got)
	}
	if got := readInt32Array([]byte{0, 0, 0, 1, 0, 0, 0, 2}, 0, 2); len(got) != 2 || got[0] != 1 || got[1] != 2 {
		t.Fatalf("unexpected valid int32 array: %v", got)
	}
}

func TestParseRPMLargeEpochUint64(t *testing.T) {
	var buf bytes.Buffer
	lead := make([]byte, 96)
	copy(lead[:4], rpmLeadMagic)
	buf.Write(lead)
	buf.Write([]byte{0x8e, 0xad, 0xe8, 0x01, 0, 0, 0, 0})
	_ = binary.Write(&buf, binary.BigEndian, uint32(0))
	_ = binary.Write(&buf, binary.BigEndian, uint32(0))

	var store bytes.Buffer
	var entries []rpmIndexEntry
	addStr := func(tag uint32, s string) {
		off := uint32(store.Len())
		store.WriteString(s)
		store.WriteByte(0)
		entries = append(entries, rpmIndexEntry{tag: tag, typ: rpmTypeString, offset: off, count: 1})
	}
	addU32 := func(tag, val uint32) {
		for store.Len()%4 != 0 {
			store.WriteByte(0)
		}
		off := uint32(store.Len())
		_ = binary.Write(&store, binary.BigEndian, val)
		entries = append(entries, rpmIndexEntry{tag: tag, typ: rpmTypeInt32, offset: off, count: 1})
	}
	addStr(tagName, "big-epoch")
	addStr(tagVersion, "1.0")
	addStr(tagRelease, "1")
	addU32(tagEpoch, 0x80000001)

	buf.Write([]byte{0x8e, 0xad, 0xe8, 0x01, 0, 0, 0, 0})
	_ = binary.Write(&buf, binary.BigEndian, uint32(len(entries)))
	_ = binary.Write(&buf, binary.BigEndian, uint32(store.Len()))
	for _, e := range entries {
		_ = binary.Write(&buf, binary.BigEndian, e.tag)
		_ = binary.Write(&buf, binary.BigEndian, e.typ)
		_ = binary.Write(&buf, binary.BigEndian, e.offset)
		_ = binary.Write(&buf, binary.BigEndian, e.count)
	}
	buf.Write(store.Bytes())

	meta, err := ParseRPM(bytes.NewReader(buf.Bytes()))
	if err != nil {
		t.Fatalf("ParseRPM failed: %v", err)
	}
	const wantEpoch = uint64(0x80000001)
	if meta.Epoch != wantEpoch {
		t.Fatalf("Epoch = %d, want %d", meta.Epoch, wantEpoch)
	}
	if !strings.HasPrefix(meta.FullVersion(), "2147483649:") {
		t.Fatalf("unexpected FullVersion: %s", meta.FullVersion())
	}
}
