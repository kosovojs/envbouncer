package check

import (
	"strconv"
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
		{"APIKEY: string", true}, {"db_pass: string", true}, {"DBPASSWORD: string", true}, {"AUTH: string", true}, {"JWT_SALT: string", true},
		{"PASSENGER_COUNT: int", false}, {"MONKEY: string", false}, {"KEYBOARD_LAYOUT: string", false}, {"TOKENIZER: string", false},
		{"GITHUB_TOKEN: string(secret=false)", false}, {"PORT: port(secret)", true},
		{"HOSTS: list(of=string(secret))", true}, {"AUTH_HOSTS: list", true}, {"HOSTS: list", false}, {"TOKENS: list", true},
		{"API_KEYS: int", true}, {"API_KEY2: uuid", true}, {"SECRETKEY: int", true}, {"ACCESSTOKEN: int", true},
		{"PASSPHRASE: int", true}, {"PASSCODES: int", true}, {"DB_PASSWORDS: int", true},
		{"DBPASSWORD_2: int", true}, {"ACCESSTOKEN_V2: int", true}, {"CLIENTSECRET_PROD: int", true},
		{"PRIVATEKEY: int", true}, {"DBPASSWD: int", true},
		{"KEYSTONE_URL: url", false}, {"COMPASS: int", false}, {"CLASS: int", false},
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
		rule   string
		secret bool
		value  string
		msg    string
		want   string
	}{
		{"API_KEY: string", true, "sk_live_S3CR3T", "shorter than 32 characters", "value hidden (secret): shorter than 32 characters"},
		{"PORT: port", false, "80800", "out of range 1..65535", `"80800" out of range 1..65535`},
		{"X: string(secret=false)", false, long, "m", `"` + strings.Repeat("é", 60) + `"… m`},
		{"X: string(secret=false)", false, "a\x1bb\n", "m", `"a\x1bb\n" m`},
		{"DB: postgres-url", false, "postgres://app:hunter2@db:5432/app", "m", `"postgres://****@db:5432/…" m`},
		{"DB: redis-url", false, "redis://:hunter2@cache", "m", `"redis://****@cache" m`},
		{"DB: postgres-url", false, "postgres://app:hunter2@db:bad/app", "unparseable URL", "value hidden (unparseable URL)"},
		{"DB: postgres-url", false, "//u:hunter2@h:bad/db", "unparseable URL", "value hidden (unparseable URL)"},
		{"H: host", false, " //server/hook/TOKENLEAK", "m", "value hidden (no URL scheme): m"},
		{"DSN: string(min=99, secret=false)", false, "postgres://u:hunter2@h/db", "m", `"postgres://****@h/…" m`},
		{"DSN: string(min=99, secret=false)", false, "postgres://u:hunter2@h:bad/db", "m", "value hidden (unparseable URL): m"},
		{"DB: postgres-url", false, "app:hunter2@db:5432/app", "m", "value hidden (possible credentials): m"},
		{"DB: postgres-url", false, "postgres:/app:hunter2@db/app", "m", "value hidden (possible credentials): m"},
		{"DB: postgres-url", false, "https://ghp_secret@github.com/x", "m", `"https://****@github.com/…" m`},
		{"DSN: string(min=99, secret=false)", false, "/cb?r=https://u:hunter2@h", "m", "value hidden (possible credentials): m"},
		{"DSN: string(min=99, secret=false)", false, "see https://ghp_secret@github.com/x", "m", "value hidden (unparseable URL): m"},
		{"DB: postgres-url", false, "postgres://h/db?password=hunter2", "m", `"postgres://h/…" m`},
		{"DB: postgres-url", false, "postgres://u:pw@h/db?sslmode=require&api_key=hunter2", "m", `"postgres://****@h/…" m`},
		{"DB: postgres-url", false, "postgres://h/db?sslpassword=hunter2", "m", `"postgres://h/…" m`},
		{"DB: postgres-url", false, "postgres://h/db?access-token=hunter2", "m", `"postgres://h/…" m`},
		{"DB: postgres-url", false, "postgres://h/db?sslmode=require", "m", `"postgres://h/…" m`},
		{"U: url(schemes=https)", false, "http://a.blob.core.windows.net/c?sv=1&sig=SIGLEAK", "m", `"http://a.blob.core.windows.net/…" m`},
		{"U: url(schemes=ssh)", false, "https://api.telegram.org/bot1:TGLEAK/send", "m", `"https://api.telegram.org/…" m`},
		{"U: url(schemes=ssh)", false, "https://ghp_LEAK:x-oauth-basic@github.com/o/r", "m", `"https://****@github.com/…" m`},
		{"U: url(host=false)", false, "mailto:a@b.co", "m", "value hidden (possible credentials): m"},
		{"U: url", false, "postgres://app:4711#Xy@db:5432/app", "m", "value hidden (possible credentials): m"},
		{"U: url", false, "glpat-AbC123:x@gitlab.com/o/r", "m", "value hidden (possible credentials): m"},
		{"U: url", false, "//h/x?api_key=SECRETX", "m", "value hidden (no URL scheme): m"},
		{"U: url(host=false)", false, "file:///tmp/x", "m", `"file:/…" m`},
		{"DATABASE_DSN: string(pattern='.*', secret=false)", false, "app:hunter2@tcp(db)/x", "m", "value hidden (possible credentials): m"},
		{"X: string(secret=false)", false, "user:pw@host", "m", "value hidden (possible credentials): m"},
		{"X: string(secret=false)", false, "a@b.com", "m", `"a@b.com" m`},
		{"X: string(secret=false)", false, "x:y", "m", `"x:y" m`},
		{"P: list(of=port)", false, "80,99999", "element #2: out of range 1..65535", "element #2: out of range 1..65535"},
		{"P: list(of=port)", true, "80,99999", "element #2: x", "value hidden (secret): element #2: x"},
		{"DB: postgres-url", false, "host=db user=app password=hunter2", "missing scheme", "value hidden (no URL scheme): missing scheme"},
		{"DB: url", false, "Server=db;User Id=app;Password=hunter2;", "missing scheme", "value hidden (no URL scheme): missing scheme"},
		{"C: string(secret=false)", false, "/usr/bin/curl https://h/hook/TOKENLEAK", "m", "value hidden (no URL scheme): m"},
		{"DB: postgres-url", false, "localhost", "missing scheme", "value hidden (no URL scheme): missing scheme"},
		{"DB: postgres-url", false, "host=db user=a@b", "missing scheme", "value hidden (possible credentials): missing scheme"},
		{"X: string(min=99)", false, "plain-text-value", "m", "value hidden (set secret=false to show): m"},
		{"CREDS: json", false, `{"private_key":"hunter2`, "not valid JSON", "value hidden (set secret=false to show): not valid JSON"},
		{"X: string(secret=false)", false, "plain-text-value", "m", `"plain-text-value" m`},
		{"DB: postgres-url", false, "postgres://user:pa@ss/word@server/db", "m", "value hidden (possible credentials): m"},
		{"DB: postgres-url", false, "postgres://user:pa%40ss@server/db", "m", `"postgres://****@server/…" m`},
		{"H: host", false, "//server/hook/TOKENLEAK", "m", "value hidden (no URL scheme): m"},
		{"N: int", false, "user%25%33%41pw%40host", "not an integer", "value hidden (possible credentials): not an integer"},
	}
	for _, tt := range tests {
		if got := Describe(rule(t, tt.rule), tt.secret, tt.value, tt.msg); got != tt.want {
			t.Errorf("%s: got %q want %q", tt.rule, got, tt.want)
		}
	}
}

