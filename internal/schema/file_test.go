package schema

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func writeSchema(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "env.schema.yaml")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

const specExample = `$schema: ./envbouncer.schema.json
PORT: port(min=1024)
LOG_LEVEL?: enum(debug, info, warn, ci)
DATABASE_URL: postgres-url
API_KEY:
  type: string
  min: 32
  pattern: '^sk_'
  desc: Stripe secret key
CACHE_KEY_PREFIX: string(secret=false)
`

func TestLoadFileSpecExample(t *testing.T) {
	rules, err := LoadFile(writeSchema(t, specExample))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, r := range rules {
		names = append(names, r.Name)
	}
	if !reflect.DeepEqual(names, []string{"PORT", "LOG_LEVEL", "DATABASE_URL", "API_KEY", "CACHE_KEY_PREFIX"}) {
		t.Fatal(names)
	}
	if *rules[0].Min != 1024 || !rules[1].Optional || !rules[1].CI || len(rules[1].Values) != 3 {
		t.Error("PORT/LOG_LEVEL")
	}
	// bare unquoted ci is the ci flag, so the members are debug, info, warn
	k := rules[3]
	if k.Type != "string" || *k.Min != 32 || k.Pattern.String() != "^sk_" || k.Desc != "Stripe secret key" {
		t.Errorf("API_KEY %+v", k)
	}
	if s := rules[4].Secret; s == nil || *s {
		t.Error("CACHE_KEY_PREFIX secret=false")
	}
}

func TestLoadFileForms(t *testing.T) {
	rules, err := LoadFile(writeSchema(t, `{"$schema": "x", "$comment": [1], "PORT": "port",
		"DB?": {"type": "postgres-url", "db": true},
		"ENV": {"type": "enum", "values": ["ci", "prod"]},
		"U1": {"type": "url", "schemes": ["http", "https"]},
		"U2": {"type": "url", "schemes": "http|https"},
		"L1": {"type": "list", "of": "port(min=1024)"},
		"L2": {"type": "list", "of": {"type": "port", "min": 1024}},
		"OPT": {"type": "string", "required": false},
		"REQ": {"type": "string", "required": true}}`))
	if err != nil {
		t.Fatal(err)
	}
	by := map[string]*Rule{}
	for _, r := range rules {
		by[r.Name] = r
	}
	if !by["DB"].Optional || !by["DB"].DB {
		t.Error("DB")
	}
	if !reflect.DeepEqual(by["ENV"].Values, []string{"ci", "prod"}) || by["ENV"].CI {
		t.Error("ENV: quoted ci must stay a member")
	}
	if !reflect.DeepEqual(by["U1"].Schemes, by["U2"].Schemes) || len(by["U1"].Schemes) != 2 {
		t.Error("schemes forms")
	}
	if *by["L1"].Of.Min != 1024 || *by["L2"].Of.Min != 1024 {
		t.Error("of forms")
	}
	if !by["OPT"].Optional || by["REQ"].Optional {
		t.Error("required")
	}
	if len(rules) != 9 {
		t.Errorf("got %d rules, $ keys must be skipped", len(rules))
	}
}

func TestLoadFileErrors(t *testing.T) {
	tests := []struct{ body, want string }{
		{"TOKEN: string\nTOKEN?: string\n", "TOKEN"},
		{"PORT: port\nPORT: int\n", "PORT"},
		{"A: {type: enum, values: [a], \"\": b}\n", "option names must be non-empty"},
		{"API_KEY:\n  type: string\n  min: 1\n  min: 2\n", `duplicate key "min"`},
		{"X?:\n  type: string\n  required: true\n", "required"},
		{"X:\n  type: string\n  required: true\n  default: a\n", "default"},
		{"X:\n  type: string\n  required: maybe\n", "required"},
		{"bad-name: port\n", "bad-name"},
		{"X: [1]\n", "X: rule must be a string or object"},
		{"A: &a port\nB: *a\n", "YAML anchors and aliases are not supported"},
		{"$defs: &d {type: port}\nX: string\n", "YAML anchors and aliases are not supported"},
		{"X:\n  min: 1\n", `missing "type"`},
		{"X:\n", "empty rule"},
		{"X:\n  type: port\n  mn: 1\n", `unknown option "mn"`},
		{"X:\n  type: list\n  of: {type: port, required: false}\n", `unknown option "required"`},
		{"X: {type: int, values: []}\n", `unknown option "values"`},
		{"X: {values: [], type: int}\n", `unknown option "values"`},
		{"X: {type: string, values: [a]}\n", `unknown option "values"`},
		{"X: {type: bogus, values: []}\n", `unknown type "bogus"`},
		{"- PORT\n", "mapping"},
		{"X: port(\n", "X"},
		{"$schema: a\n$schema: b\nX: string\n", `duplicate key "$schema"`},
		{"---\nA: port\n---\nB: int\n", "multiple YAML documents not allowed"},
		{"A: [1\n", ":1: "},
		{"A:\n  type: string\n  default: null\n", "must not be null"},
		{"A:\n  type: string\n  desc: ~\n", "must not be null"},
		{"A:\n  type: string\n  default:\n", "must not be null"},
		{"A:\n  type: enum\n  values: [a, ~]\n", "members must be strings"},
		{"A:\n  type: url\n  schemes: [http, ~]\n", "members must be strings"},
	}
	for _, tt := range tests {
		p := writeSchema(t, tt.body)
		_, err := LoadFile(p)
		if err == nil || !strings.Contains(err.Error(), p+":") || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%q: err = %v; want path:line and %q", tt.body, err, tt.want)
		}
	}
	if _, err := LoadFile(filepath.Join(t.TempDir(), "missing.yaml")); err == nil {
		t.Error("missing file")
	}
}

func TestLoadFileEmpty(t *testing.T) {
	for _, body := range []string{"# nothing\n", "", "---\n", "~\n"} {
		rules, err := LoadFile(writeSchema(t, body))
		if err != nil || len(rules) != 0 {
			t.Fatalf("%q: %v %v", body, rules, err)
		}
	}
}

func TestInlineAndMerge(t *testing.T) {
	if _, err := Inline([]string{"TOKEN: string", "TOKEN?: int"}); err == nil || !strings.Contains(err.Error(), "TOKEN") {
		t.Errorf("duplicate inline: %v", err)
	}
	file, _ := LoadFile(writeSchema(t, "A: string\nPORT: port\nB: int\n"))
	inline, err := Inline([]string{"C: bool", "PORT: port(min=1024)"})
	if err != nil {
		t.Fatal(err)
	}
	got := Merge(file, inline)
	var names []string
	for _, r := range got {
		names = append(names, r.Name)
	}
	if !reflect.DeepEqual(names, []string{"A", "PORT", "B", "C"}) || *got[1].Min != 1024 {
		t.Errorf("%v", names)
	}
}
