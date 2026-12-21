package maven2

import (
	"testing"

	"artifact-registry/internal/repository"
)

func TestParseMavenPath(t *testing.T) {
	tests := []struct {
		path          string
		wantGroup     string
		wantArtifact  string
		wantVersion   string
		wantFull      string
		wantClf       string
		wantExt       string
		wantChecksum  string
		wantSnapshot  bool
		wantTimestamp bool
		wantMeta      bool
	}{
		{
			path:         "com/example/app/my-lib/1.2.3/my-lib-1.2.3.jar",
			wantGroup:    "com.example.app",
			wantArtifact: "my-lib",
			wantVersion:  "1.2.3",
			wantFull:     "1.2.3",
			wantExt:      "jar",
		},
		{
			path:         "com/example/my-lib/1.2.3/my-lib-1.2.3-sources.jar.sha256",
			wantGroup:    "com.example",
			wantArtifact: "my-lib",
			wantVersion:  "1.2.3",
			wantFull:     "1.2.3",
			wantClf:      "sources",
			wantExt:      "jar",
			wantChecksum: "sha256",
		},
		{
			path:          "com/example/my-lib/1.0.0-SNAPSHOT/my-lib-1.0.0-20261221.112233-5-javadoc.jar",
			wantGroup:     "com.example",
			wantArtifact:  "my-lib",
			wantVersion:   "1.0.0-SNAPSHOT",
			wantFull:      "1.0.0-20261221.112233-5",
			wantClf:       "javadoc",
			wantExt:       "jar",
			wantSnapshot:  true,
			wantTimestamp: true,
		},
		{
			path:         "com/example/my-lib/1.0.0-SNAPSHOT/my-lib-1.0.0-SNAPSHOT.pom.md5",
			wantGroup:    "com.example",
			wantArtifact: "my-lib",
			wantVersion:  "1.0.0-SNAPSHOT",
			wantFull:     "1.0.0-SNAPSHOT",
			wantExt:      "pom",
			wantChecksum: "md5",
			wantSnapshot: true,
		},
		{
			path:         "com/example/my-lib/maven-metadata.xml",
			wantGroup:    "com.example",
			wantArtifact: "my-lib",
			wantExt:      "xml",
			wantMeta:     true,
		},
		{
			path:         "com/example/my-lib/1.0.0-SNAPSHOT/maven-metadata.xml.sha1",
			wantGroup:    "com.example",
			wantArtifact: "my-lib",
			wantVersion:  "1.0.0-SNAPSHOT",
			wantFull:     "1.0.0-SNAPSHOT",
			wantExt:      "xml",
			wantChecksum: "sha1",
			wantSnapshot: true,
			wantMeta:     true,
		},
		{
			path:     "archetype-catalog.xml",
			wantExt:  "xml",
			wantMeta: true,
		},
	}

	for _, tc := range tests {
		got, err := ParseMavenPath(tc.path)
		if err != nil {
			t.Fatalf("ParseMavenPath(%q) unexpected error: %v", tc.path, err)
		}
		if got.GroupID != tc.wantGroup || got.ArtifactID != tc.wantArtifact ||
			got.Version != tc.wantVersion || got.FullVersion != tc.wantFull ||
			got.Classifier != tc.wantClf || got.Extension != tc.wantExt ||
			got.ChecksumExt != tc.wantChecksum || got.IsSnapshot != tc.wantSnapshot ||
			got.IsTimestamped != tc.wantTimestamp || got.IsMetadata != tc.wantMeta {
			t.Errorf("ParseMavenPath(%q) = %+v, want group=%q art=%q ver=%q full=%q clf=%q ext=%q cs=%q snap=%v ts=%v meta=%v",
				tc.path, got, tc.wantGroup, tc.wantArtifact, tc.wantVersion, tc.wantFull,
				tc.wantClf, tc.wantExt, tc.wantChecksum, tc.wantSnapshot, tc.wantTimestamp, tc.wantMeta)
		}
	}
}

func TestParsePOMInheritance(t *testing.T) {
	xmlData := []byte(`<?xml version="1.0" encoding="UTF-8"?>
<project>
  <parent>
    <groupId>com.example.parent</groupId>
    <artifactId>root</artifactId>
    <version>2.0.0</version>
  </parent>
  <artifactId>child-lib</artifactId>
  <name>Child Library</name>
</project>`)
	pom, err := ParsePOM(xmlData)
	if err != nil {
		t.Fatalf("ParsePOM error: %v", err)
	}
	if pom.GroupID != "com.example.parent" || pom.ArtifactID != "child-lib" || pom.Version != "2.0.0" || pom.Packaging != "jar" {
		t.Fatalf("unexpected POM: %+v", pom)
	}
}

func TestValidateConfigAndVersionPolicy(t *testing.T) {
	p := New()
	cfg := &repository.RepositoryConfig{}
	if err := p.ValidateConfig(repository.TypeHosted, cfg); err != nil {
		t.Fatalf("ValidateConfig failed: %v", err)
	}
	if cfg.Maven2.VersionPolicy != VersionPolicyMixed || cfg.Maven2.LayoutPolicy != LayoutStrict {
		t.Fatalf("unexpected defaults: %+v", cfg.Maven2)
	}

	releaseRepo := &repository.Repository{Name: "mvn-rel", Config: repository.RepositoryConfig{Maven2: &repository.Maven2Config{VersionPolicy: VersionPolicyRelease}}}
	if err := checkVersionPolicy(releaseRepo, true); err == nil {
		t.Fatalf("expected RELEASE repo to reject SNAPSHOT")
	}
	if err := checkVersionPolicy(releaseRepo, false); err != nil {
		t.Fatalf("expected RELEASE repo to accept RELEASE: %v", err)
	}

	snapRepo := &repository.Repository{Name: "mvn-snap", Config: repository.RepositoryConfig{Maven2: &repository.Maven2Config{VersionPolicy: VersionPolicySnapshot}}}
	if err := checkVersionPolicy(snapRepo, false); err == nil {
		t.Fatalf("expected SNAPSHOT repo to reject RELEASE")
	}
	if err := checkVersionPolicy(snapRepo, true); err != nil {
		t.Fatalf("expected SNAPSHOT repo to accept SNAPSHOT: %v", err)
	}
}

func TestSnippetsContainMavenCoords(t *testing.T) {
	p := New()
	repo := &repository.Repository{Name: "mvn-hosted", Format: FormatName, Type: repository.TypeHosted}
	snips := p.BuildSnippets("https://repo.example.com", repo, nil)
	if len(snips) < 2 {
		t.Fatalf("expected at least 2 snippets, got %d", len(snips))
	}
	asset := &repository.Asset{Path: "com/example/demo/1.0.0/demo-1.0.0.jar"}
	aSnips := p.BuildSnippets("https://repo.example.com", repo, asset)
	if len(aSnips) != 1 || aSnips[0].Language != "xml" {
		t.Fatalf("expected XML dependency snippet for asset, got %+v", aSnips)
	}
}
