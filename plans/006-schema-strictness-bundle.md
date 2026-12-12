# Plan 006: Schema and validators stop accepting things the docs call invalid

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving to the
> next step. If anything in the "STOP conditions" section occurs, stop and
> report — do not improvise. When done, update the status row for this plan
> in `plans/README.md` — unless a reviewer dispatched you and told you they
> maintain the index.
>
> **Drift check (run first)**: `git diff --stat a22ce38..HEAD -- internal/schema envbouncer.schema.json internal/check/run.go`
> If any in-scope file changed since this plan was written, compare the
> "Current state" excerpts against the live code before proceeding; on a
> mismatch, treat it as a STOP condition. (Plans 004 and 005 also edit
> `internal/check/run.go`, but not the `opt.Normalize` block this plan touches —
> a diff elsewhere in that file is expected and fine.)

## Status

- **Priority**: P3
- **Effort**: S
- **Risk**: LOW
- **Depends on**: none (run after 004 and 005 only to avoid merge conflicts in `internal/check/run.go`)
- **Category**: bug
- **Planned at**: commit `a22ce38`, 2026-12-12

## Why this matters

envbouncer's stated anti-goal is "loose coercion that passes bad input". Seven
small holes let a bad schema or a bad value through, or make `envbouncer init`
write a schema that fails on the very values it was drafted from. Each is a
few lines. None is a security hole; together they are the gap between what
the README promises and what the code does.

## Current state

Go 1.26 module `github.com/kosovojs/envbouncer`. All files below are in
`internal/schema/` unless a path is given.

- `guess.go` — type guessing for `envbouncer init`.
- `rule.go` — `Build`/`set`: interprets rule options into a `*Rule`.
- `validate.go` — `(*Rule).Validate(v) string`: returns `""` if valid, else a message.
- `file.go` — YAML schema loader; `object()` converts the object form.
- `../check/run.go` — `--normalize` rewrites a ci-enum value to the schema spelling.
- `../../envbouncer.schema.json` — JSON Schema of the file format, for editors.

Conventions: validators return short constant messages that never contain the
value. Schema errors are returned as `error` from `Build`/`set`/`object` and
make the CLI exit 2. Tests are table tests; add rows, do not add new test
functions unless stated.

### The seven defects

**(1) `init` guesses a URL type the validator rejects.** `guess.go:35`:

```go
	if u, err := url.Parse(value); err == nil && u.Scheme != "" && u.Host != "" {
```

`u.Host` for `http://:80` is `":80"` (non-empty), but `validate.go:170`
checks `u.Hostname() == ""` → "missing host". So `init` writes `U: url` and
the schema then fails on the same file.

**(2) `schemes` parts are not checked.** `rule.go:288-296`:

```go
	case kSchemes:
		parts := strings.Split(v, "|")
		for i, p := range parts {
			if p == "" {
				return fmt.Errorf("empty scheme")
			}
			parts[i] = strings.ToLower(p)
		}
		r.Schemes = parts
```

`url(schemes='https ')` or `url(schemes=https:)` builds fine and then every
value fails at runtime (exit 1, blamed on the env) instead of exit 2.

**(3) `enum(..., ci)` uses Unicode case folding.** `validate.go:74-79`:

```go
	case "enum":
		for _, m := range r.Values {
			if m == v || r.CI && strings.EqualFold(m, v) {
				return ""
			}
		}
		return "not one of " + strings.Join(r.Values, ", ")
```

`strings.EqualFold` matches U+017F (long s) with `s` and U+212A (Kelvin sign)
with `k`, so `enum(postgres, ci)` accepts a non-ASCII look-alike that the app
will reject. The same fold is used in `internal/check/run.go:112-118`:

```go
			case r.Type == "enum" && r.CI:
				for _, m := range r.Values {
					if strings.EqualFold(m, v) {
						out = m
						break
					}
				}
```

**(4) Enum duplicate check ignores `ci`.** `rule.go:130-134` compares exactly,
so `enum(a, A, ci)` builds although the README says "no duplicates".

**(5) `enum(a, ci =true)` silently makes a member called `ci =true`.** The
tokenizer only treats `IDENT=` (no space before `=`) as an option, so the text
becomes a bare positional value. `rule.go:119-136` then appends it as a member.

**(6) An empty YAML key in the object form becomes an enum member.**
`file.go:155` reads `key := k.Value`; for `"": b` the default branch at
`file.go:201-202` emits `Arg{Key: "", Value: "b", Quoted: true}`, which
`Build` treats as a positional value.

**(7) URL port is never range-checked.** `validate.go:170-175`:

```go
	if !r.NoHost && u.Hostname() == "" {
		return "missing host"
	}
	if r.DB && strings.TrimPrefix(u.Path, "/") == "" {
		return "missing database name"
	}
	return ""
```

