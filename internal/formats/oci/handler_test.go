package oci

import "testing"

func TestParseOCIPath(t *testing.T) {
	cases := []struct {
		tail    string
		name    string
		section string
		sub     string
		ok      bool
	}{
		{"docker-hosted/team/app/manifests/v1.0", "docker-hosted/team/app", "manifests", "v1.0", true},
		{"docker-hosted/app/blobs/uploads/", "docker-hosted/app", "blobs", "uploads/", true},
		{"docker-hosted/app/blobs/sha256:abcd", "docker-hosted/app", "blobs", "sha256:abcd", true},
		{"docker-hosted/app/tags/list", "docker-hosted/app", "tags", "list", true},
		{"docker-hosted/app/referrers/sha256:abcd", "docker-hosted/app", "referrers", "sha256:abcd", true},
		{"invalid/path", "", "", "", false},
	}
	for _, tc := range cases {
		n, sec, sub, ok := parseOCIPath(tc.tail)
		if ok != tc.ok || n != tc.name || sec != tc.section || sub != tc.sub {
			t.Errorf("parseOCIPath(%q) = (%q,%q,%q,%v), want (%q,%q,%q,%v)",
				tc.tail, n, sec, sub, ok, tc.name, tc.section, tc.sub, tc.ok)
		}
	}
}

func TestSplitRepoAndImage(t *testing.T) {
	pathMode := &Handler{pinnedRepo: ""}
	r, img := pathMode.splitRepoAndImage("my-oci/org/service")
	if r != "my-oci" || img != "org/service" {
		t.Fatalf("pathMode split = (%q, %q), want (my-oci, org/service)", r, img)
	}

	portMode := &Handler{pinnedRepo: "dedicated-oci"}
	r2, img2 := portMode.splitRepoAndImage("org/service")
	if r2 != "dedicated-oci" || img2 != "org/service" {
		t.Fatalf("portMode split = (%q, %q), want (dedicated-oci, org/service)", r2, img2)
	}
}
