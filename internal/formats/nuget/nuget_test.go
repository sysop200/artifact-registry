package nuget

import (
	"archive/zip"
	"bytes"
	"strings"
	"testing"

	"artifact-registry/internal/repository"
)

func buildTestNupkg(t *testing.T, nuspec string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	f, err := zw.Create("Demo.Pkg.nuspec")
	if err != nil {
		t.Fatalf("create zip entry: %v", err)
	}
	if _, err := f.Write([]byte(nuspec)); err != nil {
		t.Fatalf("write nuspec: %v", err)
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("close zip: %v", err)
	}
	return buf.Bytes()
}

func TestParseNupkg(t *testing.T) {
	nupkg := buildTestNupkg(t, `<?xml version="1.0" encoding="utf-8"?>
<package xmlns="http://schemas.microsoft.com/packaging/2013/05/nuspec.xsd">
  <metadata>
    <id>Demo.Pkg</id>
    <version>1.2.3-beta.1</version>
    <authors>CISEC</authors>
    <description>Test NuGet package</description>
    <tags>demo net8</tags>
    <dependencies>
      <group targetFramework="net8.0">
        <dependency id="Newtonsoft.Json" version="13.0.3" />
      </group>
    </dependencies>
  </metadata>
</package>`)

	meta, err := ParseNupkg(nupkg)
	if err != nil {
		t.Fatalf("ParseNupkg error: %v", err)
	}
	if meta.ID != "Demo.Pkg" || meta.Version != "1.2.3-beta.1" || meta.Authors != "CISEC" {
		t.Fatalf("unexpected metadata: %+v", meta)
	}
	if len(meta.DependencyGroups) != 1 || meta.DependencyGroups[0].TargetFramework != "net8.0" {
		t.Fatalf("unexpected dependency groups: %+v", meta.DependencyGroups)
	}
}

func TestParseNupkgRejectsTraversal(t *testing.T) {
	nupkg := buildTestNupkg(t, `<?xml version="1.0"?>
<package><metadata><id>../Evil</id><version>1.0.0</version></metadata></package>`)
	if _, err := ParseNupkg(nupkg); err == nil {
		t.Fatalf("expected error on traversal package id")
	}
}

func TestNormalizeUpstreamServiceIndexURL(t *testing.T) {
	if got := normalizeUpstreamServiceIndexURL("https://api.nuget.org"); got != "https://api.nuget.org/v3/index.json" {
		t.Fatalf("unexpected url: %s", got)
	}
	if got := normalizeUpstreamServiceIndexURL("https://api.nuget.org/v3/index.json"); got != "https://api.nuget.org/v3/index.json" {
		t.Fatalf("unexpected url: %s", got)
	}
}

func TestSnippetsContainNuGetApiKey(t *testing.T) {
	p := New()
	repo := &repository.Repository{Name: "nuget-hosted", Format: FormatName, Type: repository.TypeHosted}
	snips := p.BuildSnippets("https://repo.cisec.local", repo, nil)
	if len(snips) != 2 {
		t.Fatalf("expected 2 snippets, got %d", len(snips))
	}
	if !strings.Contains(snips[1].Command, "dotnet nuget push") || !strings.Contains(snips[1].Command, "/api/v2/package") {
		t.Fatalf("unexpected push snippet: %s", snips[1].Command)
	}
}
