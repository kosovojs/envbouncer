# envbouncer Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Build `envbouncer`, a single static Go binary that validates env vars (process env or a `.env` file) against inline rules and/or a YAML/JSON schema, reports every problem without leaking secrets, and can `exec` the app as a Docker entrypoint.

**Architecture:** `internal/schema` turns rule text and schema files into `[]*schema.Rule` and validates single values. `internal/dotenv` parses `.env` files. `internal/check` runs rules over an env map (missing/empty, `*_FILE`, normalization), redacts values and renders text/JSON reports. `cmd/envbouncer` wires flags, exit codes, exec mode and `init`.

**Tech Stack:** Go 1.26, stdlib, `go.yaml.in/yaml/v3`.

**Spec:** `docs/superpowers/specs/2026-11-14-envbouncer-design.md`

## Global Constraints

- Go 1.26 (`go 1.26` in `go.mod`; go1.26.10 installed). Module `github.com/kosovojs/envbouncer`. Binary `envbouncer`, `main` in `cmd/envbouncer`. Library code only under `internal/`.
- Packages are fixed: `internal/schema`, `internal/dotenv`, `internal/check`, `cmd/envbouncer` (package `main`). Create or modify only the files your task lists.
- Dependencies: stdlib plus `go.yaml.in/yaml/v3`, used through `yaml.Node` (key order, duplicate detection). CLI uses stdlib `flag`. Tests use stdlib `testing` with table tests. No testify and no golden-file frameworks (golden strings go inline).
- Ponytail: write the minimum code that meets the spec. No interfaces with one implementation, no exported names beyond the Interfaces blocks, no helpers "for later". Mark deliberate simplifications with a `// ponytail:` comment.
- **No value leaks.** No env value, `.env` line content or `*_FILE` content may appear in any output (text, JSON, error) except where `check.Describe` (Task 5) allows it: non-secret values, quoted, truncated, with URL passwords masked. Never put a Go library error string (`strconv`, `net/url`, `net/mail`, `net/netip`, `time`, `encoding/json`, `os`) into a message about a value. Build the message from the rule. Schema/rule text is not secret, so schema errors may quote it.
- Values are never trimmed (`" 8080"` is not an int). Vars are required by default.
- Exit codes: 0 valid (or `--warn-only`), 1 validation failed, 2 usage error / bad schema / unparseable `.env` / unreadable file, 126 exec target not executable or `syscall.Exec` failed, 127 exec target not found.
- Text output goes to stderr. `--format json` goes to stdout, or to stderr in exec mode. CLI-level errors are one line, `envbouncer: <message>`, on stderr, in plain text in both formats.
- Problem kinds (exact strings): `missing`, `invalid`, `duplicate`, `bad-key`, `file-conflict`, `file-unreadable`.
- Secret name words (case-insensitive, `_`-separated): `password passwd pass pwd secret token key apikey credential credentials auth private salt`.
- Exec mode is unix-only: `//go:build unix` and `//go:build !unix` files. `check` must compile on windows.
- Static builds: `CGO_ENABLED=0` for linux/amd64, linux/arm64, darwin/amd64, darwin/arm64.
- Every commit: `gofmt -l .` prints nothing, and `go vet ./...` and `go test ./...` pass. Test code below is pasted compactly in places (one-line `if`, `a; b`): run `gofmt -w` on it before committing. Commit with `git commit -m "<type>: <subject>" -m "Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>"`.
- **[plan call]** marks a decision the spec left open. Implement it as written.

## Review Focus

1. `.env` and process-env values containing `#` without whitespace before it, or `=` (`PASS=abc#123`, `URL=http://h/#f`, `TOKEN=YWJj==`): kept verbatim. Tests: Task 4 `TestParse` rows, Task 7 `TestCheckValueWithEquals`.
2. `.env` files edited on Windows (CRLF line endings, UTF-8 BOM): parsed exactly like LF files, with no `\r` in values. Tests: Task 4 `TestParse` rows.
3. A credentialed URL in a var whose type is not a URL type (`DSN: string(min=99)` = `postgres://u:pw@h/db`) fails validation: the password is still masked. If the URL does not parse, the value is hidden entirely when the type is URL-family or the value contains `://` (spec §7). Tests: Task 5 `TestDescribe` rows, Task 7 `TestCheckNeverLeaksSecrets`.
4. Long or multibyte values in messages: cut at 60 runes (never mid-rune), control characters escaped. Tests: Task 5 `TestDescribe` rows.
5. Flags written after inline rules (`envbouncer 'PORT: port' -q`), which is easy to do when editing a Dockerfile `CMD`: still parsed as flags **[plan call]**. Test: Task 7 `TestCheckFlagsAfterRules`.
6. Rejected or hidden by design: `-q` on success prints nothing in either format; durations need a unit (`0`, `-0`, `+0` are rejected, also as `min`/`max`); YAML anchors and aliases are schema errors; a var's `default` is shown in invalid-value messages and JSON but never for secret vars. Tests: Task 7 `TestCheckOK`, Task 2 `TestValidate`/`TestBuildErrors`, Task 3 `TestLoadFileErrors`, Task 6 `TestRunMissingEmpty`.

---

### Task 1: Module scaffold + rule grammar (stage 1 tokens)

Spec §5.1. Stage 1 turns rule text into untyped tokens. It knows nothing about types or options. Task 2 interprets the tokens.

**Files:**
- Create: `go.mod`, `.gitignore` (contents: `/envbouncer` and `/dist/`)
- Create: `internal/schema/parse.go`
- Test: `internal/schema/parse_test.go`

**Interfaces:**
- Consumes: nothing.
- Produces:
```go
package schema

// Expr is an untyped type expression: TYPE [ '(' args ')' ].
type Expr struct {
	Type string
	Args []Arg // nil when there are no parens or the parens are empty
}

// Arg is one stage-1 token.
type Arg struct {
	Key    string // option name when written IDENT=value, else ""
	Value  string // bare text (surrounding whitespace trimmed) or quoted content; "" when Sub != nil
	Quoted bool   // value was written in '…' or "…"
	Sub    *Expr  // value was written as TYPE(...)
}

// ParseRule parses an inline rule "NAME[?]: typeexpr".
func ParseRule(s string) (name string, optional bool, e Expr, err error)

// ParseExpr parses a typeexpr; surrounding whitespace is ignored.
func ParseExpr(s string) (Expr, error)
```

**Grammar rules to implement:**
- `NAME` is `[A-Za-z_][A-Za-z0-9_]*`, followed by an optional `?`, then `:` right away (no whitespace before `:`), then any whitespace, then the typeexpr. ParseExpr trims whitespace around the whole typeexpr. Implement the NAME check as an unexported `validName(s string) bool` in `parse.go`; Task 3 reuses it.
- `TYPE` and `IDENT` are `[a-z][a-zA-Z0-9-]*`. No whitespace is allowed between `TYPE` and `(`. Only whitespace may follow the closing `)`.
- Args are split on `,` at depth 0, and each arg's surrounding whitespace is trimmed. An arg that starts with `IDENT=` has a `Key`, and the rest of the arg is its value. A value that starts with `'` or `"` runs literally to the next quote of the same kind. There are no escapes, and only whitespace may follow before `,` or `)`. A value that starts with `TYPE(` is a nested `Expr` in `Sub`. Anything else is bare: the text up to `,` or `)`, trimmed. It may contain `=` and inner spaces, but a `(`, `'` or `"` inside it is an error.
- **[plan call]** An empty arg (`enum(a,,b)`, `enum(a,)`) and an unquoted empty value (`min=`) are errors. Use `''` for an empty value.
- Errors name the offending token or character. ParseRule errors start with `NAME: ` once the name has parsed. Before that, they quote the rule text.

- [ ] **Step 1: Scaffold the module**

Run: `go mod init github.com/kosovojs/envbouncer && go mod edit -go=1.26`, and write `.gitignore`.

- [ ] **Step 2: Write the failing tests**

```go
package schema

import ("reflect"; "strings"; "testing")

func a(k, v string) Arg { return Arg{Key: k, Value: v} }
func q(k, v string) Arg { return Arg{Key: k, Value: v, Quoted: true} }

func TestParseRule(t *testing.T) {
	tests := []struct {
		in   string
		name string
		opt  bool
		want Expr
	}{
		{"PORT: port(min=1024)", "PORT", false, Expr{"port", []Arg{a("min", "1024")}}},
		{"LOG_LEVEL?: enum(debug, info, warn, error, ci)", "LOG_LEVEL", true, Expr{"enum", []Arg{a("", "debug"), a("", "info"), a("", "warn"), a("", "error"), a("", "ci")}}},
		{`API_KEY: string(min=32, pattern="^sk_", secret)`, "API_KEY", false, Expr{"string", []Arg{a("min", "32"), q("pattern", "^sk_"), a("", "secret")}}},
		{`ALLOWED_HOSTS: list(of=host, sep=",")`, "ALLOWED_HOSTS", false, Expr{"list", []Arg{a("of", "host"), q("sep", ",")}}},
		{"FEATURE_X: bool(strict)", "FEATURE_X", false, Expr{"bool", []Arg{a("", "strict")}}},
		{"X: list(of=port(min=1024), sep=';')", "X", false, Expr{"list", []Arg{{Key: "of", Sub: &Expr{"port", []Arg{a("min", "1024")}}}, q("sep", ";")}}},
		{"X:string", "X", false, Expr{Type: "string"}},
		{"X:   port  ", "X", false, Expr{Type: "port"}},
		{"X: port()", "X", false, Expr{Type: "port"}},
		{"X: enum( a , b c )", "X", false, Expr{"enum", []Arg{a("", "a"), a("", "b c")}}},
		{"X: enum('ci', prod)", "X", false, Expr{"enum", []Arg{q("", "ci"), a("", "prod")}}},
		{`X: string(pattern='^\d{1,3}$')`, "X", false, Expr{"string", []Arg{q("pattern", `^\d{1,3}$`)}}},
		{`X: string(pattern='a|b', desc="it's")`, "X", false, Expr{"string", []Arg{q("pattern", "a|b"), q("desc", "it's")}}},
		{"X: url(schemes=http|https)", "X", false, Expr{"url", []Arg{a("schemes", "http|https")}}},
		{"X: string(default=a=b)", "X", false, Expr{"string", []Arg{a("default", "a=b")}}},
		{"_x9?: postgres-url(db)", "_x9", true, Expr{"postgres-url", []Arg{a("", "db")}}},
	}
	for _, tt := range tests {
		name, opt, e, err := ParseRule(tt.in)
		if err != nil || name != tt.name || opt != tt.opt || !reflect.DeepEqual(e, tt.want) {
			t.Errorf("ParseRule(%q) = %q %v %+v %v; want %q %v %+v", tt.in, name, opt, e, err, tt.name, tt.opt, tt.want)
		}
	}
}

func TestParseRuleErrors(t *testing.T) {
	tests := []struct{ in, prefix string }{
		{"PORT port", ""}, {"1X: int", ""}, {"X-Y: int", ""}, {"X : int", ""}, {"X?", ""},
		{"X: ", "X: "}, {"X: Port", "X: "}, {"X: port (min=1)", "X: "}, {"X: port(min=1", "X: "},
		{"X: port(min=1))", "X: "}, {"X: int junk", "X: "}, {"X: enum(a,,b)", "X: "}, {"X: enum(a,)", "X: "},
		{"X: string(min=)", "X: "}, {"X: enum(a'b)", "X: "}, {"X: string(pattern='abc)", "X: "},
		{`X: string(pattern="x"y)`, "X: "}, {"X: list(of=port(min=1)", "X: "},
	}
	for _, tt := range tests {
		_, _, _, err := ParseRule(tt.in)
		if err == nil || !strings.HasPrefix(err.Error(), tt.prefix) {
			t.Errorf("ParseRule(%q) err = %v; want error with prefix %q", tt.in, err, tt.prefix)
		}
	}
}

func TestParseExpr(t *testing.T) {
	e, err := ParseExpr("  port(min=1)  ")
	if err != nil || !reflect.DeepEqual(e, Expr{"port", []Arg{a("min", "1")}}) {
		t.Errorf("got %+v %v", e, err)
	}
	if _, err := ParseExpr(""); err == nil {
		t.Error("empty expr: want error")
	}
}
```

- [ ] **Step 3: Run the tests to verify they fail**

Run: `go test ./internal/schema/`
Expected: FAIL (build error: `undefined: ParseRule`).

- [ ] **Step 4: Implement `ParseRule` and `ParseExpr` in `internal/schema/parse.go`**

Use a small recursive-descent parser over the string (rune index). No regexp is needed beyond the name/ident checks.

- [ ] **Step 5: Run the tests to verify they pass**

Run: `go test ./internal/schema/`
Expected: PASS

- [ ] **Step 6: Commit**

```bash
git add go.mod .gitignore internal/schema/parse.go internal/schema/parse_test.go
git commit -m "feat: module scaffold and rule grammar tokenizer" -m "Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>"
```

---

### Task 2: Rule model, option interpretation (stage 2), validators

Spec §5.1 (stage 2), §6.1, §6.2.

**Files:**
- Create: `internal/schema/rule.go` (Rule, Build, type table)
- Create: `internal/schema/validate.go` (Validate, ParseBool)
- Test: `internal/schema/rule_test.go`, `internal/schema/validate_test.go`

**Interfaces:**
- Consumes: `Expr`, `Arg`, `ParseRule`, `ParseExpr` (Task 1).
- Produces:
```go
type Rule struct {
	Name       string
	Type       string   // as written: "port", "postgres-url", …
	Optional   bool     // '?', required: false, or default set
	Default    *string  // never injected or validated; shown in invalid-value messages of non-secret vars (Task 6)
	Secret     *bool    // nil = detect by name (Task 5)
	AllowEmpty bool
	Desc       string
	NoFile     bool     // file=false
	Min, Max   *int64   // int, port (always set), string (runes), list (count), duration (ns)
	MinF, MaxF *float64 // number
	Pattern    *regexp.Regexp
	StartsWith string
	EndsWith   string
	Strict     bool     // bool
	CI         bool     // enum
	DB         bool     // postgres-url, mysql-url
	Exists     bool     // path (also set by kind)
	Values     []string // enum members as written
	Schemes    []string // url family, lowercased; nil = any scheme
	NoHost     bool     // url host=false
	Version    int      // ip: 4|6, uuid: 1..8; 0 = any
	Of         *Rule    // list element rule (never nil for list; Name = list's Name)
	Sep        string   // list; default ","
	Kind       string   // path: "", "file", "dir"
}

