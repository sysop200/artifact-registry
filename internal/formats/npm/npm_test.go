package npm

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"testing"
)

func TestNormalizeAndSplitPackage(t *testing.T) {
	if got := normalizePkgName("@myorg%2futils"); got != "@myorg/utils" {
		t.Fatalf("normalizePkgName = %q, want @myorg/utils", got)
	}
	sc, nm := splitNPMPackage("@myorg/utils")
	if sc != "@myorg" || nm != "utils" {
		t.Fatalf("splitNPMPackage = (%q, %q), want (@myorg, utils)", sc, nm)
	}
	sc2, nm2 := splitNPMPackage("lodash")
	if sc2 != "" || nm2 != "lodash" {
		t.Fatalf("splitNPMPackage = (%q, %q), want ('', lodash)", sc2, nm2)
	}
}

func TestExtractPackageJSON(t *testing.T) {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	raw := []byte(`{"name":"@demo/hello","version":"1.0.3","description":"hello world"}`)
	_ = tw.WriteHeader(&tar.Header{Name: "package/package.json", Mode: 0o644, Size: int64(len(raw))})
	_, _ = tw.Write(raw)
	_ = tw.Close()
	_ = gz.Close()

	parsed, err := extractPackageJSON(buf.Bytes())
	if err != nil {
		t.Fatalf("extractPackageJSON: %v", err)
	}
	if parsed["name"] != "@demo/hello" || parsed["version"] != "1.0.3" {
		t.Fatalf("unexpected package.json: %+v", parsed)
	}
}
