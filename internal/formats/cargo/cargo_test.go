package cargo

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"encoding/json"
	"testing"

	"artifact-registry/internal/repository"
)

func TestIndexPathRules(t *testing.T) {
	tests := []struct {
		name string
		want string
	}{
		{"a", "1/a"},
		{"ab", "2/ab"},
		{"abc", "3/a/abc"},
		{"serde", "se/rd/serde"},
		{"My-Crate", "my/-c/my-crate"},
	}
	for _, tc := range tests {
		got, err := IndexPath(tc.name)
		if err != nil {
			t.Fatalf("IndexPath(%q) error: %v", tc.name, err)
		}
		if got != tc.want {
			t.Errorf("IndexPath(%q) = %q, want %q", tc.name, got, tc.want)
		}
		if !IsSparseIndexPath(got) {
			t.Errorf("IsSparseIndexPath(%q) = false, want true", got)
		}
	}
	if _, err := IndexPath("../evil"); err == nil {
		t.Fatalf("expected error on traversal crate name")
	}
}

func TestParsePublishPayload(t *testing.T) {
	meta := PublishMeta{
		Name:        "demo-rs",
		Vers:        "0.1.0",
		Description: "Demo crate",
		Deps:        []PublishDep{{Name: "serde", VersionReq: "^1.0", Features: []string{"derive"}}},
	}
	jBytes, _ := json.Marshal(meta)
	crateBytes := []byte("fake-crate-tar-gz")

	var buf bytes.Buffer
	_ = binary.Write(&buf, binary.LittleEndian, uint32(len(jBytes)))
	buf.Write(jBytes)
	_ = binary.Write(&buf, binary.LittleEndian, uint32(len(crateBytes)))
	buf.Write(crateBytes)

	gotMeta, gotCrate, err := ParsePublishPayload(&buf)
	if err != nil {
		t.Fatalf("ParsePublishPayload error: %v", err)
	}
	if gotMeta.Name != "demo-rs" || gotMeta.Vers != "0.1.0" || !bytes.Equal(gotCrate, crateBytes) {
		t.Fatalf("unexpected publish payload: meta=%+v crate=%q", gotMeta, string(gotCrate))
	}
}

func TestParseCrateArchive(t *testing.T) {
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gw)
	toml := "[package]\nname = \"hello_world\"\nversion = \"1.2.3\"\ndescription = \"Sample crate\"\nrust-version = \"1.80\"\n"
	_ = tw.WriteHeader(&tar.Header{Name: "hello_world-1.2.3/Cargo.toml", Mode: 0o644, Size: int64(len(toml))})
	_, _ = tw.Write([]byte(toml))
	_ = tw.Close()
	_ = gw.Close()

	meta, err := ParseCrateArchive(buf.Bytes())
	if err != nil {
		t.Fatalf("ParseCrateArchive error: %v", err)
	}
	if meta.Name != "hello_world" || meta.Vers != "1.2.3" || meta.RustVersion != "1.80" {
		t.Fatalf("unexpected meta: %+v", meta)
	}
}

func TestConfigSnippets(t *testing.T) {
	p := New()
	snips := p.BuildSnippets("https://repo.cisec.local", &repository.Repository{Name: "cargo-hosted", Format: FormatName, Type: repository.TypeHosted}, nil)
	if len(snips) != 2 {
		t.Fatalf("expected 2 snippets, got %d", len(snips))
	}
}