func Build(name string, optional bool, e Expr) (*Rule, error)
func (r *Rule) Validate(v string) string // "" = valid, else a message that never contains v
func ParseBool(s string) (val, ok bool)  // case-insensitive true/false/1/0/yes/no/on/off/t/f
```
- Internal names that Task 10's test reads (package `schema`): `var types map[string]typeSpec` (keys = type names), `type typeSpec struct { opts map[string]optKind; … }` (keys = option names), and `var genericOpts map[string]optKind`. Pick the `optKind` constants yourself.

**Type table (exact):**

| type | options (kind) | preset defaults |
|---|---|---|
| `string` | `min` `max` (int ≥ 0), `pattern` (RE2), `startsWith` `endsWith` (string) | |
| `int` | `min` `max` (int) | |
| `number` | `min` `max` (float) | |
| `bool` | `strict` (bool) | |
| `enum` | `ci` (bool); 1+ positional members, no duplicates **[plan call]** | |
| `port` | `min` `max` (int, each within 1..65535) | Min=1, Max=65535 |
| `url` | `schemes` (`\|` list), `host` (bool) | |
| `postgres-url` | `schemes`, `host`, `db` (bool) | Schemes `postgres`, `postgresql` |
| `mysql-url` | `schemes`, `host`, `db` | Schemes `mysql` |
| `redis-url` | `schemes`, `host` | Schemes `redis`, `rediss` |
| `amqp-url` | `schemes`, `host` | Schemes `amqp`, `amqps` |
| `email`, `host`, `json` | none | |
| `ip` | `version` (4 or 6) | |
| `duration` | `min` `max` (`time.ParseDuration`; a unit is required, so `0`, `-0`, `+0` are rejected, bounds included) | |
| `uuid` | `version` (1..8) | |
| `list` | `of` (type), `sep` (non-empty string), `min` `max` (int ≥ 0) | Of = `string`, Sep = `,` |
| `path` | `exists` (bool), `kind` (`file` or `dir`; sets Exists) | |
| generic | `secret` (bool), `default` (string), `allowEmpty` (bool), `desc` (string), `file` (bool) | |

**Build rules:**
- A token with `Key == ""`, `!Quoted`, `Sub == nil` whose `Value` is one of the bare flags `secret strict ci exists db allowEmpty`, *and* that option applies to this type or is generic, sets that option to `true`. **[plan call]** `file` and `host` are not bare flags, so `enum(file, dir)` keeps both as members. Every other keyless token is a positional value. Positional values are only allowed for `enum`.
- Bool options accept only `true` and `false`. Int options use the int-type syntax `-?(0|[1-9][0-9]*)` (int64). Float options use the number-type syntax. A `Sub` is only allowed for `of`. `of` takes a `Sub` → `Build(name, false, *Sub)`, or a bare/quoted value → `ParseExpr` then `Build`. `schemes` splits on `|`, every part must be non-empty, and parts are lowercased.
- A preset's defaults apply first, and user options override them. `default` sets `Default` and `Optional = true`.
- Schema errors, each starting with `NAME: `: unknown type, unknown option (name the option and the type), the same option twice (bare or explicit), a positional value on a non-enum, a bad option value, min > max, port bounds outside 1..65535 (`port(min=0)`), a negative string/list bound, a bad regex, `ip` version not 4/6, `uuid` version not 1..8, `kind` not file/dir, empty `sep`, an enum with no members or a duplicate member.

**Validate messages (exact; return the first failure):**

| type | messages |
|---|---|
| string | `shorter than N characters`, `longer than N characters` (runes), `does not match pattern P` (`Pattern.String()`), `does not start with "X"`, `does not end with "X"` (`%q`) |
| int, port | `not an integer`, `out of range A..B` (a missing side prints empty: `out of range 5..`) |
| number | `not a number` (ParseFloat error, NaN, ±Inf, contains `x`/`X`/`_`), range as above with `strconv.FormatFloat(f, 'g', -1, 64)` |
| bool | `not a boolean`; strict: `not true or false` |
| enum | `not one of a, b` (members joined by `", "`); `ci` compares with `strings.EqualFold` |
| url family | `unparseable URL`, `missing scheme`, `scheme must be one of a\|b`, `missing host` (unless NoHost), `missing database name` (DB and `strings.TrimPrefix(u.Path, "/") == ""`) |
| email | `not an email address` (`mail.ParseAddress` fails, or `Name != ""`, or `Address != v`) |
| host | `not a hostname or IP address` (RFC 1123: labels `[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?` joined by `.`, ≤ 253 chars, no trailing dot; or `netip.ParseAddr` succeeds) |
| ip | `not an IP address`, `not an IPv4 address`, `not an IPv6 address` |
| duration | `not a duration (unit required, e.g. 30s)` (also for `0`, `-0`, `+0`), range printed with `time.Duration.String()` |
| uuid | `not a UUID` (canonical 8-4-4-4-12 hex, any case), `not a version N UUID` (hex digit at index 14) |
| json | `not valid JSON` |
| list | `element #N: empty`, `element #N: <element message>` (1-based **[plan call]**), `element count out of range A..B` |
| path | `does not exist`, `not a file`, `not a directory` |

- [ ] **Step 1: Write the failing tests** (`rule_test.go`)

```go
func mustRule(t *testing.T, s string) *Rule {
	t.Helper()
	name, opt, e, err := ParseRule(s)
	if err != nil { t.Fatal(err) }
	r, err := Build(name, opt, e)
	if err != nil { t.Fatal(err) }
	return r
}

func TestBuild(t *testing.T) {
	tests := []struct {
		in string
		ok func(r *Rule) bool
	}{
		{"P: port(min=1024)", func(r *Rule) bool { return *r.Min == 1024 && *r.Max == 65535 }},
		{"P: port", func(r *Rule) bool { return *r.Min == 1 && *r.Max == 65535 }},
		{"D: postgres-url", func(r *Rule) bool { return reflect.DeepEqual(r.Schemes, []string{"postgres", "postgresql"}) && !r.DB }},
		{"D: postgres-url(schemes=POSTGRES, db)", func(r *Rule) bool { return reflect.DeepEqual(r.Schemes, []string{"postgres"}) && r.DB }},
		{"E: enum(debug, 'ci', ci)", func(r *Rule) bool { return reflect.DeepEqual(r.Values, []string{"debug", "ci"}) && r.CI }},
		{"E: enum(file, dir)", func(r *Rule) bool { return reflect.DeepEqual(r.Values, []string{"file", "dir"}) }},
		{"S: string(secret=false)", func(r *Rule) bool { return r.Secret != nil && !*r.Secret }},
		{"S: string(secret)", func(r *Rule) bool { return r.Secret != nil && *r.Secret }},
		{"S: string(default=x)", func(r *Rule) bool { return r.Optional && *r.Default == "x" }},
		{"S?: string", func(r *Rule) bool { return r.Optional && r.Default == nil }},
		{"S: string(allowEmpty, file=false, desc='a, b')", func(r *Rule) bool { return r.AllowEmpty && r.NoFile && r.Desc == "a, b" }},
		{`S: string(min=2, max=5, pattern='^a', startsWith=a, endsWith=z)`, func(r *Rule) bool { return *r.Min == 2 && *r.Max == 5 && r.Pattern.String() == "^a" && r.StartsWith == "a" && r.EndsWith == "z" }},
		{"L: list", func(r *Rule) bool { return r.Of.Type == "string" && r.Sep == "," && r.Of.Name == "L" }},
		{"L: list(of=port(min=1024), sep=';')", func(r *Rule) bool { return r.Of.Type == "port" && *r.Of.Min == 1024 && r.Sep == ";" }},
		{"L: list(of='enum(a, b, ci)')", func(r *Rule) bool { return r.Of.CI && len(r.Of.Values) == 2 }},
		{"T: duration(min=1s, max=1m)", func(r *Rule) bool { return *r.Min == int64(time.Second) && *r.Max == int64(time.Minute) }},
		{"N: number(min=0.5)", func(r *Rule) bool { return *r.MinF == 0.5 && r.MaxF == nil }},
		{"F: path(kind=dir)", func(r *Rule) bool { return r.Kind == "dir" && r.Exists }},
		{"U: url(host=false)", func(r *Rule) bool { return r.NoHost }},
		{"I: ip(version=4)", func(r *Rule) bool { return r.Version == 4 }},
		{"B: bool(strict)", func(r *Rule) bool { return r.Strict }},
	}
	for _, tt := range tests {
		if r := mustRule(t, tt.in); !tt.ok(r) {
			t.Errorf("%s: got %+v", tt.in, r)
		}
	}
}

func TestBuildErrors(t *testing.T) {
	tests := []struct{ in, want string }{
		{"X: nope", `unknown type "nope"`},
		{"X: port(foo=1)", `unknown option "foo"`},
		{"X: string(host=false)", `unknown option "host"`},
		{"X: port(secret, secret=false)", `duplicate option "secret"`},
		{"X: string(a)", "only enum"},
		{"X: bool(file)", "only enum"},
		{"X: string(ci)", "only enum"},
		{"X: enum()", "enum"},
		{"X: enum(a, a)", `duplicate`},
		{"X: bool(strict=yes)", "strict"},
		{"X: int(min=abc)", "min"},
		{"X: int(min=007)", "min"},
		{"X: int(min=5, max=1)", "min greater than max"},
		{"X: port(min=0)", "min"},
		{"X: port(max=70000)", "max"},
		{"X: string(min=-1)", "min"},
		{"X: list(max=-1)", "max"},
		{"X: string(pattern='(')", "pattern"},
		{"X: ip(version=5)", "version"},
		{"X: uuid(version=9)", "version"},
		{"X: path(kind=link)", "kind"},
		{"X: list(of=nope)", `unknown type "nope"`},
		{"X: list(sep='')", "sep"},
		{"X: url(schemes=http||https)", "schemes"},
		{"X: duration(min=30)", "min"},
		{"X: duration(min=0)", "min"},
		{"X: duration(max=-0)", "max"},
		{"X: duration(max=+0)", "max"},
		{"X: string(desc=port(1))", "desc"},
	}
	for _, tt := range tests {
		name, opt, e, err := ParseRule(tt.in)
		if err != nil { t.Fatalf("%s: stage 1: %v", tt.in, err) }
		_, err = Build(name, opt, e)
		if err == nil || !strings.HasPrefix(err.Error(), "X: ") || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: err = %v; want X: …%s…", tt.in, err, tt.want)
		}
	}
}
```

- [ ] **Step 2: Write the failing tests** (`validate_test.go`)

```go
func TestValidate(t *testing.T) {
	tests := []struct{ rule, v, want string }{
		{"X: string(min=3)", "ab", "shorter than 3 characters"},
		{"X: string(min=3)", "äöü", ""},
		{"X: string(max=2)", "abc", "longer than 2 characters"},
		{`X: string(pattern="^sk_")`, "pk_1", "does not match pattern ^sk_"},
		{`X: string(pattern='a|b')`, "xbx", ""},
		{"X: string(startsWith=sk_)", "pk", `does not start with "sk_"`},
		{"X: string(endsWith=.pem)", "a.key", `does not end with ".pem"`},
		{"X: int", "42", ""}, {"X: int", "-7", ""}, {"X: int", "0", ""},
		{"X: int", "+1", "not an integer"}, {"X: int", "007", "not an integer"}, {"X: int", "1_000", "not an integer"},
		{"X: int", "0x10", "not an integer"}, {"X: int", "1e3", "not an integer"}, {"X: int", "3.7", "not an integer"},
		{"X: int", " 8", "not an integer"}, {"X: int", "9223372036854775808", "not an integer"},
		{"X: int(min=5, max=10)", "11", "out of range 5..10"},
		{"X: int(min=5)", "4", "out of range 5.."},
		{"X: port", "8080", ""}, {"X: port", "80800", "out of range 1..65535"}, {"X: port", "0", "out of range 1..65535"},
		{"X: port", "080", "not an integer"}, {"X: port(min=1024)", "80", "out of range 1024..65535"},
		{"X: number", "3.7", ""}, {"X: number", ".5", ""}, {"X: number", "-1e3", ""},
		{"X: number", "NaN", "not a number"}, {"X: number", "Inf", "not a number"}, {"X: number", "-inf", "not a number"},
		{"X: number", "0x1p3", "not a number"}, {"X: number", "1_0", "not a number"}, {"X: number", "1e400", "not a number"},
		{"X: number", " 1", "not a number"}, {"X: number(max=1.5)", "2", "out of range ..1.5"},
		{"X: bool", "TRUE", ""}, {"X: bool", "yes", ""}, {"X: bool", "Off", ""}, {"X: bool", "t", ""}, {"X: bool", "0", ""},
		{"X: bool", "maybe", "not a boolean"}, {"X: bool", "y", "not a boolean"},
		{"X: bool(strict)", "true", ""}, {"X: bool(strict)", "True", "not true or false"}, {"X: bool(strict)", "1", "not true or false"},
		{"X: enum(debug, info)", "info", ""}, {"X: enum(debug, info)", "INFO", "not one of debug, info"},
		{"X: enum(debug, info, ci)", "INFO", ""},
		{"X: url", "https://example.com/x", ""}, {"X: url", "example.com", "missing scheme"},
		{"X: url", "https://", "missing host"}, {"X: url", "file:///tmp/x", "missing host"},
		{"X: url(host=false)", "file:///tmp/x", ""}, {"X: url", "http://[::1", "unparseable URL"},
		{"X: url(schemes=https)", "http://a", "scheme must be one of https"},
		{"X: postgres-url", "postgresql://u:p@db:5432/app", ""},
		{"X: postgres-url", "mysql://db/app", "scheme must be one of postgres|postgresql"},
		{"X: postgres-url(db)", "postgres://db:5432", "missing database name"},
		{"X: postgres-url(db)", "postgres://db/", "missing database name"},
		{"X: mysql-url(db)", "mysql://db/app", ""}, {"X: redis-url", "rediss://cache:6380", ""}, {"X: amqp-url", "amqp://mq", ""},
		{"X: email", "a@b.co", ""}, {"X: email", "Bob <a@b.co>", "not an email address"},
		{"X: email", "<a@b.co>", "not an email address"}, {"X: email", "nope", "not an email address"},
		{"X: host", "db", ""}, {"X: host", "db-1.internal", ""}, {"X: host", "10.0.0.1", ""}, {"X: host", "::1", ""},
		{"X: host", "-db", "not a hostname or IP address"}, {"X: host", "db_1", "not a hostname or IP address"},
		{"X: host", "a..b", "not a hostname or IP address"}, {"X: host", strings.Repeat("a", 64), "not a hostname or IP address"},
		{"X: ip", "10.0.0.1", ""}, {"X: ip", "::1", ""}, {"X: ip", "10.0.0.256", "not an IP address"},
		{"X: ip(version=4)", "::1", "not an IPv4 address"}, {"X: ip(version=6)", "1.2.3.4", "not an IPv6 address"},
		{"X: duration", "30s", ""}, {"X: duration", "1h30m", ""}, {"X: duration", "-5m", ""},
		{"X: duration", "30", "not a duration (unit required, e.g. 30s)"},
		{"X: duration", "0", "not a duration (unit required, e.g. 30s)"},
		{"X: duration", "-0", "not a duration (unit required, e.g. 30s)"},
		{"X: duration", "+0", "not a duration (unit required, e.g. 30s)"},
		{"X: duration", "0s", ""},
		{"X: duration(min=1s, max=1m)", "2m", "out of range 1s..1m0s"},
		{"X: uuid", "123e4567-e89b-12d3-a456-426614174000", ""}, {"X: uuid", "123E4567-E89B-12D3-A456-426614174000", ""},
		{"X: uuid", "123e4567e89b12d3a456426614174000", "not a UUID"},
		{"X: uuid(version=4)", "123e4567-e89b-12d3-a456-426614174000", "not a version 4 UUID"},
		{"X: json", `{"a":1}`, ""}, {"X: json", "[1]", ""}, {"X: json", "{a:1}", "not valid JSON"},
		{"X: list", "a,b", ""}, {"X: list", "a,,b", "element #2: empty"},
		{"X: list(of=port)", "80,99999", "element #2: out of range 1..65535"},
		{"X: list(of=port, sep=';')", "80;443", ""}, {"X: list(min=2)", "a", "element count out of range 2.."},
		{"X: list(of=port(min=1024))", "2000,80", "element #2: out of range 1024..65535"},
	}
	for _, tt := range tests {
		if got := mustRule(t, tt.rule).Validate(tt.v); got != tt.want {
			t.Errorf("%s / %q: got %q, want %q", tt.rule, tt.v, got, tt.want)
		}
	}
}

func TestValidatePath(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "f")
	os.WriteFile(file, nil, 0o600)
	tests := []struct{ rule, v, want string }{
		{"X: path", "does/not/matter", ""},
		{"X: path(exists)", filepath.Join(dir, "nope"), "does not exist"},
		{"X: path(kind=file)", dir, "not a file"},
		{"X: path(kind=dir)", file, "not a directory"},
		{"X: path(kind=file)", file, ""},
	}
	for _, tt := range tests {
		if got := mustRule(t, tt.rule).Validate(tt.v); got != tt.want {
			t.Errorf("%s / %q: got %q, want %q", tt.rule, tt.v, got, tt.want)
		}
	}
}

// Security: Go parser errors embed the input; messages must not.
func TestValidateNeverEchoesValue(t *testing.T) {
	const m = "S3CR3TMARKER"
	tests := []struct{ rule, v string }{
		{"X: int", m}, {"X: port", m}, {"X: number", m}, {"X: bool", m}, {"X: enum(a, b)", m},
		{"X: url", "://" + m}, {"X: url", "http://u:" + m + "@[bad"}, {"X: postgres-url", "mysql://u:" + m + "@h/d"},
		{"X: email", m}, {"X: host", m + "_"}, {"X: ip", m}, {"X: duration", m}, {"X: uuid", m},
		{"X: json", "{" + m}, {"X: list(of=port)", "1," + m}, {"X: string(min=99)", m},
		{"X: string(pattern='^x$')", m}, {"X: path(exists)", "/nonexistent/" + m},
	}
	for _, tt := range tests {
		got := mustRule(t, tt.rule).Validate(tt.v)
		if got == "" || strings.Contains(got, m) {
			t.Errorf("%s: message %q is empty or leaks the value", tt.rule, got)
		}
	}
}

func TestParseBool(t *testing.T) {
	for _, s := range []string{"true", "TRUE", "1", "yes", "On", "t", "T"} {
		if v, ok := ParseBool(s); !v || !ok { t.Errorf("%q", s) }
	}
	for _, s := range []string{"false", "0", "no", "OFF", "f"} {
		if v, ok := ParseBool(s); v || !ok { t.Errorf("%q", s) }
	}
	for _, s := range []string{"", "y", "2", " true"} {
		if _, ok := ParseBool(s); ok { t.Errorf("%q accepted", s) }
	}
}
```

- [ ] **Step 3: Run the tests to verify they fail**

Run: `go test ./internal/schema/`
Expected: FAIL (`undefined: Build`).

- [ ] **Step 4: Implement `Build` in `rule.go` and `Validate`/`ParseBool` in `validate.go`**

One table (`types`) drives the allowed options and preset defaults. `Validate` switches on `r.Type`. The url-family types share one code path, and list elements call `r.Of.Validate`. Duration values and `min`/`max` bounds go through one unexported `parseDuration(s string) (time.Duration, bool)` that rejects a unitless string (`0`, `-0`, `+0`, `30`) before calling `time.ParseDuration`.

- [ ] **Step 5: Run the tests to verify they pass**

Run: `go test ./internal/schema/`
Expected: PASS

- [ ] **Step 6: Commit**

```bash
git add internal/schema/rule.go internal/schema/validate.go internal/schema/rule_test.go internal/schema/validate_test.go
git commit -m "feat: rule model, option interpretation and type validators" -m "Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>"
```

---

### Task 3: Schema file loader, inline rule set, merge

Spec §5.2, §4 (inline replaces file rule), §5.1 duplicates.

**Files:**
- Create: `internal/schema/file.go`
- Test: `internal/schema/file_test.go`
- Modify: `go.mod` (`go get go.yaml.in/yaml/v3`)
- Create: `go.sum` (written by `go get`)

**Interfaces:**
- Consumes: `ParseRule`, `ParseExpr`, `Build`, `Expr`, `Arg`, `Rule` (Tasks 1–2).
- Produces:
```go
func LoadFile(path string) ([]*Rule, error)      // file order preserved
func Inline(args []string) ([]*Rule, error)      // ParseRule+Build each; duplicate names → error
func Merge(file, inline []*Rule) []*Rule         // file order; an inline rule replaces the same-named file rule; other inline rules appended in order
```

**Loader rules:**
- `yaml.Unmarshal` into a `yaml.Node`. An empty document gives zero rules. The top level must be a mapping. Reject YAML anchors and aliases anywhere in the document, `$` keys included (a node with `Anchor != ""` or `Kind == yaml.AliasNode`): `<path>:<line>: YAML anchors and aliases are not supported` **[plan call]**. This also rules out alias cycles. Decoding into a `yaml.Node` does **not** reject duplicate keys, so check for them yourself at every mapping level.
- Keys starting with `$` are skipped. Every other key must match `^[A-Za-z_][A-Za-z0-9_]*\??$` (reuse Task 1's `validName` for the name part). The same var twice after stripping `?` is an error.
- A scalar value goes through `ParseExpr` then `Build`. A null or empty value is an error (`empty rule`). A sequence value is an error: `NAME: rule must be a string or object`. A mapping value is the object form, converted to an `Expr`:
  - `type`: required **[plan call]**, scalar → `Expr.Type`.
  - `required` (top level only): `true` or `false`. `false` → optional. `?` together with `required: true` → error. `required: true` together with `default` → error.
  - `values`: a sequence of scalars → positional args with `Quoted: true`, so a member named `ci` stays a member.
  - `schemes`: a scalar, or a sequence of scalars joined with `|`.
  - `of`: a scalar → `Arg{Key: "of", Value: v, Quoted: true}`. A mapping → convert recursively into `Sub` (a nested `required` reaches `Build` and fails there as an unknown option).
  - Any other key: a scalar → `Arg{Key: k, Value: node.Value, Quoted: true}`. Non-scalar → error.
- Every error except a read error starts with `<path>:<line>: `, using the node's line. Var-specific errors continue with `NAME: <message>`. Messages from ParseExpr get the `NAME: ` prefix, and Build errors already start with it. A read error is `cannot read schema: <os error>`.

- [ ] **Step 1: Add the dependency**

Run: `go get go.yaml.in/yaml/v3@latest`

- [ ] **Step 2: Write the failing tests**

```go
func writeSchema(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "env.schema.yaml")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil { t.Fatal(err) }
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
	if err != nil { t.Fatal(err) }
	var names []string
	for _, r := range rules { names = append(names, r.Name) }
	if !reflect.DeepEqual(names, []string{"PORT", "LOG_LEVEL", "DATABASE_URL", "API_KEY", "CACHE_KEY_PREFIX"}) { t.Fatal(names) }
	if *rules[0].Min != 1024 || !rules[1].Optional || !rules[1].CI || len(rules[1].Values) != 3 { t.Error("PORT/LOG_LEVEL") }
	// bare unquoted ci is the ci flag, so the members are debug, info, warn
	k := rules[3]
	if k.Type != "string" || *k.Min != 32 || k.Pattern.String() != "^sk_" || k.Desc != "Stripe secret key" { t.Errorf("API_KEY %+v", k) }
	if s := rules[4].Secret; s == nil || *s { t.Error("CACHE_KEY_PREFIX secret=false") }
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
	if err != nil { t.Fatal(err) }
	by := map[string]*Rule{}
	for _, r := range rules { by[r.Name] = r }
	if !by["DB"].Optional || !by["DB"].DB { t.Error("DB") }
	if !reflect.DeepEqual(by["ENV"].Values, []string{"ci", "prod"}) || by["ENV"].CI { t.Error("ENV: quoted ci must stay a member") }
	if !reflect.DeepEqual(by["U1"].Schemes, by["U2"].Schemes) || len(by["U1"].Schemes) != 2 { t.Error("schemes forms") }
	if *by["L1"].Of.Min != 1024 || *by["L2"].Of.Min != 1024 { t.Error("of forms") }
	if !by["OPT"].Optional || by["REQ"].Optional { t.Error("required") }
	if len(rules) != 9 { t.Errorf("got %d rules, $ keys must be skipped", len(rules)) }
}

func TestLoadFileErrors(t *testing.T) {
	tests := []struct{ body, want string }{
		{"TOKEN: string\nTOKEN?: string\n", "TOKEN"},
		{"PORT: port\nPORT: int\n", "PORT"},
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
		{"- PORT\n", "mapping"},
		{"X: port(\n", "X"},
	}
	for _, tt := range tests {
		p := writeSchema(t, tt.body)
		_, err := LoadFile(p)
		if err == nil || !strings.Contains(err.Error(), p+":") || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%q: err = %v; want path:line and %q", tt.body, err, tt.want)
		}
	}
	if _, err := LoadFile(filepath.Join(t.TempDir(), "missing.yaml")); err == nil { t.Error("missing file") }
}

func TestLoadFileEmpty(t *testing.T) {
	rules, err := LoadFile(writeSchema(t, "# nothing\n"))
	if err != nil || len(rules) != 0 { t.Fatalf("%v %v", rules, err) }
}

func TestInlineAndMerge(t *testing.T) {
	if _, err := Inline([]string{"TOKEN: string", "TOKEN?: int"}); err == nil || !strings.Contains(err.Error(), "TOKEN") {
		t.Errorf("duplicate inline: %v", err)
	}
	file, _ := LoadFile(writeSchema(t, "A: string\nPORT: port\nB: int\n"))
	inline, err := Inline([]string{"C: bool", "PORT: port(min=1024)"})
	if err != nil { t.Fatal(err) }
	got := Merge(file, inline)
	var names []string
	for _, r := range got { names = append(names, r.Name) }
	if !reflect.DeepEqual(names, []string{"A", "PORT", "B", "C"}) || *got[1].Min != 1024 { t.Errorf("%v", names) }
}
```

- [ ] **Step 3: Run the tests to verify they fail**

Run: `go test ./internal/schema/`
Expected: FAIL (`undefined: LoadFile`).

- [ ] **Step 4: Implement `LoadFile`, `Inline` and `Merge` in `file.go`**

- [ ] **Step 5: Run the tests to verify they pass**

Run: `go test ./internal/schema/ && go mod tidy && go list -m all`
Expected: PASS, and `go list -m all` includes `go.yaml.in/yaml/v3`. No `git diff` check: Step 1's `go get` legitimately changed `go.mod` after Task 1 staged it.

- [ ] **Step 6: Commit**

```bash
git add go.mod go.sum internal/schema/file.go internal/schema/file_test.go
git commit -m "feat: schema file loader and inline rule merge" -m "Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>"
```

---

### Task 4: `.env` parser

Spec §10. Independent of Tasks 1–3.

**Files:**
- Create: `internal/dotenv/dotenv.go`
- Test: `internal/dotenv/dotenv_test.go`

**Interfaces:**
- Consumes: nothing.
- Produces:
```go
package dotenv

type Entry struct {
	Key, Value string
	Line       int // line where the key starts (1-based)
}

type Finding struct {
	Key  string
	Line int
	Kind string // "duplicate" or "bad-key"
}

type ParseError struct {
	Line int
	Msg  string // never contains file content
}

func (e *ParseError) Error() string // "line N: Msg"

// Parse returns every valid-key entry in file order (duplicates included; callers let the last win),
// plus findings. A parse error is returned as *ParseError.
func Parse(data []byte) ([]Entry, []Finding, error)
```

**Rules:**
- Before parsing, strip a leading UTF-8 BOM and convert `\r\n` to `\n` **[plan call]**.
- Blank lines and full-line `#` comments (after leading whitespace) are skipped. Optional `export ` prefix (`export` followed by whitespace). Split at the first `=`, and trim whitespace around the key and around the `=`.
- A key that doesn't match `[A-Za-z_][A-Za-z0-9_]*` (including an empty key) gives a `bad-key` finding and no entry. When a valid key occurs more than once, every occurrence gets a `duplicate` finding, in line order.
- Unquoted value: in the raw text after `=`, a `#` preceded by a space or tab starts a comment. Then trim whitespace and expand. Single-quoted: literal up to the next `'`, may span lines. Double-quoted: may span lines; escapes `\n \r \t \" \\ \$`; expand. After a closing quote, only whitespace, or whitespace followed by `#…`, may follow.
- Expansion (unquoted and double-quoted): `$NAME` takes the longest `[A-Za-z_][A-Za-z0-9_]*` run. `$` followed by anything else is literal (`a$`, `$1`, `$-`, `$(…)`); backticks are literal. `${NAME}`, `${NAME:-def}` (def when unset or empty), `${NAME-def}` (def when unset). The default is literal text up to the first `}` with no escape processing **[plan call]**. A `$` followed by a name char or `{` inside the default is an error. Lookups use only earlier entries in this file (the latest value wins). Undefined expands to `""`.
- ParseError messages (exact): `missing "="`, `unterminated single quote`, `unterminated double quote`, `unterminated "${"`, `unknown escape sequence`, `unexpected characters after closing quote`, `unsupported expansion form`, `nested expansion in default`, `invalid variable name in expansion`.

- [ ] **Step 1: Write the failing tests**

```go
func TestParse(t *testing.T) {
	t.Setenv("ENVBOUNCER_TEST_HOST", "leak")
	tests := []struct {
		in   string
		want []Entry
	}{
		{"A=1\nB = 2\n  export C=3\n", []Entry{{"A", "1", 1}, {"B", "2", 2}, {"C", "3", 3}}},
		{"# c\n\nA=x # comment\n", []Entry{{"A", "x", 3}}},
		{"A=x#y", []Entry{{"A", "x#y", 1}}},
		{"PASS=abc#123\nURL=http://h/#f", []Entry{{"PASS", "abc#123", 1}, {"URL", "http://h/#f", 2}}},
		{"TOKEN=YWJj==", []Entry{{"TOKEN", "YWJj==", 1}}},
		{"A= #x", []Entry{{"A", "", 1}}},
		{"A=  spaced value  ", []Entry{{"A", "spaced value", 1}}},
		{`A='lit $B \n'`, []Entry{{"A", `lit $B \n`, 1}}},
		{"A='multi\nline'\nB=2", []Entry{{"A", "multi\nline", 1}, {"B", "2", 3}}},
		{`A="x\ty\n\"\\\$"`, []Entry{{"A", "x\ty\n\"\\$", 1}}},
		{"A=\"multi\nline\"", []Entry{{"A", "multi\nline", 1}}},
		{"A=\"q\"  # c", []Entry{{"A", "q", 1}}},
		{"B=hi\nA=${B}-$B-${B:-d}-${C:-d}-${C-d}", []Entry{{"B", "hi", 1}, {"A", "hi-hi-hi-d-d", 2}}},
		{"E=\nA=${E:-d}|${E-d}", []Entry{{"E", "", 1}, {"A", "d|", 2}}},
		{"B=x\nA=\"${B}y\"", []Entry{{"B", "x", 1}, {"A", "xy", 2}}},
		{"B=x\nA=$B_C", []Entry{{"B", "x", 1}, {"A", "", 2}}},
		{"A=${ENVBOUNCER_TEST_HOST}", []Entry{{"A", "", 1}}},
		{"A=$(whoami) `id`", []Entry{{"A", "$(whoami) `id`", 1}}},
		{"A=a$ $1 $-", []Entry{{"A", "a$ $1 $-", 1}}},
		{"A=${A:-price$}", []Entry{{"A", "price$", 1}}},
		{`A=ab"c`, []Entry{{"A", `ab"c`, 1}}},
		{"A=1\r\nB=\"x\r\ny\"\r\n", []Entry{{"A", "1", 1}, {"B", "x\ny", 2}}},
		{"\ufeffA=1", []Entry{{"A", "1", 1}}},
		{"A=x\nA=y", []Entry{{"A", "x", 1}, {"A", "y", 2}}},
	}
	for _, tt := range tests {
		got, _, err := Parse([]byte(tt.in))
		if err != nil || !reflect.DeepEqual(got, tt.want) {
			t.Errorf("Parse(%q) = %+v, %v; want %+v", tt.in, got, err, tt.want)
		}
	}
}

func TestParseFindings(t *testing.T) {
	_, f, err := Parse([]byte("A=x\n1A=x\nA B=y\n=z\nA=y\nB=1\nA=z\n"))
	want := []Finding{{"1A", 2, "bad-key"}, {"A B", 3, "bad-key"}, {"", 4, "bad-key"},
		{"A", 1, "duplicate"}, {"A", 5, "duplicate"}, {"A", 7, "duplicate"}}
	sort.Slice(f, func(i, j int) bool { return f[i].Kind < f[j].Kind || f[i].Kind == f[j].Kind && f[i].Line < f[j].Line })
	if err != nil || !reflect.DeepEqual(f, want) { t.Errorf("%+v %v", f, err) }
}

func TestParseErrors(t *testing.T) {
	tests := []struct {
		in   string
		line int
		msg  string
	}{
		{"A=1\nNOEQ", 2, `missing "="`}, {"export FOO", 1, `missing "="`},
		{"A='abc", 1, "unterminated single quote"}, {"A=1\nB=\"abc\n", 2, "unterminated double quote"},
		{"A=${B", 1, `unterminated "${"`}, {`A="\d"`, 1, "unknown escape sequence"},
		{`A="abc"junk`, 1, "unexpected characters after closing quote"},
		{"A='abc'#x", 1, "unexpected characters after closing quote"},
		{"A=${B:?err}", 1, "unsupported expansion form"}, {"A=${B:+x}", 1, "unsupported expansion form"},
		{"A=${B?}", 1, "unsupported expansion form"},
		{"A=${A:-${B}}", 1, "nested expansion in default"}, {"A=${A:-$B}", 1, "nested expansion in default"},
		{"A=${}", 1, "invalid variable name in expansion"}, {"A=${1B}", 1, "invalid variable name in expansion"},
	}
	for _, tt := range tests {
		_, _, err := Parse([]byte(tt.in))
		var pe *ParseError
		if !errors.As(err, &pe) || pe.Line != tt.line || pe.Msg != tt.msg {
			t.Errorf("Parse(%q) err = %v; want line %d %q", tt.in, err, tt.line, tt.msg)
		}
	}
}

func TestParseErrorsNoContent(t *testing.T) {
	const m = "S3CR3TMARKER"
	for _, in := range []string{m, "A='" + m, `A="` + m, "A=${" + m, `A="\d` + m + `"`, `A="x"` + m, "A=${" + m + ":?x}", "A=${X:-${" + m + "}}"} {
		_, _, err := Parse([]byte(in))
		if err == nil || strings.Contains(err.Error(), m) { t.Errorf("%q: %v", in, err) }
	}
}
```

- [ ] **Step 2: Run the tests to verify they fail**

Run: `go test ./internal/dotenv/`
Expected: FAIL (`undefined: Parse`).

- [ ] **Step 3: Implement `Parse` in `dotenv.go`**

Scan the whole input with an index, so quoted values can span lines. Track the line number as you go.

- [ ] **Step 4: Run the tests to verify they pass**

Run: `go test ./internal/dotenv/`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add internal/dotenv/
git commit -m "feat: dotenv parser with compose semantics and findings" -m "Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>"
```

---

### Task 5: Problems, secret detection, redaction, text/JSON reporters

Spec §7, §12.

**Files:**
- Create: `internal/check/report.go`
- Test: `internal/check/report_test.go`

**Interfaces:**
- Consumes: `schema.Rule`, `schema.Inline` (in tests).
- Produces:
```go
package check

const (
	KindMissing        = "missing"
	KindInvalid        = "invalid"
	KindDuplicate      = "duplicate"
	KindBadKey         = "bad-key"
	KindFileConflict   = "file-conflict"
	KindFileUnreadable = "file-unreadable"
)

type Problem struct {
	Var     string  `json:"var"`
	Type    string  `json:"type,omitempty"`
	Kind    string  `json:"kind"`
	Message string  `json:"message"`
	Default *string `json:"default,omitempty"` // invalid problems of non-secret vars that have a default
	Source  string  `json:"source,omitempty"`
	Line    int     `json:"line,omitempty"`
}

type Report struct {
	OK       bool      `json:"ok"`
	WarnOnly bool      `json:"warnOnly"`
	Checked  int       `json:"checked"`
	Problems []Problem `json:"problems"` // written as [] when empty
}

func IsSecret(r *schema.Rule) bool
// Describe builds the message for an invalid value: value rendering + " " + msg, or a hidden marker.
func Describe(r *schema.Rule, secret bool, value, msg string) string
func WriteText(w io.Writer, rep Report, schemaPath string, color bool)
func WriteJSON(w io.Writer, rep Report) error
```

**Rules:**
- `IsSecret`: if `r.Secret != nil`, use it; otherwise check whether any `_`-separated word of `r.Name`, lowercased, is in the secret word list. A list is secret if that result is true **or** `r.Of.Secret` is explicitly true.
- `Describe`, in this order:
  1. secret → `value hidden (secret): ` + msg.
  2. `list` → msg only (list values are never printed).
  3. `u, err := url.Parse(value)`. On error, if `r.Type` is a URL-family type (`url postgres-url mysql-url redis-url amqp-url`) **or** `strings.Contains(value, "://")` → `value hidden (unparseable URL)`. This is spec §7: a URL that won't parse can't be masked, so it's hidden whole. Example: `DB: postgres-url` = `//u:hunter2@h:bad/db` is hidden. Any other parse error shows the value as usual.
  4. If it parsed and `u.User` has a password, the shown value is `strings.Replace(u.Redacted(), ":xxxxx@", ":****@", 1)`. This applies to any type.
  5. Return `quote(shown) + " " + msg`. `quote` keeps the first 60 runes, applies `strconv.Quote`, and appends `…` if anything was cut.
- Both writers sort a copy of `Problems` by group (missing; then invalid, file-conflict, file-unreadable; then duplicate, bad-key), then by `Var`, then by `Line`.
- `WriteText` with no problems prints `envbouncer: ok (N vars checked)`, or `1 var checked`. With problems:
  - Header: `envbouncer: N problems`, or `1 problem`, plus ` (` parts joined by `; ` `)`. The parts are `schema: PATH` when schemaPath is not empty, and `warn-only, continuing` when WarnOnly is set **[plan call]**.
  - Then a blank line, then each non-empty group: a header line (`missing`, `invalid`, `env file`) followed by rows `fmt.Fprintf(w, "  %-*s  %-*s  %s\n", nameW, name, typeW, typ, msg)`. The widths are maxima over the whole report.
  - For env-file kinds, the type column is `Source:Line`. For `bad-key`, the name column is `strconv.Quote(Var)`.
  - When color is set, wrap each group header in `\x1b[1m…\x1b[0m`.
- `WriteJSON` uses `json.NewEncoder(w)` with `SetEscapeHTML(false)` and `Encode` (trailing newline).

- [ ] **Step 1: Write the failing tests**

```go
func rule(t *testing.T, s string) *schema.Rule {
	t.Helper()
	rs, err := schema.Inline([]string{s})
	if err != nil { t.Fatal(err) }
	return rs[0]
}

func TestIsSecret(t *testing.T) {
	tests := []struct {
		rule string
		want bool
	}{
		{"DB_PASSWORD: string", true}, {"GITHUB_TOKEN: string", true}, {"STRIPE_API_KEY: string", true},
		{"APIKEY: string", true}, {"db_pass: string", true}, {"AUTH: string", true}, {"JWT_SALT: string", true},
		{"PASSENGER_COUNT: int", false}, {"MONKEY: string", false}, {"KEYBOARD_LAYOUT: string", false}, {"TOKENIZER: string", false},
		{"GITHUB_TOKEN: string(secret=false)", false}, {"PORT: port(secret)", true},
		{"HOSTS: list(of=string(secret))", true}, {"AUTH_HOSTS: list", true}, {"HOSTS: list", false}, {"TOKENS: list", false},
	}
	for _, tt := range tests {
		if got := IsSecret(rule(t, tt.rule)); got != tt.want { t.Errorf("%s: %v", tt.rule, got) }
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
		{"X: string", false, long, "m", `"` + strings.Repeat("é", 60) + `"… m`},
		{"X: string", false, "a\x1bb\n", "m", `"a\x1bb\n" m`},
		{"DB: postgres-url", false, "postgres://app:hunter2@db:5432/app", "m", `"postgres://app:****@db:5432/app" m`},
		{"DB: redis-url", false, "redis://:hunter2@cache", "m", `"redis://:****@cache" m`},
		{"DB: postgres-url", false, "postgres://app:hunter2@db:bad/app", "unparseable URL", "value hidden (unparseable URL)"},
		{"DB: postgres-url", false, "//u:hunter2@h:bad/db", "unparseable URL", "value hidden (unparseable URL)"},
		{"DSN: string(min=99)", false, "postgres://u:hunter2@h/db", "m", `"postgres://u:****@h/db" m`},
		{"DSN: string(min=99)", false, "postgres://u:hunter2@h:bad/db", "m", "value hidden (unparseable URL)"},
		{"P: list(of=port)", false, "80,99999", "element #2: out of range 1..65535", "element #2: out of range 1..65535"},
		{"P: list(of=port)", true, "80,99999", "element #2: x", "value hidden (secret): element #2: x"},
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
	if b.String() != want { t.Errorf("got\n%s\nwant\n%s", b.String(), want) }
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
  X       string  both X and X_FILE set
env file
  "1BAD"  .env:2  invalid key name
  PORT    .env:1  duplicate key
  PORT    .env:3  duplicate key
`
	if b.String() != want { t.Errorf("got\n%s\nwant\n%s", b.String(), want) }
}

