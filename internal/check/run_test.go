package check

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/kosovojs/envbouncer/internal/schema"
)

func rules(t *testing.T, s ...string) []*schema.Rule {
	t.Helper()
	rs, err := schema.Inline(s)
	if err != nil {
		t.Fatal(err)
	}
	return rs
}

func TestRunMissingEmpty(t *testing.T) {
	five := "5"
	res := Run(rules(t, "U: string", "E: string", "OU?: string", "OE?: string(default=x)",
		"AE: string(allowEmpty)", "AU: string(allowEmpty)", "P: port", "K: string(min=32, desc='Stripe key', secret=false)", "API_KEY: string(min=32)",
		"D: int(default=5)", "S_TOKEN: string(min=9, default=abc)", "G: string(min=9)"),
		map[string]string{"E": "", "P": " 8080", "K": "short", "AE": "", "API_KEY": "sk_S3CR3T", "D": "x", "S_TOKEN": "short", "G": "short"}, Options{})
	want := []Problem{
		{Var: "U", Type: "string", Kind: KindMissing, Message: "not set"},
		{Var: "E", Type: "string", Kind: KindMissing, Message: "empty"},
		{Var: "AU", Type: "string", Kind: KindMissing, Message: "not set"},
		{Var: "P", Type: "port", Kind: KindInvalid, Message: `" 8080" not an integer`},
		{Var: "K", Type: "string", Kind: KindInvalid, Message: `"short" shorter than 32 characters — Stripe key`},
		{Var: "API_KEY", Type: "string", Kind: KindInvalid, Message: "value hidden (secret): shorter than 32 characters"},
		{Var: "D", Type: "int", Kind: KindInvalid, Message: `"x" not an integer (default: "5")`, Default: &five},
		{Var: "S_TOKEN", Type: "string", Kind: KindInvalid, Message: "value hidden (secret): shorter than 9 characters"},
		{Var: "G", Type: "string", Kind: KindInvalid, Message: "value hidden (set secret=false to show): shorter than 9 characters"},
	}
	if !reflect.DeepEqual(res.Problems, want) || res.Checked != 12 || len(res.Set) != 0 {
		t.Errorf("got %+v", res)
	}
}

