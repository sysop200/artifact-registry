package config

import (
	"strings"
	"testing"
)

func TestConfigValidateJWTSecretLength(t *testing.T) {
	cfg := Default()
	cfg.Security.JWTSecret = ""
	if err := cfg.Validate(); err != nil {
		t.Fatalf("empty jwt_secret should be valid (derived from master.key), got %v", err)
	}

	cfg.Security.JWTSecret = "short-secret"
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected short non-empty jwt_secret (< 32 chars) to fail validation")
	}

	cfg.Security.JWTSecret = strings.Repeat("a", 32)
	if err := cfg.Validate(); err != nil {
		t.Fatalf("32-char jwt_secret should pass validation, got %v", err)
	}
}