func TestWriteTextSmall(t *testing.T) {
	var b strings.Builder
	WriteText(&b, Report{OK: true, Checked: 1, Problems: []Problem{}}, "x.yaml", false)
	if b.String() != "envbouncer: ok (1 var checked)\n" { t.Error(b.String()) }
	b.Reset()
	WriteText(&b, Report{OK: true, Checked: 12}, "", false)
	if b.String() != "envbouncer: ok (12 vars checked)\n" { t.Error(b.String()) }
	b.Reset()
	WriteText(&b, Report{Checked: 1, Problems: []Problem{{Var: "A", Type: "int", Kind: KindMissing, Message: "not set"}}}, "", true)
	if !strings.HasPrefix(b.String(), "envbouncer: 1 problem\n") || !strings.Contains(b.String(), "\x1b[1mmissing\x1b[0m") { t.Error(b.String()) }
}

func TestWriteJSON(t *testing.T) {
	var b strings.Builder
	WriteJSON(&b, Report{Checked: 12, Problems: []Problem{
		{Var: "FOO", Kind: KindDuplicate, Message: "duplicate key", Source: ".env", Line: 7},
		{Var: "PORT", Type: "port", Kind: KindInvalid, Message: `"80800" out of range 1..65535 — <a&b>`},
	}})
	want := `{"ok":false,"warnOnly":false,"checked":12,"problems":[{"var":"PORT","type":"port","kind":"invalid","message":"\"80800\" out of range 1..65535 — <a&b>"},{"var":"FOO","kind":"duplicate","message":"duplicate key","source":".env","line":7}]}` + "\n"
	if b.String() != want { t.Errorf("got %s", b.String()) }
	b.Reset()
	WriteJSON(&b, Report{OK: true, Checked: 2})
	if b.String() != `{"ok":true,"warnOnly":false,"checked":2,"problems":[]}`+"\n" { t.Errorf("got %s", b.String()) }
	b.Reset()
	five := "5"
	WriteJSON(&b, Report{Checked: 1, Problems: []Problem{{Var: "N", Type: "int", Kind: KindInvalid, Message: `"x" not an integer (default: 5)`, Default: &five}}})
	want = `{"ok":false,"warnOnly":false,"checked":1,"problems":[{"var":"N","type":"int","kind":"invalid","message":"\"x\" not an integer (default: 5)","default":"5"}]}` + "\n"
	if b.String() != want {
		t.Errorf("got %s", b.String())
	}
}
```

- [ ] **Step 2: Run the tests to verify they fail**

Run: `go test ./internal/check/`
Expected: FAIL (`undefined: IsSecret`).

- [ ] **Step 3: Implement everything in `report.go`**

- [ ] **Step 4: Run the tests to verify they pass**

Run: `go test ./internal/check/`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add internal/check/report.go internal/check/report_test.go
git commit -m "feat: problem model, secret redaction and reporters" -m "Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>"
```

