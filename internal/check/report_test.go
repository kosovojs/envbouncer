package check

import (
	"strings"
	"testing"

	"github.com/kosovojs/envbouncer/internal/schema"
)

func rule(t *testing.T, s string) *schema.Rule {
	t.Helper()
	rs, err := schema.Inline([]string{s})
	if err != nil {
		t.Fatal(err)
	}
	return rs[0]
}

func TestIsSecret(t *testing.T) {
	tests := []struct {
		rule string
		want bool
	}{
		{"DB_PASSWORD: string", true}, {"GITHUB_TOKEN: string", true}, {"STRIPE_API_KEY: string", true},
		{"db_pass: string", true}, {"JWT_SALT: string", true}, {"MONKEY: string", true}, {"AUTHOR: string", true},
		{"PORT: port(secret)", true},
		{"PORT: port", false}, {"LOG_LEVEL: string", false}, {"HOSTS: list", false},
		{"GITHUB_TOKEN: string(secret=false)", false},
	}
	for _, tt := range tests {
		if got := IsSecret(rule(t, tt.rule)); got != tt.want {
			t.Errorf("%s: %v", tt.rule, got)
		}
	}
}

func TestDescribe(t *testing.T) {
	long := strings.Repeat("é", 70)
	tests := []struct {
		rule     string
		fromFile bool
		value    string
		msg      string
		want     string
	}{
		{"PORT: port", false, "80", "m", `"80" m`},
		{"PORT: port", true, "80", "m", "value hidden: m"},
		{"DB_PASSWORD: int", false, "hunter2", "m", "value hidden: m"},
		{"TOKEN: port(secret=false)", false, "80", "m", `"80" m`},
		{"X: string", false, "plain", "m", "value hidden: m"},
		{"X: string(secret=false)", false, "plain", "m", `"plain" m`},
		{"C: json", false, "{", "m", "value hidden: m"},
		{"DB: postgres-url", false, "postgres://u:hunter2@db/app", "m", "value hidden: m"},
		{"U: url(secret=false)", false, "http://h", "m", "value hidden: m"},
		{"L: list(of=port)", false, "80,x", "m", "value hidden: m"},
		{"H: host", false, "user:hunter2@db", "m", "value hidden: m"},
		{"H: host", false, "https://h/hook/TOKEN", "m", "value hidden: m"},
		{"X: string(secret=false)", false, "a@b.com", "m", "value hidden: m"},
		{"N: int", false, long, "m", `"` + strings.Repeat("é", 60) + `"… m`},
		{"N: int", false, "a\nb", "m", `"a\nb" m`},
	}
	for _, tt := range tests {
		if got := Describe(rule(t, tt.rule), tt.fromFile, tt.value, tt.msg); got != tt.want {
			t.Errorf("%s %q: got %q want %q", tt.rule, tt.value, got, tt.want)
		}
	}
}

func TestWriteTextSpecExample(t *testing.T) {
	rep := Report{Checked: 12, Problems: []Problem{
		{Var: "PORT", Type: "port", Kind: KindInvalid, Message: `"80800" out of range 1..65535`},
		{Var: "API_KEY", Type: "string", Kind: KindInvalid, Message: "value hidden: shorter than 32 characters — Stripe secret key"},
		{Var: "DATABASE_URL", Type: "postgres-url", Kind: KindMissing, Message: "not set"},
	}}
	var b strings.Builder
	WriteText(&b, rep, "/etc/envbouncer/env.schema.yaml")
	want := `envbouncer: 3 problems (schema: /etc/envbouncer/env.schema.yaml)

missing
  DATABASE_URL  postgres-url  not set
invalid
  API_KEY       string        value hidden: shorter than 32 characters — Stripe secret key
  PORT          port          "80800" out of range 1..65535
`
	if b.String() != want {
		t.Errorf("got\n%s\nwant\n%s", b.String(), want)
	}
}

