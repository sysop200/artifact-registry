package routing

import "testing"

func TestRoutingRulesAllowAndBlock(t *testing.T) {
	svc := &Service{}

	allowed, pat, err := svc.Preview("BLOCK", []string{`^/internal/.*`, `.*\.secret$`}, "/internal/app.tar.gz")
	if err != nil || allowed || pat != `^/internal/.*` {
		t.Fatalf("expected BLOCK match, got (%v, %q, %v)", allowed, pat, err)
	}
	allowed, _, err = svc.Preview("BLOCK", []string{`^/internal/.*`}, "/public/app.tar.gz")
	if err != nil || !allowed {
		t.Fatalf("expected public path allowed in BLOCK mode, got (%v, %v)", allowed, err)
	}

	allowed, pat, err = svc.Preview("ALLOW", []string{`^/org/example/.*`}, "/org/example/lib.tgz")
	if err != nil || !allowed || pat != `^/org/example/.*` {
		t.Fatalf("expected ALLOW match, got (%v, %q, %v)", allowed, pat, err)
	}
	allowed, _, err = svc.Preview("ALLOW", []string{`^/org/example/.*`}, "/other/lib.tgz")
	if err != nil || allowed {
		t.Fatalf("expected unmatched path blocked in ALLOW mode, got (%v, %v)", allowed, err)
	}

	if _, _, err := svc.Preview("INVALID", []string{".*"}, "/a"); err == nil {
		t.Fatal("expected error for invalid mode")
	}
}