---

### Task 6: Validation run, `*_FILE` resolution, normalization

Spec §6.1 (missing vs empty), §8, §9.

**Files:**
- Create: `internal/check/run.go`
- Test: `internal/check/run_test.go`

**Interfaces:**
- Consumes: `schema.Rule`, `(*schema.Rule).Validate`, `schema.ParseBool`, `schema.Inline` (tests); `Problem`, `Kind*`, `IsSecret`, `Describe` (Task 5).
- Produces:
```go
type Options struct{ ResolveFiles, Normalize bool }

type Result struct {
	Problems []Problem         // in rule order, never nil
	Checked  int               // len(rules)
	Set      map[string]string // never nil: child-env vars to set (resolved file content, normalized values)
	Unset    []string          // child-env vars to remove (X_FILE after a successful resolution), rule order
}

func Run(rules []*schema.Rule, env map[string]string, opt Options) Result
```

**Algorithm for each rule `r` (`X = r.Name`):**
1. `v, present := env[X]`, `fromFile := false`.
2. Resolution happens only if `opt.ResolveFiles && !r.NoFile`, no rule is named `X_FILE`, and `env[X+"_FILE"] != ""`:
   - `v != ""` → `file-conflict` `both X and X_FILE set` (with the real names), then go to the next rule.
   - Read at most 1 MiB + 1 byte (`io.LimitReader`). Open/read error → `file-unreadable` `cannot read X_FILE "<path>"` (`%q`). More than 1 MiB → `file-unreadable` `X_FILE "<path>" is larger than 1 MiB`. Strip one trailing `\r\n` or `\n`. Content contains a NUL byte → `file-unreadable` `file contains NUL byte`. On any of these errors, go to the next rule.
   - On success: `v, present, fromFile = content, true, true`, set `Set[X] = content`, and append `X_FILE` to `Unset`.
