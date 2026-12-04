package rpm

import (
	"strings"
	"testing"

	"artifact-registry/internal/repository"
)

func TestParseRPMRepomdSubpath(t *testing.T) {
	cases := []struct {
		path   string
		wantSP string
		wantOK bool
	}{
		{"repodata/repomd.xml", "", true},
		{"x86_64/os/repodata/repomd.xml", "x86_64/os", true},
		{"/x86_64/updates/repodata/repomd.xml", "x86_64/updates", true},
		{"x86_64/os/Packages/bash-5.1.rpm", "", false},
	}
	for _, tc := range cases {
		sp, ok := parseRPMRepomdSubpath(tc.path)
		if ok != tc.wantOK || sp != tc.wantSP {
			t.Errorf("parseRPMRepomdSubpath(%q) = (%q, %v), want (%q, %v)", tc.path, sp, ok, tc.wantSP, tc.wantOK)
		}
	}
}

func TestBuildSnippetsExplicitSubpaths(t *testing.T) {
	p := New()
	repo := &repository.Repository{
		Name:   "redos-8.0-proxy",
		Format: FormatName,
		Type:   repository.TypeProxy,
		Config: repository.RepositoryConfig{
			RPM: &repository.RPMConfig{
				Subpaths: []string{"x86_64/os", "x86_64/updates"},
			},
		},
	}

	snips := p.BuildSnippets("https://repo.cisec.local", repo, nil)
	if len(snips) < 2 {
		t.Fatalf("expected at least 2 snippets, got %d", len(snips))
	}
	body := snips[1].Command
	for _, want := range []string{
		"[redos-8.0-proxy-os]",
		"baseurl=https://repo.cisec.local/repository/redos-8.0-proxy/x86_64/os/",
		"[redos-8.0-proxy-updates]",
		"baseurl=https://repo.cisec.local/repository/redos-8.0-proxy/x86_64/updates/",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("RPM snippet missing %q in:\n%s", want, body)
		}
	}
}
