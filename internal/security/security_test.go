package security_test

import (
	"bytes"
	"testing"

	"artifact-registry/internal/security"
)

func TestPasswordHashingArgon2id(t *testing.T) {
	hash, err := security.HashPassword("SuperSecret!2026")
	if err != nil {
		t.Fatalf("hash password: %v", err)
	}
	ok, err := security.VerifyPassword("SuperSecret!2026", hash)
	if err != nil || !ok {
		t.Fatalf("verify valid password failed: ok=%v err=%v", ok, err)
	}
	ok, err = security.VerifyPassword("WrongPassword", hash)
	if err != nil || ok {
		t.Fatalf("verify wrong password should fail: ok=%v err=%v", ok, err)
	}
}

func TestSecretBoxAES256GCM(t *testing.T) {
	box, err := security.LoadOrCreateMasterKey("", t.TempDir())
	if err != nil {
		t.Fatalf("load/create master key: %v", err)
	}
	secret := []byte("my-upstream-registry-token-123")
	ct, nonce, err := box.Encrypt(secret)
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	plain, err := box.Decrypt(ct, nonce, box.KeyID())
	if err != nil {
		t.Fatalf("decrypt: %v", err)
	}
	if !bytes.Equal(plain, secret) {
		t.Fatalf("plaintext mismatch: got %q", plain)
	}
	if _, err := box.Decrypt(ct, nonce, "wrong-key-id"); err == nil {
		t.Fatalf("expected error on tampered AAD key_id")
	}
}

func TestRBACPermissionsAndCycleDetection(t *testing.T) {
	cases := []struct {
		granted  string
		required string
		want     bool
	}{
		{"ar:*", "ar:blobstores:create", true},
		{"ar:repository-view:apt:*:browse,read", "ar:repository-view:apt:kali-proxy:read", true},
		{"ar:repository-view:apt:*:browse,read", "ar:repository-view:apt:kali-proxy:add", false},
		{"ar:repository-view:apt:kali-hosted:*", "ar:repository-view:apt:kali-hosted:delete", true},
		{"ar:repository-view:rpm:*:read", "ar:repository-view:apt:kali:read", false},
		{"ar:users:read", "ar:users:delete", false},
	}
	for _, tc := range cases {
		if got := security.MatchPermission(tc.granted, tc.required); got != tc.want {
			t.Errorf("MatchPermission(%q, %q) = %v, want %v", tc.granted, tc.required, got, tc.want)
		}
	}

	graph := map[string][]string{
		"roleA": {"roleB"},
		"roleB": {"roleC"},
		"roleC": {},
	}
	if err := security.DetectRoleCycle("roleC", []string{"roleA"}, graph); err == nil {
		t.Fatalf("expected cycle detection error for roleC -> roleA -> roleB -> roleC")
	}
	if err := security.DetectRoleCycle("roleD", []string{"roleA"}, graph); err != nil {
		t.Fatalf("unexpected cycle error for valid roleD -> roleA: %v", err)
	}
}

func TestFilterAnonymousReadOnlyPermissions(t *testing.T) {
	raw := []string{
		"ar:*",
		"*",
		"ar:repository-admin:*:*:add",
		"ar:repository-view:rpm:mirror.yandex.ru:browse",
		"ar:repository-view:rpm:mirror.yandex.ru:read",
		"ar:repository-view:rpm:mirror.yandex.ru:add",
		"ar:repository-view:rpm:mirror.yandex.ru:delete",
		"ar:repository-view:rpm:mirror.yandex.ru:*",
		"ar:search:read",
		"ar:users:read",
		"ar:settings:update",
	}
	got := security.FilterAnonymousReadOnlyPermissions(raw)
	if len(got) != 3 {
		t.Fatalf("expected 3 read-only anonymous permissions, got %d: %v", len(got), got)
	}
	if security.HasPermission(got, "ar:repository-admin:rpm:*:add") {
		t.Fatalf("anonymous must never have repository-admin:add")
	}
	if security.HasPermission(got, "ar:repository-view:rpm:mirror.yandex.ru:add") {
		t.Fatalf("anonymous must never have repository-view:add")
	}
	if !security.HasPermission(got, "ar:repository-view:rpm:mirror.yandex.ru:read") {
		t.Fatalf("anonymous should retain explicit repository-view:read")
	}
	if security.HasPermission(got, "ar:repository-view:raw:private-repo:read") {
		t.Fatalf("anonymous should not have read access to ungranted repo")
	}
}

func TestFilterPermissionsByScopes(t *testing.T) {
	adminPerms := []string{"ar:*"}

	readPerms := security.FilterPermissionsByScopes(adminPerms, []string{"read"})
	if !security.HasPermission(readPerms, "ar:repository-view:rpm:redos:read") {
		t.Fatalf("expected read scope to allow repository read, got %v", readPerms)
	}
	if !security.HasPermission(readPerms, "ar:search:read") {
		t.Fatalf("expected read scope to allow search, got %v", readPerms)
	}
	if security.HasPermission(readPerms, "ar:repository-view:rpm:redos:add") ||
		security.HasPermission(readPerms, "ar:users:create") {
		t.Fatalf("read scope must not grant write or admin permissions: %v", readPerms)
	}

	userPerms := []string{"ar:repository-view:rpm:*:read,add"}
	narrow := security.FilterPermissionsByScopes(userPerms, []string{"ar:repository-view:*:my-repo:read"})
	if !security.HasPermission(narrow, "ar:repository-view:rpm:my-repo:read") {
		t.Fatalf("expected intersection to allow rpm/my-repo read, got %v", narrow)
	}
	if security.HasPermission(narrow, "ar:repository-view:rpm:my-repo:add") ||
		security.HasPermission(narrow, "ar:repository-view:apt:my-repo:read") {
		t.Fatalf("intersection must stay within both user perms and PAT scope: %v", narrow)
	}

	if none := security.FilterPermissionsByScopes(adminPerms, []string{"unknown-scope"}); len(none) != 0 {
		t.Fatalf("expected unknown scope to grant no permissions, got %v", none)
	}
}