3. If `!present`, required vars get `missing` `not set`. If `v == "" && !r.AllowEmpty`, required vars get `missing` `empty` **[plan call]**. Optional vars produce no problem in either case. If `v == "" && r.AllowEmpty`, the var is valid and type checks are skipped.
4. `msg := r.Validate(v)`. If it fails → `invalid` with `secret := fromFile || IsSecret(r)` and `Describe(r, secret, v, msg)`. Values read from a `*_FILE` are always hidden **[plan call]**. If `r.Default != nil && !secret`, append ` (default: ` + `*r.Default` + `)` to the message and set `Problem.Default = r.Default` (spec §6.1; this replaces the earlier "default never printed" call). Only `invalid` problems get this, never `missing`. A secret var shows no default, in text or JSON.
5. If `opt.Normalize` and the value is valid: for `bool` without strict, use `"true"`/`"false"` (`ParseBool`); for `enum` with CI, use the member as spelled in the schema. If the result differs from `env[X]`, or `fromFile` is set, store it in `Set[X]`.
- Every problem has `Var: X`, `Type: r.Type`. When `r.Desc != ""`, append ` — ` + `r.Desc` to its message (after any default suffix).

- [ ] **Step 1: Write the failing tests**

```go
func rules(t *testing.T, s ...string) []*schema.Rule {
	t.Helper()
	rs, err := schema.Inline(s)
	if err != nil { t.Fatal(err) }
	return rs
}

func TestRunMissingEmpty(t *testing.T) {
	five := "5"
	res := Run(rules(t, "U: string", "E: string", "OU?: string", "OE?: string(default=x)",
		"AE: string(allowEmpty)", "AU: string(allowEmpty)", "P: port", "K: string(min=32, desc='Stripe key')", "API_KEY: string(min=32)",
		"D: int(default=5)", "S_TOKEN: string(min=9, default=abc)"),
		map[string]string{"E": "", "P": " 8080", "K": "short", "AE": "", "API_KEY": "sk_S3CR3T", "D": "x", "S_TOKEN": "short"}, Options{})
	want := []Problem{
		{Var: "U", Type: "string", Kind: KindMissing, Message: "not set"},
		{Var: "E", Type: "string", Kind: KindMissing, Message: "empty"},
		{Var: "AU", Type: "string", Kind: KindMissing, Message: "not set"},
		{Var: "P", Type: "port", Kind: KindInvalid, Message: `" 8080" not an integer`},
		{Var: "K", Type: "string", Kind: KindInvalid, Message: `"short" shorter than 32 characters — Stripe key`},
		{Var: "API_KEY", Type: "string", Kind: KindInvalid, Message: "value hidden (secret): shorter than 32 characters"},
		{Var: "D", Type: "int", Kind: KindInvalid, Message: `"x" not an integer (default: 5)`, Default: &five},
		{Var: "S_TOKEN", Type: "string", Kind: KindInvalid, Message: "value hidden (secret): shorter than 9 characters"},
	}
	if !reflect.DeepEqual(res.Problems, want) || res.Checked != 11 || len(res.Set) != 0 {
		t.Errorf("got %+v", res)
	}
}

func TestRunResolveFiles(t *testing.T) {
	dir := t.TempDir()
	w := func(name, body string) string { p := filepath.Join(dir, name); os.WriteFile(p, []byte(body), 0o600); return p }
	pw, crlf, two := w("pw", "s3cret\n"), w("crlf", "a\r\n"), w("two", "a\n\n")
	nul, big := w("nul", "ab\x00S3CR3T"), w("big", strings.Repeat("a", 1<<20+1))
	short := w("short", "S3CR3TSHORT\n")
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
			[]Problem{{Var: "X", Type: "string", Kind: KindFileUnreadable, Message: `cannot read X_FILE "` + dir + `/nope"`}}, map[string]string{}, nil},
		{"nul", []string{"X: string"}, map[string]string{"X_FILE": nul}, Options{ResolveFiles: true},
			[]Problem{{Var: "X", Type: "string", Kind: KindFileUnreadable, Message: "file contains NUL byte"}}, map[string]string{}, nil},
		{"too big", []string{"X: string"}, map[string]string{"X_FILE": big}, Options{ResolveFiles: true},
			[]Problem{{Var: "X", Type: "string", Kind: KindFileUnreadable, Message: `X_FILE "` + big + `" is larger than 1 MiB`}}, map[string]string{}, nil},
		{"X_FILE in schema", []string{"X?: string", "X_FILE: string"}, map[string]string{"X_FILE": pw}, Options{ResolveFiles: true},
			[]Problem{}, map[string]string{}, nil},
		{"file=false", []string{"X?: string(file=false)"}, map[string]string{"X_FILE": pw}, Options{ResolveFiles: true},
			[]Problem{}, map[string]string{}, nil},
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
	if !reflect.DeepEqual(res.Set, map[string]string{"B": "true", "E": "info"}) { t.Errorf("got %v", res.Set) }
	if res := Run(rs, env, Options{}); len(res.Set) != 0 { t.Errorf("no normalize: %v", res.Set) }
}
```

- [ ] **Step 2: Run the tests to verify they fail**

Run: `go test ./internal/check/`
Expected: FAIL (`undefined: Run`).

- [ ] **Step 3: Implement `Run` in `run.go`**

- [ ] **Step 4: Run the tests to verify they pass**

Run: `go test ./internal/check/`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add internal/check/run.go internal/check/run_test.go
git commit -m "feat: validation run with *_FILE resolution and normalization" -m "Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>"
```

---

### Task 7: CLI `check` command (no exec yet)

Spec §4 (except `-- CMD`), §12 routing.

**Files:**
- Create: `cmd/envbouncer/main.go`
- Create: `cmd/envbouncer/tty_linux.go` (`//go:build linux`), `cmd/envbouncer/tty_darwin.go` (`//go:build darwin`), `cmd/envbouncer/tty_other.go` (`//go:build !linux && !darwin`)
- Test: `cmd/envbouncer/main_test.go`

**Interfaces:**
- Consumes: `schema.LoadFile`, `schema.Inline`, `schema.Merge`, `schema.ParseBool`; `dotenv.Parse`, `dotenv.ParseError`; `check.Run`, `check.Options`, `check.Result`, `check.Report`, `check.Problem`, `check.KindDuplicate`, `check.KindBadKey`, `check.WriteText`, `check.WriteJSON`.
- Produces (Tasks 8 and 9 build on these):
```go
var version = "dev" // set with -ldflags "-X main.version=…"

type options struct {
	schema, envFile, format       string
	resolveFiles, warnOnly, quiet bool
	rules                         []string
}

func main()                                                 // os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
func run(args []string, stdout, stderr io.Writer) int       // "check" → runCheck(args[1:]); "version" → "envbouncer <version>\n" on stdout, 0; else (including empty args, which must not index args[0]) runCheck(args)
func runCheck(args []string, stdout, stderr io.Writer) int
func parseCheck(args []string, stderr io.Writer) (options, error) // fs.SetOutput(io.Discard); for -h prints usage (fs.PrintDefaults) to stderr and returns flag.ErrHelp
func validate(o options, jsonOut, stderr io.Writer) (check.Result, int) // 0, 1 or 2
func envBool(name string) (bool, error)                     // unset or "" → false; else schema.ParseBool; invalid → error "NAME: not a boolean"
func isTerminal(f *os.File) bool                            // real TTY check; tty_linux.go / tty_darwin.go (ioctl), tty_other.go returns false
```