func TestWriteTextEnvFileGroup(t *testing.T) {
	rep := Report{WarnOnly: true, Checked: 1, Problems: []Problem{
		{Var: "PORT", Kind: KindDuplicate, Message: "duplicate key", Source: ".env", Line: 3},
		{Var: "", Kind: KindBadKey, Message: "invalid key name", Source: ".env", Line: 2},
		{Var: "PORT", Kind: KindDuplicate, Message: "duplicate key", Source: ".env", Line: 1},
		{Var: "X", Type: "string", Kind: KindFileConflict, Message: "both X and X_FILE set"},
	}}
	var b strings.Builder
	WriteText(&b, rep, "")
	want := `envbouncer: 4 problems (warn-only, continuing)

invalid
  X              string  both X and X_FILE set
env file
  (invalid key)  .env:2  invalid key name
  PORT           .env:1  duplicate key
  PORT           .env:3  duplicate key
`
	if b.String() != want {
		t.Errorf("got\n%s\nwant\n%s", b.String(), want)
	}
}

// A bad key arrives with Var "": text shows "(invalid key)", JSON an empty var.
func TestBadKeyNameNeverPrinted(t *testing.T) {
	rep := Report{Checked: 1, Problems: []Problem{{Var: "", Kind: KindBadKey, Message: "invalid key name", Source: ".env", Line: 4}}}

	var b strings.Builder
	WriteText(&b, rep, "")
	want := "envbouncer: 1 problem\n\nenv file\n  (invalid key)  .env:4  invalid key name\n"
	if b.String() != want {
		t.Errorf("text got %q want %q", b.String(), want)
	}

	b.Reset()
	if err := WriteJSON(&b, rep); err != nil {
		t.Fatal(err)
	}
	want = `{"ok":false,"warnOnly":false,"checked":1,"problems":[{"var":"","kind":"bad-key","message":"invalid key name","source":".env","line":4}]}` + "\n"
	if b.String() != want {
		t.Errorf("json got %q want %q", b.String(), want)
	}
}

func TestWriteTextSmall(t *testing.T) {
	var b strings.Builder
	WriteText(&b, Report{OK: true, Checked: 1, Problems: []Problem{}}, "x.yaml")
	if b.String() != "envbouncer: ok (1 var checked)\n" {
		t.Error(b.String())
	}
	b.Reset()
	WriteText(&b, Report{OK: true, Checked: 12}, "")
	if b.String() != "envbouncer: ok (12 vars checked)\n" {
		t.Error(b.String())
	}
}

func TestWriteJSON(t *testing.T) {
	var b strings.Builder
	WriteJSON(&b, Report{Checked: 12, Problems: []Problem{
		{Var: "FOO", Kind: KindDuplicate, Message: "duplicate key", Source: ".env", Line: 7},
		{Var: "PORT", Type: "port", Kind: KindInvalid, Message: `"80800" out of range 1..65535 — <a&b>`},
	}})
	want := `{"ok":false,"warnOnly":false,"checked":12,"problems":[{"var":"PORT","type":"port","kind":"invalid","message":"\"80800\" out of range 1..65535 — <a&b>"},{"var":"FOO","kind":"duplicate","message":"duplicate key","source":".env","line":7}]}` + "\n"
	if b.String() != want {
		t.Errorf("got %s", b.String())
	}
	b.Reset()
	WriteJSON(&b, Report{OK: true, Checked: 2})
	if b.String() != `{"ok":true,"warnOnly":false,"checked":2,"problems":[]}`+"\n" {
		t.Errorf("got %s", b.String())
	}
}

// Bad keys are ordered by line and before named duplicates.
func TestWriteTextBadKeyOrder(t *testing.T) {
	rep := Report{Checked: 1, Problems: []Problem{
		{Var: "", Kind: KindBadKey, Message: "invalid key name", Source: ".env", Line: 5},
		{Var: "PORT", Kind: KindDuplicate, Message: "duplicate key", Source: ".env", Line: 1},
		{Var: "", Kind: KindBadKey, Message: "invalid key name", Source: ".env", Line: 2},
	}}
	var b strings.Builder
	WriteText(&b, rep, "")
	want := `envbouncer: 3 problems

env file
  (invalid key)  .env:2  invalid key name
  (invalid key)  .env:5  invalid key name
  PORT           .env:1  duplicate key
`
	if b.String() != want {
		t.Errorf("got\n%s\nwant\n%s", b.String(), want)
	}
}

func TestWriteTextCapsPadding(t *testing.T) {
	var b strings.Builder
	WriteText(&b, Report{Checked: 2, Problems: []Problem{
		{Var: strings.Repeat("A", 5000), Kind: KindInvalid, Message: "bad"},
		{Var: "B", Kind: KindInvalid, Message: "bad"},
	}}, "")
	if b.Len() >= 6000 {
		t.Errorf("output %d bytes", b.Len())
	}
}