func TestRunResolveFiles(t *testing.T) {
	dir := t.TempDir()
	w := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	pw, crlf, two := w("pw", "s3cret\n"), w("crlf", "a\r\n"), w("two", "a\n\n")
	nul, big := w("nul", "ab\x00S3CR3T"), w("big", strings.Repeat("a", 128<<10))
	short := w("short", "S3CR3TSHORT\n")
	yes, empty, exact := w("yes", "YES\n"), w("empty", ""), w("exact", strings.Repeat("a", 128<<10-3))
	exactNL, overNL, nl := w("exactnl", strings.Repeat("a", 128<<10-3)+"\n"), w("overnl", strings.Repeat("a", 128<<10-2)+"\n"), w("nl", "\n")
	tests := []struct {
		name  string
		rule  []string
		env   map[string]string
		opt   Options
		probs []Problem
		set   map[string]string
		unset []string
	}{
		{"off", []string{"X: string"}, map[string]string{"X_FILE": pw}, Options{},
			[]Problem{{Var: "X", Type: "string", Kind: KindMissing, Message: "not set"}}, map[string]string{}, nil},
		{"resolves", []string{"X: string"}, map[string]string{"X_FILE": pw}, Options{ResolveFiles: true},
			[]Problem{}, map[string]string{"X": "s3cret"}, []string{"X_FILE"}},
		{"strips one CRLF", []string{"X: string"}, map[string]string{"X_FILE": crlf}, Options{ResolveFiles: true},
			[]Problem{}, map[string]string{"X": "a"}, []string{"X_FILE"}},
		{"strips only one LF", []string{"X: string"}, map[string]string{"X_FILE": two}, Options{ResolveFiles: true},
			[]Problem{}, map[string]string{"X": "a\n"}, []string{"X_FILE"}},
		{"empty X counts as unset", []string{"X: string"}, map[string]string{"X": "", "X_FILE": pw}, Options{ResolveFiles: true},
			[]Problem{}, map[string]string{"X": "s3cret"}, []string{"X_FILE"}},
		{"allowEmpty does not block", []string{"X: string(allowEmpty)"}, map[string]string{"X": "", "X_FILE": pw}, Options{ResolveFiles: true},
			[]Problem{}, map[string]string{"X": "s3cret"}, []string{"X_FILE"}},
		{"empty X_FILE ignored", []string{"X: string"}, map[string]string{"X": "v", "X_FILE": ""}, Options{ResolveFiles: true},
			[]Problem{}, map[string]string{}, nil},
		{"conflict", []string{"X: string"}, map[string]string{"X": "v", "X_FILE": pw}, Options{ResolveFiles: true},
			[]Problem{{Var: "X", Type: "string", Kind: KindFileConflict, Message: "both X and X_FILE set"}}, map[string]string{}, nil},
		{"unreadable", []string{"X: string"}, map[string]string{"X_FILE": dir + "/nope"}, Options{ResolveFiles: true},
			[]Problem{{Var: "X", Type: "string", Kind: KindFileUnreadable, Message: "cannot read the file named by X_FILE"}}, map[string]string{}, nil},
		{"nul", []string{"X: string"}, map[string]string{"X_FILE": nul}, Options{ResolveFiles: true},
			[]Problem{{Var: "X", Type: "string", Kind: KindFileUnreadable, Message: "file contains NUL byte"}}, map[string]string{}, nil},
		{"too big", []string{"X: string"}, map[string]string{"X_FILE": big}, Options{ResolveFiles: true},
			[]Problem{{Var: "X", Type: "string", Kind: KindFileUnreadable, Message: "the file named by X_FILE is too large for an environment variable (max 128 KiB including the name)"}}, map[string]string{}, nil},
		{"X_FILE in schema", []string{"X?: string", "X_FILE: string"}, map[string]string{"X_FILE": pw}, Options{ResolveFiles: true},
			[]Problem{}, map[string]string{}, nil},
		{"file=false", []string{"X?: string(file=false)"}, map[string]string{"X_FILE": pw}, Options{ResolveFiles: true},
			[]Problem{}, map[string]string{}, nil},
		{"file + normalize", []string{"X: bool"}, map[string]string{"X_FILE": yes}, Options{ResolveFiles: true, Normalize: true},
			[]Problem{}, map[string]string{"X": "true"}, []string{"X_FILE"}},
		{"empty file", []string{"X: string"}, map[string]string{"X_FILE": empty}, Options{ResolveFiles: true},
			[]Problem{{Var: "X", Type: "string", Kind: KindMissing, Message: "empty"}}, map[string]string{}, nil},
		{"empty file, allowEmpty", []string{"X: string(allowEmpty)"}, map[string]string{"X_FILE": empty}, Options{ResolveFiles: true},
			[]Problem{}, map[string]string{"X": ""}, []string{"X_FILE"}},
		{"directory", []string{"X: string"}, map[string]string{"X_FILE": dir}, Options{ResolveFiles: true},
			[]Problem{{Var: "X", Type: "string", Kind: KindFileUnreadable, Message: "cannot read the file named by X_FILE"}}, map[string]string{}, nil},
		{"exactly at limit", []string{"X: string"}, map[string]string{"X_FILE": exact}, Options{ResolveFiles: true},
			[]Problem{}, map[string]string{"X": strings.Repeat("a", 128<<10-3)}, []string{"X_FILE"}},
		{"at limit plus LF", []string{"X: string"}, map[string]string{"X_FILE": exactNL}, Options{ResolveFiles: true},
			[]Problem{}, map[string]string{"X": strings.Repeat("a", 128<<10-3)}, []string{"X_FILE"}},
		{"over limit plus LF", []string{"X: string"}, map[string]string{"X_FILE": overNL}, Options{ResolveFiles: true},
			[]Problem{{Var: "X", Type: "string", Kind: KindFileUnreadable, Message: "the file named by X_FILE is too large for an environment variable (max 128 KiB including the name)"}}, map[string]string{}, nil},
		{"optional, empty file", []string{"X?: string"}, map[string]string{"X_FILE": empty}, Options{ResolveFiles: true},
			[]Problem{}, map[string]string{}, nil},
		{"only newline", []string{"X: string"}, map[string]string{"X_FILE": nl}, Options{ResolveFiles: true},
			[]Problem{{Var: "X", Type: "string", Kind: KindMissing, Message: "empty"}}, map[string]string{}, nil},
		{"file content hidden", []string{"X: string(min=32)"}, map[string]string{"X_FILE": short}, Options{ResolveFiles: true},
			[]Problem{{Var: "X", Type: "string", Kind: KindInvalid, Message: "value hidden (secret): shorter than 32 characters"}},
			map[string]string{"X": "S3CR3TSHORT"}, []string{"X_FILE"}},
	}
	for _, tt := range tests {
		res := Run(rules(t, tt.rule...), tt.env, tt.opt)
		if !reflect.DeepEqual(res.Problems, tt.probs) || !reflect.DeepEqual(res.Set, tt.set) || !reflect.DeepEqual(res.Unset, tt.unset) {
			t.Errorf("%s: got %+v", tt.name, res)
		}
	}
}