`http://h:99999999/` is a valid `url`.

**(8) `envbouncer.schema.json` allows `required` inside `of`.** Line 69 has
`{ "$ref": "#/$defs/rule" }` for `of`, and `$defs.rule` includes `required`;
the loader rejects `required` inside `of` (`file.go:170`, `key == "required" && top`).

## Commands you will need

| Purpose | Command | Expected on success |
|---|---|---|
| Build | `go build ./...` | exit 0 |
| Vet | `go vet ./...` | exit 0 |
| Format check | `gofmt -l .` | prints nothing |
| Tests | `go test ./internal/schema/ ./internal/check/` | `ok` for both |

## Scope

**In scope** (the only files you should modify):
- `internal/schema/guess.go`, `rule.go`, `validate.go`, `file.go`
- `internal/schema/guess_test.go`, `rule_test.go`, `validate_test.go`, `file_test.go`
- `internal/check/run.go` — only the enum branch of the `opt.Normalize` block
- `envbouncer.schema.json`
- `README.md` — only the three sentences named in step 8

**Out of scope**:
- `internal/schema/parse.go` — the tokenizer grammar is pinned by the spec; defect (5) is fixed in `Build`, not in the tokenizer.
- Anything about redaction or secrets (`internal/check/report.go`) — plan 004.
- `number` accepting `+1.5` / `1.`, `host`/`ip` accepting an IPv6 zone, `postgres://h//` passing `db`: considered and rejected, see `plans/README.md`.

## Git workflow

- Branch: `improve/schema-strictness-2`
- One commit per step; conventional commits as in `git log`, e.g. `fix(schema): host rejects all-numeric last label`.
- Do NOT push or open a PR unless the operator instructed it.

## Steps

### Step 1: `init` guesses a URL only when the `url` validator accepts it

In `guess.go`, replace the condition on line 35 with:

```go
	if u, err := url.Parse(value); err == nil && (&Rule{Type: "url"}).Validate(value) == "" {
```

(Keep the body: it still needs `u.Scheme` for the preset switch.) Add rows to
`TestGuess` in `guess_test.go` (table of `{name, v, typ string; opt bool}`):
`{"X", "http://:80", "string", false}, {"X", "redis://:6379", "string", false},`

**Verify**: `go test ./internal/schema/ -run TestGuess` → `ok`

### Step 2: validate `schemes` parts

In `rule.go`, add next to the other package-level vars:

```go
var schemeRE = regexp.MustCompile(`^[a-z][a-z0-9+.-]*$`) // RFC 3986 scheme, lowercased
```

and in the `kSchemes` case, after lowercasing, reject a part that does not
match: `return fmt.Errorf("invalid scheme %q", p)`. Add rows to
`TestBuildErrors` in `rule_test.go` (table of `{in, want string}`; the var
name must be `X`, the loop asserts the error starts with `X: `):

```go
		{"X: url(schemes='https ')", "invalid scheme"},
		{"X: url(schemes=https:)", "invalid scheme"},
```

**Verify**: `go test ./internal/schema/ -run TestBuild` → `ok`

### Step 3: one ASCII-only enum matcher, used by validation and normalization

In `validate.go` add:

```go
// Member returns the enum member matching v: exactly, or with ci by folding ASCII A-Z only
// (Unicode folding would accept look-alikes such as U+017F for "s").
func (r *Rule) Member(v string) (string, bool) {
	for _, m := range r.Values {
		if m == v || r.CI && foldASCII(m) == foldASCII(v) {
			return m, true
		}
	}
	return "", false
}

func foldASCII(s string) string {
	return strings.Map(func(c rune) rune {
		if c >= 'A' && c <= 'Z' {
			return c + 'a' - 'A'
		}
		return c
	}, s)
}
```

Replace the `case "enum":` loop in `Validate` with:

```go
	case "enum":
		if _, ok := r.Member(v); !ok {
			return "not one of " + strings.Join(r.Values, ", ")
		}
```

In `internal/check/run.go`, replace the enum normalize loop with:

```go
			case r.Type == "enum" && r.CI:
				if m, ok := r.Member(v); ok {
					out = m
				}
```

Remove the `strings` import from `run.go` only if nothing else in the file
uses it (it is used by `readFile`, so it normally stays).

Add rows to `TestValidate` in `validate_test.go` (table of `{rule, v, want string}`;
`want` is the exact message, `""` = valid). Keep the `\u` escapes as written,
do not paste the literal characters:

```go
		{"X: enum(postgres, ci)", "po\u017ftgres", "not one of postgres"},
		{"X: enum(k, ci)", "\u212a", "not one of k"},
		{"X: enum(Debug, ci)", "DEBUG", ""},
```

**Verify**: `go test ./internal/schema/ ./internal/check/` → `ok` for both;
`rg -n "EqualFold" internal/schema/validate.go internal/check/run.go` → no matches.

