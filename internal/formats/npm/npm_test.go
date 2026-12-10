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

func TestResolveNPMAttachmentVersion(t *testing.T) {
	versions := map[string]any{
		"1.0.0": map[string]any{
			"description": "first",
			"dist": map[string]any{
				"tarball": "https://repo.local/repository/npm-hosted/demo/-/demo-1.0.0.tgz",
				"shasum":  "aaa",
			},
		},
		"1.0.1": map[string]any{
			"description": "second",
			"dist": map[string]any{
				"tarball": "https://repo.local/repository/npm-hosted/demo/-/demo-1.0.1.tgz",
				"shasum":  "bbb",
			},
		},
	}

	ver, vMap, err := resolveNPMAttachmentVersion("demo", "demo-1.0.1.tgz", versions)
	if err != nil {
		t.Fatalf("resolveNPMAttachmentVersion: %v", err)
	}
	if ver != "1.0.1" || vMap["description"] != "second" {
		t.Fatalf("expected version 1.0.1, got %q (%+v)", ver, vMap)
	}

	if _, _, err := resolveNPMAttachmentVersion("demo", "demo-9.9.9.tgz", versions); err == nil {
		t.Fatal("expected error when tarball does not match any version in multi-version manifest")
	}
}