func TestWriteTextSpecExample(t *testing.T) {
	rep := Report{Checked: 12, Problems: []Problem{
		{Var: "PORT", Type: "port", Kind: KindInvalid, Message: `"80800" out of range 1..65535`},
		{Var: "API_KEY", Type: "string", Kind: KindInvalid, Message: "value hidden (secret): shorter than 32 characters — Stripe secret key"},
		{Var: "DATABASE_URL", Type: "postgres-url", Kind: KindMissing, Message: "not set"},
	}}
	var b strings.Builder
	WriteText(&b, rep, "/etc/envbouncer/env.schema.yaml", false)
	want := `envbouncer: 3 problems (schema: /etc/envbouncer/env.schema.yaml)

missing
  DATABASE_URL  postgres-url  not set
invalid
  API_KEY       string        value hidden (secret): shorter than 32 characters — Stripe secret key
  PORT          port          "80800" out of range 1..65535
`
	if b.String() != want {
		t.Errorf("got\n%s\nwant\n%s", b.String(), want)
	}
}

func TestWriteTextEnvFileGroup(t *testing.T) {
	rep := Report{WarnOnly: true, Checked: 1, Problems: []Problem{
		{Var: "PORT", Kind: KindDuplicate, Message: "duplicate key", Source: ".env", Line: 3},
		{Var: "1BAD", Kind: KindBadKey, Message: "invalid key name", Source: ".env", Line: 2},
		{Var: "PORT", Kind: KindDuplicate, Message: "duplicate key", Source: ".env", Line: 1},
		{Var: "X", Type: "string", Kind: KindFileConflict, Message: "both X and X_FILE set"},
	}}
	var b strings.Builder
	WriteText(&b, rep, "", false)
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

// A bad-key name is raw text from the file and may hold a secret: never printed.
func TestBadKeyNameNeverPrinted(t *testing.T) {
	raw := "postgres://u:S3CR3T@h/db?sslmode=require"
	rep := Report{Checked: 1, Problems: []Problem{{Var: raw, Kind: KindBadKey, Message: "invalid key name", Source: ".env", Line: 4}}}

	var b strings.Builder
	WriteText(&b, rep, "", false)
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
	if rep.Problems[0].Var != raw {
		t.Error("input report was mutated")
	}
}

func TestWriteTextSmall(t *testing.T) {
	var b strings.Builder
	WriteText(&b, Report{OK: true, Checked: 1, Problems: []Problem{}}, "x.yaml", false)
	if b.String() != "envbouncer: ok (1 var checked)\n" {
		t.Error(b.String())
	}
	b.Reset()
	WriteText(&b, Report{OK: true, Checked: 12}, "", false)
	if b.String() != "envbouncer: ok (12 vars checked)\n" {
		t.Error(b.String())
	}
	b.Reset()
	WriteText(&b, Report{Checked: 1, Problems: []Problem{{Var: "A", Type: "int", Kind: KindMissing, Message: "not set"}}}, "", true)
	if !strings.HasPrefix(b.String(), "envbouncer: 1 problem\n") || !strings.Contains(b.String(), "\x1b[1mmissing\x1b[0m") {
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
	b.Reset()
	five := "5"
	WriteJSON(&b, Report{Checked: 1, Problems: []Problem{{Var: "N", Type: "int", Kind: KindInvalid, Message: `"x" not an integer (default: "5")`, Default: &five}}})
	want = `{"ok":false,"warnOnly":false,"checked":1,"problems":[{"var":"N","type":"int","kind":"invalid","message":"\"x\" not an integer (default: \"5\")","default":"5"}]}` + "\n"
	if b.String() != want {
		t.Errorf("got %s", b.String())
	}
}

// Bad keys are ordered by line, not by their hidden text, and before named duplicates.
func TestWriteTextBadKeyOrder(t *testing.T) {
	rep := Report{Checked: 1, Problems: []Problem{
		{Var: "Ab=", Kind: KindBadKey, Message: "invalid key name", Source: ".env", Line: 5},
		{Var: "PORT", Kind: KindDuplicate, Message: "duplicate key", Source: ".env", Line: 1},
		{Var: "Zx=", Kind: KindBadKey, Message: "invalid key name", Source: ".env", Line: 2},
	}}
	var b strings.Builder
	WriteText(&b, rep, "", false)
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

func TestURLSecondCredentialHidden(t *testing.T) {
	for _, v := range []string{
		"postgres://u:pw@db/app?next=http://a:leak@b",
		"postgres://u:pw@db/app#x:leak@y",
		"postgres://u:pw@db/a:leak@b",
		"postgres://u:pw@db/app?next=http%3A%2F%2Fa%3Aleak%40b",
		"postgres://u:pw@db/app?next=https%3A%2F%2Fa%3Aleak%40db&d=50%",
		"https://h/?next=https%3A%2F%2Fa%3Aleak%40db&d=50%",
		"https://h/?next=a%253Aleak%2540db",
	} {
		rs := rules(t, "DB: string(min=999, secret=false, default="+strconv.Quote(v)+")")
		res := Run(rs, map[string]string{"DB": v}, Options{})
		if len(res.Problems) != 1 {
			t.Fatalf("%s: %+v", v, res.Problems)
		}
		if d := Describe(rs[0], false, v, "m"); strings.Contains(d, "leak") || strings.Contains(d, "pw") {
			t.Errorf("%s: Describe leaks: %q", v, d)
		}
		var text, js strings.Builder
		WriteText(&text, Report{Problems: res.Problems}, "", false)
		WriteJSON(&js, Report{Problems: res.Problems})
		for _, out := range []string{text.String(), js.String()} {
			if strings.Contains(out, "leak") || strings.Contains(out, ":pw@") || strings.Contains(out, "pw@") {
				t.Errorf("%s: output leaks: %q", v, out)
			}
		}
	}
}

func TestOpaqueAndStrayPercentCredentialHidden(t *testing.T) {
	for _, c := range []struct{ rule, v string }{
		{"R: redis-url", "redis:u%3Aleak%40host"},
		{"S: string(min=999, secret=false)", "postgres%3A%2F%2Fu%3Aleak%40h 100%"},
	} {
		rs := rules(t, c.rule)
		if d := Describe(rs[0], false, c.v, "m"); strings.Contains(d, "leak") {
			t.Errorf("%s: Describe leaks: %q", c.v, d)
		}
	}
}

func TestWriteTextCapsPadding(t *testing.T) {
	var b strings.Builder
	WriteText(&b, Report{Checked: 2, Problems: []Problem{
		{Var: strings.Repeat("A", 5000), Kind: KindInvalid, Message: "bad"},
		{Var: "B", Kind: KindInvalid, Message: "bad"},
	}}, "", false)
	if b.Len() >= 6000 {
		t.Errorf("output %d bytes", b.Len())
	}
}
