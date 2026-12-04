package pypi

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"testing"
)

func TestNormalizeName(t *testing.T) {
	cases := map[string]string{
		"My_Cool.Pkg":      "my-cool-pkg",
		"Flask--RESTful":   "flask-restful",
		"zope.interface":   "zope-interface",
		"  Requests_2.0  ": "requests-2-0",
	}
	for in, want := range cases {
		if got := NormalizeName(in); got != want {
			t.Errorf("NormalizeName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestParseWheelAndSdist(t *testing.T) {
	dir := t.TempDir()

	// 1. Wheel (.whl)
	whlPath := filepath.Join(dir, "demo_pkg-1.2.0-py3-none-any.whl")
	var zBuf bytes.Buffer
	zw := zip.NewWriter(&zBuf)
	f, _ := zw.Create("demo_pkg-1.2.0.dist-info/METADATA")
	_, _ = f.Write([]byte("Metadata-Version: 2.1\nName: Demo_Pkg\nVersion: 1.2.0\nSummary: Sample wheel\nRequires-Python: >=3.9\nClassifier: License :: OSI Approved :: MIT License\n\nLong body.\n"))
	_ = zw.Close()
	_ = os.WriteFile(whlPath, zBuf.Bytes(), 0o600)

	meta, err := ParseDistributionFile(whlPath, filepath.Base(whlPath))
	if err != nil {
		t.Fatalf("ParseDistributionFile(.whl): %v", err)
	}
	if meta.NormalizedName != "demo-pkg" || meta.Version != "1.2.0" || meta.RequiresPython != ">=3.9" {
		t.Fatalf("unexpected wheel metadata: %+v", meta)
	}

	// 2. Source distribution (.tar.gz)
	sdistPath := filepath.Join(dir, "demo_sdist-0.5.1.tar.gz")
	var gzBuf bytes.Buffer
	gzw := gzip.NewWriter(&gzBuf)
	tw := tar.NewWriter(gzw)
	pkgInfo := []byte("Metadata-Version: 1.2\nName: Demo.Sdist\nVersion: 0.5.1\nSummary: Sample sdist\n")
	_ = tw.WriteHeader(&tar.Header{Name: "demo_sdist-0.5.1/PKG-INFO", Mode: 0o644, Size: int64(len(pkgInfo))})
	_, _ = tw.Write(pkgInfo)
	_ = tw.Close()
	_ = gzw.Close()
	_ = os.WriteFile(sdistPath, gzBuf.Bytes(), 0o600)

	smeta, err := ParseDistributionFile(sdistPath, filepath.Base(sdistPath))
	if err != nil {
		t.Fatalf("ParseDistributionFile(.tar.gz): %v", err)
	}
	if smeta.NormalizedName != "demo-sdist" || smeta.Version != "0.5.1" {
		t.Fatalf("unexpected sdist metadata: %+v", smeta)
	}
}

func TestResolveProxyPackageTargetPEP658(t *testing.T) {
	kv := map[string]string{
		"packages/requests/requests-2.32.3-py3-none-any.whl": "https://files.pythonhosted.org/packages/f9/9b/requests-2.32.3-py3-none-any.whl",
	}
	lookup := func(k string) (string, bool) {
		v, ok := kv[k]
		return v, ok
	}

	u, isMeta := resolveProxyPackageTarget("packages/requests/requests-2.32.3-py3-none-any.whl", lookup, "https://pypi.org")
	if isMeta || u != kv["packages/requests/requests-2.32.3-py3-none-any.whl"] {
		t.Fatalf("unexpected wheel target: %q isMeta=%v", u, isMeta)
	}

	u, isMeta = resolveProxyPackageTarget("packages/requests/requests-2.32.3-py3-none-any.whl.metadata", lookup, "https://pypi.org")
	wantMeta := kv["packages/requests/requests-2.32.3-py3-none-any.whl"] + ".metadata"
	if !isMeta || u != wantMeta {
		t.Fatalf("unexpected PEP 658 metadata target: %q (want %q) isMeta=%v", u, wantMeta, isMeta)
	}
}