**Rules:**
- `parseCheck`: `flag.NewFlagSet("envbouncer", flag.ContinueOnError)`. Flags: `s` and `schema` (one var, default `os.Getenv("ENVBOUNCER_SCHEMA")`), `env-file`, `resolve-files` (default `envBool("ENVBOUNCER_RESOLVE_FILES")`), `warn-only` (default `envBool("ENVBOUNCER_WARN_ONLY")`), `format` (default `text`; must be `text` or `json`), `q` and `quiet`. Flag values override the env defaults, and `--warn-only=false` beats `ENVBOUNCER_WARN_ONLY=1`. Call `fs.SetOutput(io.Discard)` so the flag package prints nothing itself: every parse error stays a single line (`flag provided but not defined: -nope`). Only for `-h`, print usage with `fs.PrintDefaults()` to stderr and return `flag.ErrHelp`.
- **[plan call]** Flags and rules may be interleaved. Loop: `fs.Parse(rest)`, take `fs.Arg(0)` as a rule, continue with `fs.Args()[1:]`.
- `validate`:
  1. `inline, err := schema.Inline(o.rules)`.
  2. Schema path: `o.schema`. If it's empty and there are no inline rules, use the first of `env.schema.yaml`, `env.schema.yml`, `env.schema.json` that exists in the cwd. No path and no inline rules → `envbouncer: no schema: use -s FILE, ENVBOUNCER_SCHEMA, ./env.schema.yaml, or inline rules`, exit 2.
  3. `rules := schema.Merge(fileRules, inline)`. Any load or parse error → `envbouncer: <err>`, exit 2.
  4. Env source: with `--env-file`, read the file (error → exit 2) and `dotenv.Parse` it. A ParseError → `envbouncer: <file>:<line>: <msg>`, exit 2. The env map takes the last value of each key. Findings become problems: `Var: Key`, `Kind: Finding.Kind`, `Message` `duplicate key` or `invalid key name`, `Source: o.envFile`, `Line`. Without `--env-file`, use `os.Environ()` split at the first `=` (`strings.Cut`).
  5. `res := check.Run(rules, env, check.Options{ResolveFiles: o.resolveFiles})`. Problems = findings + `res.Problems`.
  6. `rep := check.Report{OK: len(problems) == 0, WarnOnly: o.warnOnly, Checked: res.Checked, Problems: problems}`.
  7. `-q` with no problems writes nothing, in either format (spec §4 "no output on success"; in exec mode this also keeps a JSON line out of the app's stderr). Otherwise json → `WriteJSON(jsonOut, rep)` (failures are always written), text → `WriteText(stderr, rep, schemaPath, color)`. `color` is true when stderr is an `*os.File`, `isTerminal(f)` is true and `NO_COLOR` is not present (`os.LookupEnv`). `isTerminal` is a real TTY check, not `ModeCharDevice` (`/dev/null` is a character device): `syscall.Syscall6(syscall.SYS_IOCTL, f.Fd(), syscall.TCGETS, uintptr(unsafe.Pointer(&syscall.Termios{})), 0, 0, 0)` in `tty_linux.go` (`TIOCGETA` in `tty_darwin.go`), true when the errno is 0; `tty_other.go` returns false. Stdlib only, no `x/term` **[plan call]**.
  8. Exit code: 1 if there are problems and not warn-only, else 0.
- `runCheck`: on `flag.ErrHelp` return 0. On any other parse error, print `envbouncer: <err>` and return 2. Otherwise `_, code := validate(o, stdout, stderr)`. Schema and usage errors are exit 2 even with `--warn-only`.

- [ ] **Step 1: Write the failing tests**

```go
// setup clears ENVBOUNCER_* (empty = unset) and moves into a fresh cwd.
func setup(t *testing.T) string {
	t.Helper()
	for _, k := range []string{"ENVBOUNCER_SCHEMA", "ENVBOUNCER_WARN_ONLY", "ENVBOUNCER_RESOLVE_FILES"} { t.Setenv(k, "") }
	dir := t.TempDir()
	t.Chdir(dir)
	return dir
}

func unset(t *testing.T, k string) { t.Setenv(k, ""); os.Unsetenv(k) }

func runT(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var o, e strings.Builder
	code := run(args, &o, &e)
	return code, o.String(), e.String()
}

func write(t *testing.T, name, body string) { t.Helper(); os.WriteFile(name, []byte(body), 0o600) }

func TestCheckOK(t *testing.T) {
	setup(t)
	t.Setenv("PORT", "8080")
	for _, args := range [][]string{{"PORT: port"}, {"check", "PORT: port"}} {
		if code, out, errs := runT(t, args...); code != 0 || out != "" || errs != "envbouncer: ok (1 var checked)\n" {
			t.Errorf("%v: %d %q %q", args, code, out, errs)
		}
	}
	if code, out, errs := runT(t, "-q", "PORT: port"); code != 0 || out != "" || errs != "" {
		t.Errorf("quiet: %d %q %q", code, out, errs)
	}
	code, out, errs := runT(t, "--format", "json", "PORT: port")
	if code != 0 || out != `{"ok":true,"warnOnly":false,"checked":1,"problems":[]}`+"\n" || errs != "" {
		t.Errorf("json: %d %q %q", code, out, errs)
	}
	if code, out, errs := runT(t, "--format", "json", "-q", "PORT: port"); code != 0 || out != "" || errs != "" {
		t.Errorf("json quiet: %d %q %q", code, out, errs)
	}
}

func TestCheckFailText(t *testing.T) {
	setup(t)
	t.Setenv("PORT", "banana")
	unset(t, "DATABASE_URL")
	code, out, errs := runT(t, "-q", "PORT: port", "DATABASE_URL: postgres-url")
	want := "envbouncer: 2 problems\n\nmissing\n  DATABASE_URL  postgres-url  not set\ninvalid\n  PORT          port          \"banana\" not an integer\n"
	if code != 1 || out != "" || errs != want { t.Errorf("%d %q\n%s", code, out, errs) }
}

func TestCheckFailJSON(t *testing.T) {
	setup(t)
	t.Setenv("PORT", "banana")
	code, out, errs := runT(t, "--format", "json", "-q", "PORT: port")
	want := `{"ok":false,"warnOnly":false,"checked":1,"problems":[{"var":"PORT","type":"port","kind":"invalid","message":"\"banana\" not an integer"}]}` + "\n"
	if code != 1 || out != want || errs != "" { t.Errorf("%d %q %q", code, out, errs) }
}

func TestCheckFlagsAfterRules(t *testing.T) {
	setup(t)
	t.Setenv("PORT", "8080")
	if code, _, errs := runT(t, "PORT: port", "-q"); code != 0 || errs != "" { t.Errorf("%d %q", code, errs) }
}

func TestCheckValueWithEquals(t *testing.T) {
	setup(t)
	t.Setenv("TOKEN_B64", "YWJj==")
	if code, _, errs := runT(t, `TOKEN_B64: string(pattern='^YWJj==$')`); code != 0 { t.Errorf("%d %s", code, errs) }
	t.Setenv("PASS_X", "abc#123")
	if code, _, errs := runT(t, `PASS_X: string(pattern='^abc#123$')`); code != 0 {
		t.Errorf("%d %s", code, errs)
	}
}

func TestCheckSchemaSources(t *testing.T) {
	dir := setup(t)
	t.Setenv("PORT", "80")
	write(t, "env.schema.json", `{"PORT": "port(min=1024)"}`)
	if code, _, errs := runT(t); code != 1 || !strings.Contains(errs, "(schema: env.schema.json)") { t.Errorf("json discovery: %d %s", code, errs) }
	write(t, "env.schema.yml", "PORT: port\n")
	if code, _, _ := runT(t); code != 0 { t.Error("yml beats json") }
	write(t, "env.schema.yaml", "PORT: port(min=1024)\n")
	if code, _, _ := runT(t); code != 1 { t.Error("yaml beats yml") }
	write(t, "other.yaml", "PORT: port\n")
	t.Setenv("ENVBOUNCER_SCHEMA", filepath.Join(dir, "other.yaml"))
	if code, _, _ := runT(t); code != 0 { t.Error("ENVBOUNCER_SCHEMA") }
	if code, _, _ := runT(t, "-s", "env.schema.yaml"); code != 1 { t.Error("-s beats env var") }
	if code, _, _ := runT(t, "--schema", "env.schema.yaml", "PORT: port"); code != 0 { t.Error("inline replaces file rule") }
}

func TestCheckInlineSkipsDiscovery(t *testing.T) {
	setup(t)
	t.Setenv("A", "x")
	write(t, "env.schema.yaml", "MISSING_VAR: string\n")
	if code, _, _ := runT(t, "A: string"); code != 0 { t.Error("inline rules must not trigger discovery") }
}

func TestCheckUsageErrors(t *testing.T) {
	setup(t)
	write(t, "bad.yaml", "PORT: nope\n")
	for _, args := range [][]string{
		{}, {"-s", "missing.yaml"}, {"-s", "bad.yaml"}, {"--warn-only", "-s", "bad.yaml"},
		{"--format", "xml", "A?: string"}, {"A: string", "A?: int"}, {"not a rule"}, {"--env-file", "missing.env", "A?: string"},
		{"--nope"},
	} {
		if code, out, _ := runT(t, args...); code != 2 || out != "" { t.Errorf("%v: %d %q", args, code, out) }
	}
	if code, _, errs := runT(t, "-h"); code != 0 || !strings.Contains(errs, "-warn-only") {
		t.Errorf("-h: %d %q", code, errs)
	}
	for _, tt := range []struct {
		args []string
		want string
	}{
		{[]string{"--nope"}, "envbouncer: flag provided but not defined: -nope\n"},
		{nil, "envbouncer: no schema: use -s FILE, ENVBOUNCER_SCHEMA, ./env.schema.yaml, or inline rules\n"},
	} {
		if code, _, errs := runT(t, tt.args...); code != 2 || errs != tt.want {
			t.Errorf("%v: %d %q", tt.args, code, errs)
		}
	}
	t.Setenv("ENVBOUNCER_WARN_ONLY", "banana")
	if code, _, _ := runT(t, "A?: string"); code != 2 { t.Error("bad bool env var") }
}

func TestCheckWarnOnly(t *testing.T) {
	setup(t)
	t.Setenv("PORT", "banana")
	if code, _, errs := runT(t, "--warn-only", "PORT: port"); code != 0 || !strings.HasPrefix(errs, "envbouncer: 1 problem (warn-only, continuing)\n") { t.Errorf("%d %s", code, errs) }
	t.Setenv("ENVBOUNCER_WARN_ONLY", "yes")
	if code, _, _ := runT(t, "PORT: port"); code != 0 { t.Error("env var") }
	if code, _, _ := runT(t, "--warn-only=false", "PORT: port"); code != 1 { t.Error("flag wins over env var") }
}

func TestCheckEnvFile(t *testing.T) {
	setup(t)
	t.Setenv("PORT", "8080")
	write(t, ".env", "PORT=banana\n")
	if code, _, _ := runT(t, "--env-file", ".env", "PORT: port"); code != 1 { t.Error("env file replaces process env") }
	write(t, ".env", "PORT=8080\n1BAD=x\nPORT=9090\n")
	code, _, errs := runT(t, "--env-file", ".env", "PORT: port")
	if code != 1 || !strings.Contains(errs, ".env:3  duplicate key") || !strings.Contains(errs, `"1BAD"`) { t.Errorf("%d %s", code, errs) }
	write(t, ".env", "OK=1\nA=\"S3CR3TMARKER\n")
	code, out, errs := runT(t, "--env-file", ".env", "A: string")
	if code != 2 || !strings.Contains(errs, ".env:2:") || strings.Contains(out+errs, "S3CR3TMARKER") { t.Errorf("%d %s", code, errs) }
}

func TestCheckEnvFileResolveRelative(t *testing.T) {
	setup(t)
	write(t, "pw", "longenoughsecret\n")
	write(t, ".env", "DB_PASSWORD_FILE=pw\n")
	if code, _, errs := runT(t, "--env-file", ".env", "--resolve-files", "DB_PASSWORD: string(min=8)"); code != 0 { t.Errorf("%d %s", code, errs) }
	t.Setenv("ENVBOUNCER_RESOLVE_FILES", "1")
	if code, _, _ := runT(t, "--env-file", ".env", "DB_PASSWORD: string(min=8)"); code != 0 { t.Error("ENVBOUNCER_RESOLVE_FILES") }
}

func TestCheckNeverLeaksSecrets(t *testing.T) {
	setup(t)
	const m = "S3CR3TMARKER"
	t.Setenv("API_KEY", m)
	t.Setenv("DB_URL", "postgres://u:"+m+"@db:bad/x")
	t.Setenv("HOSTS", "1,"+m)
	t.Setenv("MY_TOKEN", m)
	t.Setenv("DSN", "postgres://u:"+m+"@db/x")
	t.Setenv("BAD_DSN", "postgres://u:"+m+"@h:bad/db")
	t.Setenv("BAD_PG", "//u:"+m+"@h:bad/db")
	rules := []string{"API_KEY: int", "DB_URL: postgres-url", "HOSTS: list(of=port)", "MY_TOKEN: string(min=99)", "DSN: string(min=99)", "BAD_DSN: string(min=99)", "BAD_PG: postgres-url"}
	for _, f := range []string{"text", "json"} {
		code, out, errs := runT(t, append([]string{"--format", f}, rules...)...)
		if code != 1 || strings.Contains(out+errs, m) { t.Errorf("%s leaks: %s%s", f, out, errs) }
	}
}

func TestVersion(t *testing.T) {
	if code, out, _ := runT(t, "version"); code != 0 || out != "envbouncer dev\n" { t.Errorf("%d %q", code, out) }
}

func TestIsTerminal(t *testing.T) {
	devnull, err := os.Open(os.DevNull) // a character device, but not a TTY
	if err != nil {
		t.Fatal(err)
	}
	defer devnull.Close()
	plain, err := os.Create(filepath.Join(t.TempDir(), "f"))
	if err != nil {
		t.Fatal(err)
	}
	defer plain.Close()
	for name, f := range map[string]*os.File{"/dev/null": devnull, "regular file": plain} {
		if isTerminal(f) {
			t.Errorf("%s: isTerminal = true", name)
		}
	}
}
```

- [ ] **Step 2: Run the tests to verify they fail**

Run: `go test ./cmd/envbouncer/`
Expected: FAIL (`undefined: run`).

- [ ] **Step 3: Implement `main.go`**

- [ ] **Step 4: Run the tests to verify they pass**

Run: `go test ./cmd/envbouncer/ && GOOS=windows go build ./cmd/envbouncer && GOOS=darwin go build ./cmd/envbouncer`
Expected: PASS, and the windows and darwin builds succeed.

- [ ] **Step 5: Commit**

```bash
git add cmd/envbouncer/main.go cmd/envbouncer/tty_linux.go cmd/envbouncer/tty_darwin.go cmd/envbouncer/tty_other.go cmd/envbouncer/main_test.go
git commit -m "feat: check command with flags, env vars and exit codes" -m "Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>"
```

---

### Task 8: Exec mode

Spec §11, §4 (`--`, `--normalize`, removal of `ENVBOUNCER_*`), §8/§9 child env.

**Files:**
- Modify: `cmd/envbouncer/main.go` (`options`, `parseCheck`, `runCheck`, `validate`)
- Create: `cmd/envbouncer/exec_unix.go` (`//go:build unix`), `cmd/envbouncer/exec_other.go` (`//go:build !unix`)
- Test: `cmd/envbouncer/exec_test.go` (`//go:build unix`)

**Interfaces:**
- Consumes: `options`, `parseCheck`, `runCheck`, `validate` (Task 7); `check.Result.Set` and `check.Result.Unset`; `check.Options.Normalize`.
- Produces:
```go
// options gains:
	normalize bool
	cmd       []string // nil = no exec

func execMode(o options, stderr io.Writer) int // unix: never returns on success; !unix: prints "envbouncer: exec mode is not supported on this platform", returns 2
func childEnv(environ []string, set map[string]string, unset []string) []string // unix file
```

**Changes to `main.go`:**
- `parseCheck`: before flag parsing, split `args` at the first `"--"` (`slices.Index`). Everything after it becomes `o.cmd`. Add the `normalize` flag. Errors (exit 2): `--` with nothing after it → `-- needs a command`; `--env-file` together with a command → `--env-file cannot be used with -- CMD`; `--normalize` without a command → `--normalize requires -- CMD` **[plan call]**.
- `runCheck`: `if o.cmd != nil { return execMode(o, stderr) }`.
- `validate`: pass `check.Options{ResolveFiles: o.resolveFiles, Normalize: o.normalize}`.

**`execMode` (unix), in order:**
1. `path, err := exec.LookPath(o.cmd[0])`. If `errors.Is(err, exec.ErrDot)` → `envbouncer: <cmd>: refusing to run a program found in the current directory via PATH`, 127 **[plan call]**. If `errors.Is(err, fs.ErrPermission)` → `envbouncer: <cmd>: not executable`, 126 (`LookPath` returns it for directories too; `TestExecNotExecutable` covers that). Any other error → `envbouncer: <cmd>: not found`, 127. This runs before the schema is loaded.
2. `signal.Notify(ch, syscall.SIGTERM, syscall.SIGINT)`, plus a goroutine that calls `os.Exit(128 + int(sig.(syscall.Signal)))`.
3. `res, code := validate(o, stderr, stderr)`. JSON goes to stderr in exec mode. If `code != 0`, return it.
4. `env := childEnv(os.Environ(), res.Set, res.Unset)`. `childEnv` drops every `ENVBOUNCER_*` entry and every name in `unset`, replaces values of names in `set` in place, and appends the remaining `set` names in sorted order.
5. `signal.Reset()`, then `err = syscall.Exec(path, o.cmd, env)`. `o.cmd[0]` stays as typed. On error, print `envbouncer: exec <cmd>: <err>` and return 126.

- [ ] **Step 1: Write the failing tests** (`exec_test.go`)

```go
//go:build unix

package main

var bin string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "envbouncer-test")
	if err != nil { panic(err) }
	bin = filepath.Join(dir, "envbouncer")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil { panic(string(out)) }
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// runBin runs the binary in a fresh cwd with PATH plus env; returns exit code, stdout, stderr.
func runBin(t *testing.T, dir string, env []string, args ...string) (int, string, string) {
	t.Helper()
	if dir == "" { dir = t.TempDir() }
	cmd := exec.Command(bin, args...)
	cmd.Dir, cmd.Env = dir, append([]string{"PATH=" + os.Getenv("PATH")}, env...)
	var o, e strings.Builder
	cmd.Stdout, cmd.Stderr = &o, &e
	err := cmd.Run()
	var ee *exec.ExitError
	if err != nil && !errors.As(err, &ee) { t.Fatal(err) }
	return cmd.ProcessState.ExitCode(), o.String(), e.String()
}

func TestExecReplacesProcess(t *testing.T) {
	cmd := exec.Command(bin, "-q", "PORT: port", "--", "/bin/sh", "-c", "echo $$")
	cmd.Dir, cmd.Env = t.TempDir(), []string{"PORT=8080"}
	out, err := cmd.Output()
	if err != nil || strings.TrimSpace(string(out)) != strconv.Itoa(cmd.Process.Pid) { t.Errorf("pid %q vs %d (%v)", out, cmd.Process.Pid, err) }
}

func TestExec(t *testing.T) {
	sh := func(script string) []string { return []string{"--", "/bin/sh", "-c", script} }
	tests := []struct {
		name   string
		env    []string
		args   []string
		code   int
		stdout string
		stderr string // substring
	}{
		{"app exit code", []string{"PORT=8080"}, append([]string{"-q", "PORT: port"}, sh("exit 7")...), 7, "", ""},
		{"validation failure stops exec", []string{"PORT=banana"}, append([]string{"PORT: port"}, sh("echo RAN")...), 1, "", `"banana" not an integer`},
		{"warn-only execs", []string{"PORT=banana"}, append([]string{"--warn-only", "PORT: port"}, sh("echo RAN")...), 0, "RAN\n", "warn-only, continuing"},
		{"json to stderr", []string{"PORT=banana"}, append([]string{"--warn-only", "--format", "json", "PORT: port"}, sh("echo APP")...), 0, "APP\n", `"ok":false`},
		{"ENVBOUNCER_ removed", []string{"PORT=1", "ENVBOUNCER_WARN_ONLY=0", "KEEP=me"}, append([]string{"-q", "PORT: port"}, sh(`env | grep -c ^ENVBOUNCER_; echo "$KEEP"`)...), 0, "0\nme\n", ""},
		{"normalize", []string{"FLAG=YES", "LEVEL=INFO"}, append([]string{"-q", "--normalize", "FLAG: bool", "LEVEL: enum(debug, info, ci)"}, sh(`echo "$FLAG $LEVEL"`)...), 0, "true info\n", ""},
		{"no normalize by default", []string{"FLAG=YES", "LEVEL=INFO"}, append([]string{"-q", "FLAG: bool", "LEVEL: enum(debug, info, ci)"}, sh(`echo "$FLAG $LEVEL"`)...), 0, "YES INFO\n", ""},
		{"not found before schema load", nil, []string{"--", "no-such-cmd-xyz"}, 127, "", "not found"},
		{"-- without command", nil, []string{"PORT?: port", "--"}, 2, "", "needs a command"},
		{"env-file with exec", nil, []string{"--env-file", ".env", "PORT?: port", "--", "/bin/true"}, 2, "", "--env-file"},
		{"normalize without exec", nil, []string{"--normalize", "PORT?: port"}, 2, "", "--normalize"},
	}
	for _, tt := range tests {
		code, out, errs := runBin(t, "", tt.env, tt.args...)
		if code != tt.code || out != tt.stdout || !strings.Contains(errs, tt.stderr) {
			t.Errorf("%s: %d %q %q", tt.name, code, out, errs)
		}
	}
}

func TestExecNotExecutable(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "plain")
	os.WriteFile(f, []byte("#!/bin/sh\necho RAN\n"), 0o644)
	for _, target := range []string{f, dir} {
		if code, out, _ := runBin(t, "", nil, "--", target); code != 126 || out != "" { t.Errorf("%s: %d", target, code) }
	}
	os.WriteFile(filepath.Join(dir, "app"), []byte("#!/bin/sh\necho RAN\n"), 0o755)
	code, out, _ := runBin(t, dir, []string{"PATH=."}, "--", "app") // later PATH= overrides the default
	if code != 127 || out != "" { t.Errorf("ErrDot: %d %q", code, out) }
}

func TestExecResolveFiles(t *testing.T) {
	pw := filepath.Join(t.TempDir(), "pw")
	os.WriteFile(pw, []byte("hunter2\n"), 0o600)
	code, out, _ := runBin(t, "", []string{"DB_PASSWORD_FILE=" + pw}, "--resolve-files", "-q", "DB_PASSWORD: string",
		"--", "/bin/sh", "-c", `echo "$DB_PASSWORD|${DB_PASSWORD_FILE-unset}"`)
	if code != 0 || out != "hunter2|unset\n" { t.Errorf("%d %q", code, out) }
	code, out, errs := runBin(t, "", []string{"X=a", "X_FILE=/nonexistent"}, "--warn-only", "--resolve-files", "X: string",
		"--", "/bin/sh", "-c", `echo "$X|$X_FILE"`)
	if code != 0 || out != "a|/nonexistent\n" || !strings.Contains(errs, "both X and X_FILE set") { t.Errorf("%d %q %q", code, out, errs) }
}

func TestExecSignalDuringValidation(t *testing.T) {
	for _, tt := range []struct {
		sig  syscall.Signal
		code int
	}{{syscall.SIGTERM, 143}, {syscall.SIGINT, 130}} {
		t.Run(tt.sig.String(), func(t *testing.T) {
			fifo := filepath.Join(t.TempDir(), "fifo")
			if err := syscall.Mkfifo(fifo, 0o600); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(bin, "--resolve-files", "X: string", "--", "/bin/true")
			cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "X_FILE=" + fifo} // reading the FIFO blocks validation
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			exited := make(chan struct{})
			go func() { cmd.Wait(); close(exited) }()
			t.Cleanup(func() { cmd.Process.Kill(); <-exited }) // always kill and reap
			// Readiness: opening the write end blocks until the child opens the FIFO for
			// reading, which happens after signal.Notify and while validation is blocked.
			opened := make(chan *os.File, 1)
			go func() { f, _ := os.OpenFile(fifo, os.O_WRONLY, 0); opened <- f }()
			select {
			case f := <-opened:
				if f != nil {
					defer f.Close() // hold the write end: the child's read keeps blocking
				}
			case <-time.After(10 * time.Second):
				if f, err := os.OpenFile(fifo, os.O_RDONLY|syscall.O_NONBLOCK, 0); err == nil {
					f.Close() // unblock the pending open so its goroutine ends
				}
				t.Fatal("child never opened the FIFO")
			}
			cmd.Process.Signal(tt.sig)
			select {
			case <-exited:
			case <-time.After(10 * time.Second):
				t.Fatal("child did not exit after the signal")
			}
			if got := cmd.ProcessState.ExitCode(); got != tt.code {
				t.Errorf("exit %d, want %d", got, tt.code)
			}
		})
	}
}

func TestExecArgv0AsTyped(t *testing.T) {
	if runtime.GOOS != "linux" { t.Skip("uses /proc") }
	// the optional inline rule keeps envbouncer from exiting 2 with "no schema"
	code, out, errs := runBin(t, "", nil, "X?: string", "--", "sh", "-c", `tr "\0" " " < /proc/$$/cmdline`)
	if code != 0 || !strings.HasPrefix(out, "sh -c ") {
		t.Errorf("exit %d, argv = %q, stderr %q", code, out, errs)
	}
}
```

- [ ] **Step 2: Run the tests to verify they fail**

Run: `go test ./cmd/envbouncer/ -run Exec`
Expected: FAIL (the binary treats `--` as a rule, so exit codes and outputs don't match).

- [ ] **Step 3: Implement the changes to `main.go`, plus `exec_unix.go` and `exec_other.go`**

- [ ] **Step 4: Run the tests to verify they pass**

Run: `go test ./cmd/envbouncer/ && GOOS=windows go build ./cmd/envbouncer && GOOS=darwin go build ./cmd/envbouncer`
Expected: PASS, and both cross builds succeed.

- [ ] **Step 5: Commit**

```bash
git add cmd/envbouncer/main.go cmd/envbouncer/exec_unix.go cmd/envbouncer/exec_other.go cmd/envbouncer/exec_test.go
git commit -m "feat: exec mode for container entrypoints" -m "Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>"
```

---

### Task 9: `envbouncer init`

Spec §13.

**Files:**
- Create: `internal/schema/guess.go`, `internal/schema/guess_test.go`
- Create: `cmd/envbouncer/init.go`, `cmd/envbouncer/init_test.go`
- Modify: `cmd/envbouncer/main.go` (add `case "init": return runInit(args[1:], stdout, stderr)` to `run`)

**Interfaces:**
- Consumes: `(*schema.Rule).Validate`, `schema.LoadFile` (test); `dotenv.Parse`, `dotenv.ParseError`; `run`, and the `runT`/`setup`/`write` helpers from `main_test.go` (Task 7).
- Produces:
```go
func Guess(name, value string) (typ string, optional bool) // package schema
func runInit(args []string, stdout, stderr io.Writer) int   // package main
```

**Guess (first match wins):**
1. `""` → `("string", true)`.
2. `strings.EqualFold` with `true` or `false` → `bool`.
3. `(&Rule{Type: "int"}).Validate(v) == ""` → `port` if some `_`-separated word of the name equals `PORT` (case-insensitive) and the value is 1–65535, else `int`.
4. `(&Rule{Type: "number"}).Validate(v) == ""` → `number`.
5. `time.ParseDuration` succeeds and the value contains a letter → `duration`.
6. `url.Parse` succeeds with a non-empty `Scheme` and `Host` → by lowercased scheme: `postgres`/`postgresql` → `postgres-url`, `mysql` → `mysql-url`, `redis`/`rediss` → `redis-url`, `amqp`/`amqps` → `amqp-url`, anything else → `url`.
7. `(&Rule{Type: "email"}).Validate(v) == ""` → `email` (same reuse as the int/number steps).
8. Starts with `{` or `[` and `json.Valid` → `json`.
9. Otherwise → `string`.

**runInit:**
- Flags: `from`, `from-env`, `prefix`, `o`, `force`. Exactly one of `--from`/`--from-env` is allowed. `--prefix` without `--from-env` → exit 2 **[plan call]**.
- `--from FILE`: `dotenv.Parse`. A parse error → `envbouncer: FILE:LINE: msg`, exit 2. Keys keep the position of their first occurrence and the value of their last **[plan call]**. Bad keys are skipped, each with `envbouncer: warning: FILE:LINE: skipping invalid key` on stderr **[plan call]**. The source label is the path as given.
- `--from-env`: `os.Environ()` split at the first `=`. Skip names that are not `[A-Za-z_][A-Za-z0-9_]*` **[plan call]**. With `--prefix P`, keep only names starting with P. Without it, skip `PATH HOME HOSTNAME TERM SHELL SHLVL PWD OLDPWD USER LOGNAME LANG LANGUAGE TZ _` and `LC_*`. Sort the names. The source label is `environment`.
- Output: the first line is `# generated by envbouncer init from <source> — review before use`, then one line per var: `NAME: type`, or `NAME?: string` for an empty value. Values are never written. With `-o FILE`, open the file with `O_WRONLY|O_CREATE|O_EXCL` (or `O_TRUNC` with `--force`). If it exists without `--force` → `envbouncer: FILE exists (use --force to overwrite)`, exit 2.

- [ ] **Step 1: Write the failing tests**

```go
// guess_test.go
func TestGuess(t *testing.T) {
	tests := []struct {
		name, v, typ string
		opt          bool
	}{
		{"X", "", "string", true}, {"X", "TRUE", "bool", false}, {"X", "false", "bool", false}, {"X", "yes", "string", false},
		{"PORT", "8080", "port", false}, {"APP_PORT", "8080", "port", false}, {"app_port", "443", "port", false},
		{"PORT", "70000", "int", false}, {"PORTAL", "8080", "int", false}, {"X", "-5", "int", false},
		{"X", "007", "number", false}, {"X", "1.5", "number", false}, {"X", "1e3", "number", false}, {"X", "inf", "string", false},
		{"X", "30s", "duration", false}, {"X", "1h30m", "duration", false},
		{"X", "postgres://u:p@db/app", "postgres-url", false}, {"X", "postgresql://db/app", "postgres-url", false},
		{"X", "mysql://h/db", "mysql-url", false}, {"X", "rediss://h", "redis-url", false}, {"X", "amqps://h", "amqp-url", false},
		{"X", "https://x.io", "url", false}, {"X", "file:///tmp", "string", false},
		{"X", "a@b.co", "email", false}, {"X", "Bob <a@b.co>", "string", false},
		{"X", `{"a":1}`, "json", false}, {"X", "[1,2]", "json", false}, {"X", "{bad", "string", false},
		{"X", "a,b,c", "string", false}, {"X", "debug", "string", false},
	}
	for _, tt := range tests {
		if typ, opt := Guess(tt.name, tt.v); typ != tt.typ || opt != tt.opt { t.Errorf("%s=%q: %s %v", tt.name, tt.v, typ, opt) }
	}
}

// init_test.go (package main; reuses setup/runT/write from main_test.go)
func TestInitFromFile(t *testing.T) {
	setup(t)
	write(t, ".env", "PORT=8080\nDEBUG=true\nEMPTY=\nDB_URL=postgres://u:S3CR3T@db/app\n1BAD=x\nPORT=9090\nAPI_KEY=S3CR3T\n")
	code, out, errs := runT(t, "init", "--from", ".env")
	want := "# generated by envbouncer init from .env — review before use\nPORT: port\nDEBUG: bool\nEMPTY?: string\nDB_URL: postgres-url\nAPI_KEY: string\n"
	if code != 0 || out != want || !strings.Contains(errs, ".env:5") || strings.Contains(out+errs, "S3CR3T") { t.Errorf("%d\n%s\n%s", code, out, errs) }
	write(t, "draft.yaml", out)
	if _, err := schema.LoadFile("draft.yaml"); err != nil { t.Errorf("draft does not load: %v", err) }
}

func TestInitFromEnv(t *testing.T) {
	setup(t)
	t.Setenv("APP_B", "1")
	t.Setenv("APP_A", "x")
	t.Setenv("LC_ALL", "C")
	code, out, _ := runT(t, "init", "--from-env", "--prefix", "APP_")
	if code != 0 || out != "# generated by envbouncer init from environment — review before use\nAPP_A: string\nAPP_B: int\n" { t.Errorf("%d %q", code, out) }
	_, out, _ = runT(t, "init", "--from-env")
	if !strings.Contains(out, "\nAPP_A: string\n") || strings.Contains(out, "\nPATH:") || strings.Contains(out, "\nLC_ALL:") || strings.Contains(out, "\nHOME:") { t.Error(out) }
}

func TestInitErrors(t *testing.T) {
	setup(t)
	write(t, ".env", "A=1\n")
	write(t, "bad.env", "A=\"S3CR3T\n")
	for _, args := range [][]string{{"init"}, {"init", "--from", ".env", "--from-env"}, {"init", "--from", ".env", "--prefix", "A"}, {"init", "--from", "missing.env"}} {
		if code, _, _ := runT(t, args...); code != 2 { t.Errorf("%v: %d", args, code) }
	}
	if code, _, errs := runT(t, "init", "--from", "bad.env"); code != 2 || strings.Contains(errs, "S3CR3T") || !strings.Contains(errs, "bad.env:1:") { t.Errorf("%d %s", code, errs) }
	if code, out, _ := runT(t, "init", "--from", ".env", "-o", "s.yaml"); code != 0 || out != "" { t.Error("-o") }
	write(t, "s.yaml", "keep\n")
	if code, _, _ := runT(t, "init", "--from", ".env", "-o", "s.yaml"); code != 2 { t.Error("overwrite without --force") }
	if b, _ := os.ReadFile("s.yaml"); string(b) != "keep\n" { t.Error("file was modified") }
	if code, _, _ := runT(t, "init", "--from", ".env", "-o", "s.yaml", "--force"); code != 0 { t.Error("--force") }
	if b, _ := os.ReadFile("s.yaml"); !strings.Contains(string(b), "A: int") { t.Error("not overwritten") }
}
```

- [ ] **Step 2: Run the tests to verify they fail**

Run: `go test ./internal/schema/ ./cmd/envbouncer/`
Expected: FAIL (`undefined: Guess`, `undefined: runInit`).

- [ ] **Step 3: Implement `guess.go`, `init.go` and the `run` switch case**

- [ ] **Step 4: Run the tests to verify they pass**

Run: `go test ./...`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add internal/schema/guess.go internal/schema/guess_test.go cmd/envbouncer/init.go cmd/envbouncer/init_test.go cmd/envbouncer/main.go
git commit -m "feat: init command drafts a schema from .env or the environment" -m "Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>"
```

---

### Task 10: File-format JSON Schema, README, static build check

Spec §5.2 (shipped `envbouncer.schema.json`), §11 (Dockerfile, tini), §14.

**Files:**
- Create: `envbouncer.schema.json`
- Create: `README.md`
- Test: `internal/schema/schemajson_test.go` (package `schema`, internal test)

**Interfaces:**
- Consumes: `types` (keys), `typeSpec.opts` (keys) and `genericOpts` (keys) from Task 2.
- Produces: nothing that code consumes.

**`envbouncer.schema.json` (draft 2020-12):**
- The top level is an object. `properties.$schema` is `{"type": "string"}`. `patternProperties`: `"^\\$"` → `{}` (reserved keys allowed), and `"^[A-Za-z_][A-Za-z0-9_]*\\??$"` → `{"oneOf": [{"type": "string", "pattern": "^\\s*[a-z][a-zA-Z0-9-]*(\\(.*\\))?\\s*$"}, {"$ref": "#/$defs/rule"}]}`. `additionalProperties: false`.
- `$defs.rule`: an object with `required: ["type"]` and `additionalProperties: false`. `properties`:
  - `type`: an `enum` of every type name.
  - booleans: `required`, `secret`, `allowEmpty`, `file`, `strict`, `ci`, `db`, `exists`, `host`.
  - strings: `desc`, `pattern`, `startsWith`, `endsWith`, `sep`.
  - `default`: string, number or boolean. `min`/`max`: number or string (durations). `version`: integer.
  - `kind`: `enum` `["file", "dir"]`. `values`: an array of string, number or boolean. `schemes`: a string or an array of strings.
  - `of`: a string or `{"$ref": "#/$defs/rule"}`.
- **[plan call]** There are no per-type conditionals. Options are checked loosely, and envbouncer reports the precise error.

**README.md**, short sections:
- What it is and why (spec §1).
- Install/build: `go install github.com/kosovojs/envbouncer/cmd/envbouncer@latest`. Static release builds: `CGO_ENABLED=0 GOOS=<os> GOARCH=<arch> go build -trimpath -ldflags "-s -w -X main.version=$(git describe --tags --always)" -o dist/envbouncer-<os>-<arch> ./cmd/envbouncer` for linux/amd64, linux/arm64, darwin/amd64, darwin/arm64 **[plan call: no Makefile]**.
- CLI synopsis, the flags/env vars table and the exit-code table (spec §4).
- Rule syntax with the spec §5.1 examples; the schema file example (§5.2) with a `$schema: ./envbouncer.schema.json` note; the types table (§6.2).
- Secrets (§7), `*_FILE` (§8), `--normalize` (§9), `.env` semantics in brief (§10), `init` (§13), output examples (§12).
- Docker: the multi-stage Dockerfile below, then a note to use `docker run --init` or `ENTRYPOINT ["tini","--","envbouncer",…,"--","app"]` for zombie reaping. envbouncer does not forward signals once it has exec'd, because the app *is* PID 1.
- List the plan calls from this plan under "Behaviour details" (one line each).

```dockerfile
FROM golang:1.26 AS envbouncer
RUN CGO_ENABLED=0 go install -trimpath -ldflags="-s -w" github.com/kosovojs/envbouncer/cmd/envbouncer@latest \
 && cp /go/bin/envbouncer /envbouncer

FROM gcr.io/distroless/static
COPY --from=envbouncer /envbouncer /usr/local/bin/envbouncer
COPY env.schema.yaml /etc/envbouncer/env.schema.yaml
COPY server /app/server
ENV ENVBOUNCER_SCHEMA=/etc/envbouncer/env.schema.yaml
ENTRYPOINT ["envbouncer", "--resolve-files", "--"]
CMD ["/app/server"]
```

- [ ] **Step 1: Write the failing test** (`schemajson_test.go`)

```go
package schema

func TestSchemaJSONMatchesTypeTable(t *testing.T) {
	b, err := os.ReadFile("../../envbouncer.schema.json")
	if err != nil { t.Fatal(err) }
	var s struct {
		Defs struct {
			Rule struct {
				Properties map[string]struct {
					Enum []string `json:"enum"`
				} `json:"properties"`
			} `json:"rule"`
		} `json:"$defs"`
	}
	if err := json.Unmarshal(b, &s); err != nil { t.Fatal(err) }
	props := s.Defs.Rule.Properties
	got := append([]string(nil), props["type"].Enum...)
	var want []string
	for name := range types { want = append(want, name) }
	sort.Strings(got); sort.Strings(want)
	if !reflect.DeepEqual(got, want) { t.Errorf("type enum %v, want %v", got, want) }
	wantProps := map[string]bool{"type": true, "required": true, "values": true}
	for k := range genericOpts { wantProps[k] = true }
	for _, ts := range types { for k := range ts.opts { wantProps[k] = true } }
	for k := range wantProps { if _, ok := props[k]; !ok { t.Errorf("schema.json lacks option %q", k) } }
	for k := range props { if !wantProps[k] { t.Errorf("schema.json has unknown option %q", k) } }
}
```

- [ ] **Step 2: Run the test to verify it fails**

Run: `go test ./internal/schema/ -run SchemaJSON`
Expected: FAIL (`no such file or directory`).

- [ ] **Step 3: Write `envbouncer.schema.json` and `README.md`**

- [ ] **Step 4: Run the full verification**

Run:
```bash
go test ./... && go vet ./... && test -z "$(gofmt -l .)" && go mod tidy && git diff --exit-code go.mod go.sum \
 && for t in linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64; do \
      CGO_ENABLED=0 GOOS=${t%/*} GOARCH=${t#*/} go build -o /dev/null ./cmd/envbouncer || exit 1; done \
 && go list -deps -f '{{if not .Standard}}{{.ImportPath}}{{end}}' ./... | rg -v '^(github.com/kosovojs/envbouncer|$)'
```
Expected: everything passes, and the last command prints only `go.yaml.in/yaml/v3` (direct imports; `go list -m all` would also show yaml's test-only `gopkg.in/check.v1`, which spec §14 does not forbid).

- [ ] **Step 5: Commit**

```bash
git add envbouncer.schema.json README.md internal/schema/schemajson_test.go
git commit -m "docs: file-format JSON Schema, README and build instructions" -m "Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>"
```

---

## Spec coverage map

| Spec | Task |
|---|---|
| §4 CLI, flags, env vars, exit codes, inline+file merge | 3, 7, 8 |
| §5.1 grammar, two-stage parse, quoting, duplicates | 1, 2, 3 |
| §5.2 schema file, `$` keys, object form, `envbouncer.schema.json` | 3, 10 |
| §6 types, generic options, missing vs empty, min/max sanity | 2, 6 |
| §7 secrets, redaction, no parser strings, JSON | 2, 4, 5, 7 |
| §8 `*_FILE` | 6, 7, 8 |
| §9 normalization | 6, 8 |
| §10 `.env` parsing | 4, 7 |
| §11 exec mode, signals, Dockerfile | 8, 10 |
| §12 output | 5, 7 |
| §13 `init` | 9 |
| §14 static builds, deps, key order | 3, 10 |
