package apt

import (
	"strings"
	"testing"

	"artifact-registry/internal/repository"
)

func TestIsAPTMetadataPath(t *testing.T) {
	cases := []struct {
		path string
		want bool
	}{
		{"dists/bookworm/InRelease", true},
		{"repository-main/dists/1.8_x86-64/InRelease", true},
		{"repository-extended/dists/1.8_x86-64/main/binary-amd64/Packages.xz", true},
		{"Release", true},
		{"sub/InRelease", true},
		{"repository-main/pool/main/p/python3/2to3_3.11.2_all.deb", false},
		{"pool/main/h/hello/hello_1.0_amd64.deb", false},
	}
	for _, tc := range cases {
		if got := isAPTMetadataPath(tc.path); got != tc.want {
			t.Errorf("isAPTMetadataPath(%q) = %v, want %v", tc.path, got, tc.want)
		}
	}
}

func TestParseAPTReleaseAssetPath(t *testing.T) {
	sp, dist, flat, ok := parseAPTReleaseAssetPath("repository-main/dists/1.8_x86-64/InRelease")
	if !ok || flat || sp != "repository-main" || dist != "1.8_x86-64" {
		t.Fatalf("unexpected subpath parse: sp=%q dist=%q flat=%v ok=%v", sp, dist, flat, ok)
	}

	sp, dist, flat, ok = parseAPTReleaseAssetPath("dists/bookworm/Release")
	if !ok || flat || sp != "" || dist != "bookworm" {
		t.Fatalf("unexpected root parse: sp=%q dist=%q flat=%v ok=%v", sp, dist, flat, ok)
	}

	sp, dist, flat, ok = parseAPTReleaseAssetPath("custom/Release")
	if !ok || !flat || sp != "custom" || dist != "./" {
		t.Fatalf("unexpected flat parse: sp=%q dist=%q flat=%v ok=%v", sp, dist, flat, ok)
	}
}

func TestParseReleaseFileClearsign(t *testing.T) {
	inRelease := `-----BEGIN PGP SIGNED MESSAGE-----
Hash: SHA256

Origin: Astra Linux
Suite: stable
Codename: 1.8_x86-64
Components: main contrib non-free non-free-firmware
Architectures: amd64

-----BEGIN PGP SIGNATURE-----
dummy
-----END PGP SIGNATURE-----
`
	rel := parseReleaseFile(stripClearsignEnvelope(inRelease))
	if rel.Codename != "1.8_x86-64" || rel.Suite != "stable" {
		t.Fatalf("unexpected codename/suite: %+v", rel)
	}
	wantComps := "main contrib non-free non-free-firmware"
	if got := strings.Join(rel.Components, " "); got != wantComps {
		t.Fatalf("components = %q, want %q", got, wantComps)
	}
}

func TestBuildSnippetsExplicitSubpaths(t *testing.T) {
	p := New()
	repo := &repository.Repository{
		Name:   "astralinux-1.8-proxy",
		Format: FormatName,
		Type:   repository.TypeProxy,
		Config: repository.RepositoryConfig{
			APT: &repository.APTConfig{
				Distribution: "1.8_x86-64",
				Component:    "main, contrib, non-free, non-free-firmware",
				Subpaths:     []string{"/repository-main/", "repository-extended"},
			},
		},
	}

	snips := p.BuildSnippets("https://repo.cisec.local/", repo, nil)
	if len(snips) == 0 {
		t.Fatal("expected non-empty snippets")
	}
	cmd := snips[0].Command
	wantMain := "deb https://repo.cisec.local/repository/astralinux-1.8-proxy/repository-main/ 1.8_x86-64 main contrib non-free non-free-firmware"
	wantExt := "deb https://repo.cisec.local/repository/astralinux-1.8-proxy/repository-extended/ 1.8_x86-64 main contrib non-free non-free-firmware"
	if !strings.Contains(cmd, wantMain) {
		t.Errorf("snippet missing main line:\nwant: %s\ngot:\n%s", wantMain, cmd)
	}
	if !strings.Contains(cmd, wantExt) {
		t.Errorf("snippet missing extended line:\nwant: %s\ngot:\n%s", wantExt, cmd)
	}
}
