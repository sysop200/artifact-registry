package apt

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"fmt"
	"testing"

	"github.com/klauspost/compress/zstd"
)

func makeSyntheticDeb(t *testing.T, compression, controlText string) []byte {
	t.Helper()

	var tarBuf bytes.Buffer
	tw := tar.NewWriter(&tarBuf)
	hdr := &tar.Header{
		Name: "./control",
		Mode: 0o644,
		Size: int64(len(controlText)),
	}
	if err := tw.WriteHeader(hdr); err != nil {
		t.Fatalf("write tar header: %v", err)
	}
	if _, err := tw.Write([]byte(controlText)); err != nil {
		t.Fatalf("write tar body: %v", err)
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("close tar: %v", err)
	}

	var memberName string
	var compBuf bytes.Buffer
	switch compression {
	case "gz":
		memberName = "control.tar.gz"
		gz := gzip.NewWriter(&compBuf)
		_, _ = gz.Write(tarBuf.Bytes())
		_ = gz.Close()
	case "zst":
		memberName = "control.tar.zst"
		zw, err := zstd.NewWriter(&compBuf)
		if err != nil {
			t.Fatalf("zstd writer: %v", err)
		}
		_, _ = zw.Write(tarBuf.Bytes())
		_ = zw.Close()
	default:
		memberName = "control.tar"
		compBuf.Write(tarBuf.Bytes())
	}

	var ar bytes.Buffer
	ar.WriteString("!<arch>\n")
	writeARMember := func(name string, content []byte) {
		fmt.Fprintf(&ar, "%-16s%-12d%-6d%-6d%-8o%-10d`\n", name, 0, 0, 0, 0o100644, len(content))
		ar.Write(content)
		if len(content)%2 == 1 {
			ar.WriteByte('\n')
		}
	}
	writeARMember("debian-binary", []byte("2.0\n"))
	writeARMember(memberName, compBuf.Bytes())
	return ar.Bytes()
}

func TestParseDebGzipAndZstd(t *testing.T) {
	control := "Package: hello-ar\nVersion: 1.2.3-1\nArchitecture: amd64\nMaintainer: Dev <dev@example.com>\nSection: utils\nPriority: optional\nDescription: Sample test package\n Multi-line description line.\n"

	for _, comp := range []string{"gz", "zst", "none"} {
		t.Run(comp, func(t *testing.T) {
			raw := makeSyntheticDeb(t, comp, control)
			meta, err := ParseDeb(bytes.NewReader(raw))
			if err != nil {
				t.Fatalf("ParseDeb(%s) failed: %v", comp, err)
			}
			if meta.Package != "hello-ar" || meta.Version != "1.2.3-1" || meta.Architecture != "amd64" {
				t.Fatalf("unexpected deb metadata: %+v", meta)
			}
			if meta.Section != "utils" || meta.Maintainer != "Dev <dev@example.com>" {
				t.Fatalf("unexpected fields: %+v", meta)
			}
		})
	}

	if _, err := ParseDeb(bytes.NewReader([]byte("not a deb"))); err == nil {
		t.Fatal("expected error for invalid .deb")
	}
}

func TestParseDebRejectsOversizedControlHeader(t *testing.T) {
	var ar bytes.Buffer
	ar.WriteString("!<arch>\n")
	// 10-значный размер control.tar.gz = 999999999 (~1 ГБ), тела нет -> должен отклониться до make([]byte, size)
	fmt.Fprintf(&ar, "%-16s%-12d%-6d%-6d%-8o%-10d`\n", "control.tar.gz/", 0, 0, 0, 0o100644, 999999999)
	if _, err := ParseDeb(bytes.NewReader(ar.Bytes())); err == nil {
		t.Fatal("expected error for oversized control.tar.gz header")
	}
}