### Step 4: enum members — ci duplicates and unquoted `=`

In `rule.go` `Build`:

- In the positional branch, right after the `a.Sub != nil` check, add:

```go
			if !a.Quoted && strings.Contains(a.Value, "=") {
				return nil, errf("unexpected %q: write options as name=value with no space before \"=\", or quote the member", a.Value)
			}
```

- After the args loop, next to the existing `e.Type == "enum" && len(r.Values) == 0` check, add:

```go
	if r.CI {
		seenCI := map[string]bool{}
		for _, v := range r.Values {
			if f := foldASCII(v); seenCI[f] {
				return nil, errf("duplicate enum member %q (ci)", v)
			} else {
				seenCI[f] = true
			}
		}
	}
```

Add rows to `TestBuildErrors` (var name must be `X`):

```go
		{"X: enum(a, A, ci)", "duplicate enum member"},
		{"X: enum(a, ci =true)", `unexpected "ci =true"`},
```

and one row to `TestBuild` (table of `{in string; ok func(r *Rule) bool}`),
proving a quoted member may contain `=`:

```go
		{"E: enum('a=b', c)", func(r *Rule) bool { return reflect.DeepEqual(r.Values, []string{"a=b", "c"}) }},
```

**Verify**: `go test ./internal/schema/ -run TestBuild` → `ok`

### Step 5: reject an empty option name in the object form

In `file.go` `object()`, right after `key := k.Value`:

```go
		if key == "" {
			return e, nil, l.errf(k, "option names must be non-empty")
		}
```

Add a row to `TestLoadFileErrors` in `file_test.go` (table of `{body, want string}`,
`want` is a substring of the error):
`{"A: {type: enum, values: [a], \"\": b}\n", "option names must be non-empty"},`

**Verify**: `go test ./internal/schema/ -run TestLoadFile` → `ok`

### Step 6: range-check a URL port

In `validate.go` `validateURL`, between the host check and the `r.DB` check:

```go
	if p := u.Port(); p != "" {
		if _, err := strconv.ParseUint(p, 10, 16); err != nil {
			return "invalid port"
		}
	}
```

(Do not return or wrap `err`: library errors embed the input.) Add rows to
`TestValidate`:

```go
		{"X: url", "http://h:99999999/", "invalid port"},
		{"X: url", "http://h:65535/", ""}, {"X: url", "http://h/", ""},
```

**Verify**: `go test ./internal/schema/ -run TestValidate` → `ok`

### Step 7: `envbouncer.schema.json` — no `required` inside `of`

In `$defs.rule.properties.of`, replace the `{ "$ref": "#/$defs/rule" }`
alternative with:

```json
            { "allOf": [ { "$ref": "#/$defs/rule" }, { "not": { "required": ["required"] } } ] }
```

**Verify**: `go test ./internal/schema/ -run SchemaJSON` → `ok` (this test checks
the file parses and stays in sync; if it fails for a reason you cannot fix by
correcting your JSON syntax, revert this step and report it).

### Step 8: README sentences

In `README.md`:
- Types table, `enum` row: change `` `ci`: case-insensitive `` to `` `ci`: case-insensitive for ASCII letters ``.
- Types table, `url` row: change `parses, and has a scheme and a host` to `parses, has a scheme and a host, and any port is 0..65535`.
- Rules section, the bullet starting `Schema errors (exit 2):`: insert `, an invalid scheme name in `schemes`` directly after `` `port(min=0)` `` and before the full stop that follows it.

**Verify**: `git diff --stat README.md` → 1 file changed, ≤ 6 lines.

## Test plan

Rows listed in each step, added to the existing table tests
(`TestGuess`, `TestBuild`, `TestBuildErrors`, `TestValidate`, `TestLoadFileErrors`).
No new test files. Final: `go test ./internal/schema/ ./internal/check/` → `ok`.

## Done criteria

- [ ] `go build ./... && go vet ./...` exit 0; `gofmt -l .` prints nothing
- [ ] `go test ./internal/schema/ ./internal/check/` passes
- [ ] `rg -n "EqualFold" internal/` returns no matches outside `_test.go` files and `guess.go`
- [ ] `git status --short` shows only in-scope files
- [ ] `plans/README.md` status row updated

## STOP conditions

- An existing test row fails after a step and the row pins behaviour this plan
  did not announce it would change (do not edit such a row; report it).
- `internal/check/run.go` no longer contains the enum normalize loop shown above.
- Fixing a defect seems to need a change in `parse.go`.

## Maintenance notes

- `Member` is now the single definition of "is this an enum member"; a future
  `--normalize` extension should keep using it.
- If a new URL preset type is added to `types` in `rule.go`, `Guess` needs no
  change for correctness (it validates as `url`), only for the preset name.
- Reviewer: check that no new message interpolates the value being validated.
