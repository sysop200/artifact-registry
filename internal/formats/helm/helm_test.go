package helm

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"strings"
	"testing"

	"artifact-registry/internal/repository"

	"go.yaml.in/yaml/v3"
)

func buildTestChartTGZ(t *testing.T, chartYAML string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gw)
	files := map[string]string{
		"demo/Chart.yaml":             chartYAML,
		"demo/charts/sub/Chart.yaml":  "apiVersion: v2\nname: sub\nversion: 0.0.1\n",
		"demo/templates/configmap.yml": "kind: ConfigMap\n",
	}
	for name, content := range files {
		hdr := &tar.Header{
			Name: name,
			Mode: 0o644,
			Size: int64(len(content)),
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatalf("write tar header: %v", err)
		}
		if _, err := tw.Write([]byte(content)); err != nil {
			t.Fatalf("write tar body: %v", err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("close tar: %v", err)
	}
	if err := gw.Close(); err != nil {
		t.Fatalf("close gzip: %v", err)
	}
	return buf.Bytes()
}

func TestParseChartArchiveIgnoresSubcharts(t *testing.T) {
	tgz := buildTestChartTGZ(t, `apiVersion: v2
name: demo
version: 1.2.3
appVersion: "4.5.6"
description: Test Helm chart
`)
	meta, err := ParseChartArchive(tgz)
	if err != nil {
		t.Fatalf("ParseChartArchive error: %v", err)
	}
	if meta.Name != "demo" || meta.Version != "1.2.3" || meta.AppVersion != "4.5.6" {
		t.Fatalf("unexpected chart meta: %+v", meta)
	}
}

func TestParseChartArchiveRejectsTraversal(t *testing.T) {
	tgz := buildTestChartTGZ(t, "apiVersion: v2\nname: ../evil\nversion: 1.0.0\n")
	if _, err := ParseChartArchive(tgz); err == nil {
		t.Fatalf("expected error on path traversal chart name")
	}
}

func TestRewriteProxyIndexYAML(t *testing.T) {
	repo := &repository.Repository{
		Name:   "helm-proxy",
		Format: FormatName,
		Type:   repository.TypeProxy,
		Config: repository.RepositoryConfig{
			Proxy: &repository.ProxyConfig{RemoteURL: "https://charts.example.com"},
		},
	}
	raw := []byte(`apiVersion: v1
entries:
  demo:
    - name: demo
      version: 1.0.0
      urls:
        - https://cdn.upstream.example/demo-1.0.0.tgz
        - rel/demo-alt-1.0.0.tgz
`)
	rewritten, err := rewriteProxyIndexYAML(context.Background(), nil, repo, "https://repo.cisec.local", raw)
	if err != nil {
		t.Fatalf("rewriteProxyIndexYAML error: %v", err)
	}
	var idx IndexFile
	if err := yaml.Unmarshal(rewritten, &idx); err != nil {
		t.Fatalf("unmarshal rewritten index: %v", err)
	}
	urls := idx.Entries["demo"][0].URLs
	if len(urls) != 2 {
		t.Fatalf("expected 2 rewritten urls, got %v", urls)
	}
	if !strings.HasPrefix(urls[0], "https://repo.cisec.local/repository/helm-proxy/charts/demo-1.0.0.tgz") {
		t.Fatalf("unexpected url[0]: %s", urls[0])
	}
	if !strings.HasPrefix(urls[1], "https://repo.cisec.local/repository/helm-proxy/charts/demo-alt-1.0.0.tgz") {
		t.Fatalf("unexpected url[1]: %s", urls[1])
	}
}
