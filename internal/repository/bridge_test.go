package repository

import "testing"

func TestNormalizeAssetPath(t *testing.T) {
	valid := map[string]string{
		"/a/b/c.txt":    "a/b/c.txt",
		"a//b/./c.deb":  "a/b/c.deb",
		"single.bin":    "single.bin",
		"/":             "",
		"":              "",
	}
	for in, want := range valid {
		got, err := NormalizeAssetPath(in)
		if err != nil || got != want {
			t.Errorf("NormalizeAssetPath(%q) = (%q, %v), want (%q, nil)", in, got, err, want)
		}
	}

	invalid := []string{"../etc/passwd", "a/../../secret", "a\\b", "foo\x00bar"}
	for _, in := range invalid {
		if _, err := NormalizeAssetPath(in); err == nil {
			t.Errorf("NormalizeAssetPath(%q) expected error, got nil", in)
		}
	}
}

func TestParseSingleByteRange(t *testing.T) {
	tests := []struct {
		hdr   string
		total int64
		start int64
		end   int64
		ok    bool
	}{
		{"bytes=0-9", 100, 0, 9, true},
		{"bytes=50-", 100, 50, 99, true},
		{"bytes=-10", 100, 90, 99, true},
		{"bytes=0-500", 100, 0, 99, true},
		{"bytes=100-120", 100, 0, 0, false},
		{"bytes=20-10", 100, 0, 0, false},
		{"bytes=0-1,2-3", 100, 0, 0, false},
	}
	for _, tc := range tests {
		s, e, ok := parseSingleByteRange(tc.hdr, tc.total)
		if ok != tc.ok || (ok && (s != tc.start || e != tc.end)) {
			t.Errorf("parseSingleByteRange(%q, %d) = (%d,%d,%v), want (%d,%d,%v)",
				tc.hdr, tc.total, s, e, ok, tc.start, tc.end, tc.ok)
		}
	}
}

func TestValidateRepoName(t *testing.T) {
	if err := validateRepoName("raw", "My-Repo_1.0"); err != nil {
		t.Errorf("valid raw name rejected: %v", err)
	}
	if err := validateRepoName("raw", "../bad"); err == nil {
		t.Error("invalid raw name accepted")
	}
	if err := validateRepoName("oci", "Docker-Upper"); err == nil {
		t.Error("uppercase oci repo name should be rejected")
	}
	if err := validateRepoName("oci", "docker-local_1"); err != nil {
		t.Errorf("valid lowercase oci name rejected: %v", err)
	}
}