func TestRunNormalize(t *testing.T) {
	rs := rules(t, "B: bool", "S?: bool(strict)", "C: bool", "E: enum(debug, info, ci)", "N: enum(debug, info)", "BAD: bool")
	env := map[string]string{"B": "YES", "S": "true", "C": "true", "E": "INFO", "N": "info", "BAD": "maybe"}
	res := Run(rs, env, Options{Normalize: true})
	if !reflect.DeepEqual(res.Set, map[string]string{"B": "true", "E": "info"}) {
		t.Errorf("got %v", res.Set)
	}
	if res := Run(rs, env, Options{}); len(res.Set) != 0 {
		t.Errorf("no normalize: %v", res.Set)
	}
}

func TestRunDefaultRedaction(t *testing.T) {
	masked, origin := "postgres://****@db", "https://h/…"
	tests := []struct {
		rule string
		want string
		def  *string
	}{
		{`DB: postgres-url(db, default="postgres://app:S3CR3T@db")`, `(default: "postgres://****@db")`, &masked},
		{`DB: url(default="https://h/x?api_key=S3CR3T")`, `(default: "https://h/…")`, &origin},
		{`DB: url(default="https://h:bad/S3CR3T@x")`, "", nil},
		{`DB: string(min=99, default="app:S3CR3T@tcp(db)/x")`, "", nil},
		{`DB: string(min=99, default="plain")`, "", nil},
		{`DB: list(of=int, default="a,S3CR3T")`, "", nil},
	}
	for _, tt := range tests {
		res := Run(rules(t, tt.rule), map[string]string{"DB": "x"}, Options{})
		p := res.Problems[0]
		if strings.Contains(p.Message, "S3CR3T") || !reflect.DeepEqual(p.Default, tt.def) ||
			strings.Contains(p.Message, "(default:") != (tt.want != "") || !strings.Contains(p.Message, tt.want) {
			t.Errorf("%s: %+v", tt.rule, p)
		}
	}
}

func TestRunDefaultEscaped(t *testing.T) {
	rs := rules(t, "X: string(min=99, secret=false)")
	rs[0].Default = new("a\"b\nc")
	res := Run(rs, map[string]string{"X": "x"}, Options{})
	if m := res.Problems[0].Message; !strings.HasSuffix(m, `(default: "a\"b\nc")`) {
		t.Errorf("%q", m)
	}
}
