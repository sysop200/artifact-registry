package gomod

import (
	"archive/zip"
	"bytes"
	"strings"
	"testing"

	"artifact-registry/internal/repository"
)

func TestEscapeUnescapePath(t *testing.T) {
	raw := "github.com/Azure/azure-sdk-for-go"
	esc, err := EscapePath(raw)
	if err != nil {
		t.Fatalf("EscapePath error: %v", err)
	}
	if esc != "github.com/!azure/azure-sdk-for-go" {
		t.Fatalf("unexpected escaped path: %s", esc)
	}
	got, err := UnescapePath(esc)
	if err != nil || got != raw {
		t.Fatalf("UnescapePath(%q) = %q, %v; want %q", esc, got, err, raw)
	}
	if _, err := UnescapePath("github.com/Azure/foo"); err == nil {
		t.Fatalf("expected error on unescaped uppercase letter")
	}
}

func TestParseGoProxyPath(t *testing.T) {
	tests := []struct {
		in      string
		wantMod string
		wantVer string
		wantK   RequestKind
	}{
		{"github.com/!azure/go-sdk/@v/list", "github.com/Azure/go-sdk", "", ReqList},
		{"github.com/!azure/go-sdk/@v/v1.2.3.info", "github.com/Azure/go-sdk", "v1.2.3", ReqInfo},
		{"github.com/!azure/go-sdk/@v/v1.2.3.mod", "github.com/Azure/go-sdk", "v1.2.3", ReqMod},
		{"github.com/!azure/go-sdk/@v/v1.2.3.zip", "github.com/Azure/go-sdk", "v1.2.3", ReqZip},
		{"github.com/!azure/go-sdk/@latest", "github.com/Azure/go-sdk", "", ReqLatest},
	}
	for _, tc := range tests {
		got, err := ParseGoProxyPath(tc.in)
		if err != nil {
			t.Fatalf("ParseGoProxyPath(%q) error: %v", tc.in, err)
		}
		if got.Module != tc.wantMod || got.Version != tc.wantVer || got.Kind != tc.wantK {
			t.Errorf("ParseGoProxyPath(%q) = %+v, want mod=%q ver=%q kind=%q", tc.in, got, tc.wantMod, tc.wantVer, tc.wantK)
		}
	}
}

func TestParseModuleZip(t *testing.T) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	f, _ := zw.Create("example.com/demo@v1.0.0/go.mod")
	_, _ = f.Write([]byte("module example.com/demo\n\ngo 1.27\n"))
	f2, _ := zw.Create("example.com/demo@v1.0.0/demo.go")
	_, _ = f2.Write([]byte("package demo\n"))
	_ = zw.Close()

	info, err := ParseModuleZip(buf.Bytes())
	if err != nil {
		t.Fatalf("ParseModuleZip error: %v", err)
	}
	if info.Module != "example.com/demo" || info.Version != "v1.0.0" {
		t.Fatalf("unexpected info: %+v", info)
	}
	if !strings.Contains(string(info.GoMod), "module example.com/demo") {
		t.Fatalf("unexpected go.mod: %s", string(info.GoMod))
	}
}

func TestCompareSemver(t *testing.T) {
	if compareSemver("v1.2.0", "v1.10.0") >= 0 {
		t.Fatalf("expected v1.2.0 < v1.10.0")
	}
	if compareSemver("v1.0.0-alpha", "v1.0.0") >= 0 {
		t.Fatalf("expected prerelease < release")
	}
	p := New()
	snips := p.BuildSnippets("https://repo.cisec.local", &repository.Repository{Name: "go-hosted", Format: FormatName, Type: repository.TypeHosted}, nil)
	if len(snips) < 2 || !strings.Contains(snips[0].Command, "GOPROXY=") {
		t.Fatalf("unexpected snippets: %+v", snips)
	}
}
