package selector

import (
	"strings"
	"testing"
)

func TestCSELParseCompileAndEval(t *testing.T) {
	expr := `format == "raw" && (path =^ "releases/" || coordinate.name =~ "^demo-[0-9]+$") && coordinate.version != "0.0.0"`

	sqlWhere, args, err := CompileToSQL(expr, 1)
	if err != nil {
		t.Fatalf("CompileToSQL failed: %v", err)
	}
	if len(args) != 4 {
		t.Fatalf("expected 4 parameterized args, got %d (%v)", len(args), args)
	}
	if !strings.Contains(sqlWhere, "r.format = $1") || !strings.Contains(sqlWhere, "a.path LIKE $2") || !strings.Contains(sqlWhere, "COALESCE(c.name, '') ~ $3") {
		t.Fatalf("unexpected compiled SQL: %s", sqlWhere)
	}

	ok, err := Evaluate(expr, EvalTarget{Format: "raw", Path: "releases/v1/app.bin", Name: "other", Version: "1.0.0"})
	if err != nil || !ok {
		t.Fatalf("expected match #1, got (%v, %v)", ok, err)
	}
	ok, err = Evaluate(expr, EvalTarget{Format: "raw", Path: "misc/app.bin", Name: "demo-42", Version: "1.0.0"})
	if err != nil || !ok {
		t.Fatalf("expected match #2, got (%v, %v)", ok, err)
	}
	ok, err = Evaluate(expr, EvalTarget{Format: "raw", Path: "releases/v1/app.bin", Name: "demo-42", Version: "0.0.0"})
	if err != nil || ok {
		t.Fatalf("expected mismatch on version 0.0.0, got (%v, %v)", ok, err)
	}

	// Недопустимое поле / SQL-инъекция должны отклоняться
	badCases := []string{
		`users.password == "123"`,
		`format == "raw"; DROP TABLE assets`,
		`path =~ "[invalid-regex"`,
		``,
	}
	for _, bad := range badCases {
		if _, _, err := CompileToSQL(bad, 1); err == nil {
			t.Errorf("expected error for invalid CSEL %q", bad)
		}
	}
}
