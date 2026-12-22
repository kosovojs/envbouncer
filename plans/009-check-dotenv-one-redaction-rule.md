# Plan 009: `internal/check` and `internal/dotenv` use one short rule for hiding values

> **Executor instructions**: Follow the steps in order. Do NOT run `go test`
> (maintainer rule: tests are written now and run once, in plan 012). Do not
> install anything. If a STOP condition occurs, stop and report. The
> dispatcher maintains `plans/README.md`; do not edit it.
>
> **Drift check (run first)**: `git diff --stat a520131..HEAD -- internal/check internal/dotenv`
> must print nothing. If it prints files, compare the excerpts below with the
> live code; on a mismatch, STOP.

## Status

- **Priority**: P1
- **Effort**: M
- **Risk**: MED (user-visible messages change)
- **Depends on**: none. Runs in parallel with 010 and 011; 012 integrates.
- **Category**: security / tech-debt
- **Planned at**: commit `a520131`, 2026-12-19
- **Executor**: opus (the test tables need judgment)

## Why this matters

envbouncer prints a report about invalid env vars into container logs, so it
must not print secrets. Three hardening rounds turned
`internal/check/report.go` into a stack of heuristics that guess whether a
value is safe: URL re-assembly, four layers of percent-decoding, counting `@`,
secret-name suffix/plural/digit rules, a taint flag for `.env` expansion. Each
round found a new way past it. This plan replaces all of it with one rule that
can be read in ten lines, and removes the `default=` display that depended on
it. About 130 non-test lines go.

## The new rule (the whole specification)

An invalid value is printed (quoted, cut at 60 runes) only when ALL hold:

1. the value did not come from a `*_FILE`;
2. the var is not secret: `secret=true` → secret, `secret=false` → not secret,
   otherwise secret when the lowercased var name **contains** one of
   `pass pwd secret token key credential auth private salt`;
3. the type is not `list`, `url`, `postgres-url`, `mysql-url`, `redis-url`, `amqp-url`;
4. the type is not `string`/`json`, unless the rule says `secret=false`;
5. the value contains neither `@` nor `://`.

Otherwise the message is `value hidden: <msg>`. There is one hidden marker, no
reasons in brackets.

## Current state

- `internal/check/report.go` (303 lines): `Problem`, `Report`, secret-name
  detection (`secretWords` map, `secretSuffixes`, `secretName`, `IsSecret`),
  `cut`, `quote`, `credLike`, `unescapeOnce`, `redact`, `freeForm`, `Describe`,
  `group`, `sorted`, `plural`, `WriteText(w, rep, schemaPath, color bool)`, `WriteJSON`.
- `internal/check/run.go` (138 lines): `Options{ResolveFiles, Normalize, Hide}`,
  `Result`, `readFile`, `Run`.
- `internal/dotenv/dotenv.go` (267 lines): `Entry{Key, Value, Line, Expanded}`,
  `Finding{Key, Line, Kind string}`, `expand`, `expandAll`, `Parse`.
- Callers outside these packages: `cmd/envbouncer/main.go` and
  `cmd/envbouncer/init.go`. They are changed by plan 011 to the interfaces
  below. **Do not touch `cmd/`.** `go build ./cmd/...` will fail in your
  worktree after this plan; that is expected.

`run.go:102-119` today:

```go
		inherent := fromFile || IsSecret(r)
		secret := inherent || opt.Hide[x]
		if msg := r.Validate(v); msg != "" {
			if secret && !inherent { // hidden only because .env expansion built it
				msg = "value hidden (built by .env expansion): " + msg
			} else {
				msg = Describe(r, secret, v, msg)
			}
			var def *string
			if r.Default != nil && !inherent && r.Type != "list" && !freeForm(r) {
				if shown, why := redact(r, *r.Default); why == "" {
					msg += " (default: " + quote(shown) + ")"
					def = &shown
				}
			}
			fail(KindInvalid, msg, def)
			continue
		}
```

## Interfaces after this plan (plan 011 codes against exactly these)

```go
// package check
type Options struct{ ResolveFiles, Normalize bool }           // Hide removed
type Problem struct {                                          // Default removed
	Var     string `json:"var"`
	Type    string `json:"type,omitempty"`
	Kind    string `json:"kind"`
	Message string `json:"message"`
	Source  string `json:"source,omitempty"`
	Line    int    `json:"line,omitempty"`
}
func IsSecret(r *schema.Rule) bool
func Describe(r *schema.Rule, fromFile bool, value, msg string) string
func WriteText(w io.Writer, rep Report, schemaPath string)     // color parameter removed
func WriteJSON(w io.Writer, rep Report) error                  // unchanged
// Result, Report, Run, the Kind* constants: unchanged

// package dotenv
type Entry struct {
	Key, Value string
	Line       int
}
type Finding struct {
	Key    string // "" for a bad key: the raw text may hold a secret and never leaves the parser
	Line   int
	BadKey bool   // false = duplicate key
}
func Parse(data []byte) ([]Entry, []Finding, error)            // unchanged signature
```

## Commands

| Purpose | Command | Expected |
|---|---|---|
| Format | `gofmt -l internal/check internal/dotenv` | no output |
| Compile | `go build ./internal/...` | exit 0 |
| Vet (also compiles tests) | `go vet ./internal/check ./internal/dotenv` | exit 0 |

`go vet` type-checks the test files without running them. Never run `go test`.

## Scope

**In scope**: `internal/check/report.go`, `internal/check/run.go`,
`internal/check/report_test.go`, `internal/check/run_test.go`,
`internal/dotenv/dotenv.go`, `internal/dotenv/dotenv_test.go`.

**Out of scope**: everything else, in particular `cmd/`, `internal/schema/`
(plan 010 removes `Rule.Default` there; this plan only stops reading it),
`README.md` (plan 012), `plans/`.

## Git workflow

- Work on the branch/worktree you were given (expected name `improve/009-check`).
- One commit per step. Style from `git log`: `fix(check): hide values built by .env expansion`.
- Do not push.

## Steps

### Step 1: `report.go` — replace the redaction machinery

Delete: `secretSuffixes`, `secretName`, `urlTypes`, `credLike`, `unescapeOnce`,
`redact`, `freeForm`, and the `net/url` import. Replace `secretWords`,
`IsSecret` and `Describe` with:

```go
// A var is secret when its lowercased name contains one of these. This errs on the side of
// hiding (MONKEY, AUTHOR); secret=false shows such a var.
var secretWords = []string{"pass", "pwd", "secret", "token", "key", "credential", "auth", "private", "salt"}

// hiddenTypes never show their value: any part of a URL or a list element can carry a credential.
var hiddenTypes = map[string]bool{"list": true, "url": true, "postgres-url": true, "mysql-url": true, "redis-url": true, "amqp-url": true}

// IsSecret: the explicit option wins, else the name decides.
func IsSecret(r *schema.Rule) bool {
	if r.Secret != nil {
		return *r.Secret
	}
	n := strings.ToLower(r.Name)
	return slices.ContainsFunc(secretWords, func(w string) bool { return strings.Contains(n, w) })
}

// Describe builds the message for an invalid value: the quoted value plus msg, or a hidden marker.
func Describe(r *schema.Rule, fromFile bool, value, msg string) string {
	free := (r.Type == "string" || r.Type == "json") && r.Secret == nil
	if fromFile || IsSecret(r) || free || hiddenTypes[r.Type] || strings.Contains(value, "@") || strings.Contains(value, "://") {
		return "value hidden: " + msg
	}
	return quote(value) + " " + msg
}
```

Keep `cut`, `quote`, `maxShown`, `group`, `plural`.

In the same file:

- `Problem`: remove the `Default` field.
- `sorted`: remove the `name` closure and compare `a.Var`, `b.Var` directly
  (bad-key problems now arrive with `Var == ""`).
- `WriteText`: remove the `color bool` parameter and the `if color` branch;
  always `fmt.Fprintln(w, headers[g])`. Keep the `"(invalid key)"` label for
  `KindBadKey`, and drop the comment about raw file text.
- `WriteJSON`: remove the loop that blanks `p.Var` for `KindBadKey`.

**Verify**: `rg -n 'credLike|unescapeOnce|redact|freeForm|secretSuffixes|urlTypes|color|Default' internal/check/report.go` → no matches.

### Step 2: `run.go` — drop `Hide` and the default display

- `Options`: remove `Hide`.
- In `Run`, the closure `fail` loses its third parameter (`def *string`); update
  its four call sites.
- Replace the block quoted in "Current state" with:

```go
		if msg := r.Validate(v); msg != "" {
			fail(KindInvalid, Describe(r, fromFile, v, msg))
			continue
		}
```

Leave `readFile`, the `*_FILE` logic and the normalize block as they are.

**Verify**: `rg -n 'Hide|Default|inherent|redact' internal/check/run.go` → no matches; `go build ./internal/check` → exit 0.

### Step 3: `dotenv.go` — drop the expansion taint, hide bad keys at the source

- `Entry`: remove `Expanded`. `Finding`: replace `Kind string` with
  `BadKey bool` and use the doc comments from "Interfaces".
- `expandAll` returns `(out string, errMsg string)`; remove its `expanded`
  bookkeeping.
- In `Parse`: remove the `expanded` variable and both `expanded = expanded || …`
  lines; the unquoted branch becomes
  `if val, msg = expandAll(strings.Trim(raw, " \t"), vars); msg != "" {`.
- Bad key: `findings = append(findings, Finding{Line: start, BadKey: true})`.
  Entry: `entries = append(entries, Entry{key, val, start})`.
  Duplicate: `findings = append(findings, Finding{Key: e.Key, Line: e.Line})`.

Do not change the size caps, quoting, escapes or expansion forms.

**Verify**: `rg -n 'Expanded|expanded|Kind|bad-key' internal/dotenv/dotenv.go` → no matches; `go build ./internal/dotenv` → exit 0.

### Step 4: tests (write, do not run)

`internal/dotenv/dotenv_test.go`:
- `TestParse`: every `Entry{…, false}` / `Entry{…, true}` literal loses its 4th element.
- `TestParseFindings`: want `{"", 2, true}, {"", 3, true}, {"", 4, true}, {"A", 1, false}, {"A", 5, false}, {"A", 7, false}`;
  sort bad keys first, then by line.

`internal/check/report_test.go`:
- Replace the `TestIsSecret` table. Must include: secret → `DB_PASSWORD`,
  `GITHUB_TOKEN`, `STRIPE_API_KEY`, `db_pass`, `JWT_SALT`, `MONKEY`, `AUTHOR`,
  `PORT: port(secret)`; not secret → `PORT`, `LOG_LEVEL`, `HOSTS`,
  `GITHUB_TOKEN: string(secret=false)`.
- Replace `TestDescribe` with a table over `(rule, fromFile, value, msg, want)`
  with one row per clause of "The new rule", at least:
  - `PORT: port`, `"80"` → `"80" m`
  - `PORT: port`, fromFile → `value hidden: m`
  - `DB_PASSWORD: int`, `hunter2` → hidden
  - `X: string`, `plain` → hidden; `X: string(secret=false)`, `plain` → `"plain" m`
  - `C: json`, `{` → hidden
  - `DB: postgres-url`, `postgres://u:hunter2@db/app` → hidden
  - `U: url(secret=false)`, `http://h` → hidden
  - `L: list(of=port)`, `80,x` → hidden
  - `H: host`, `user:hunter2@db` → hidden; `H: host`, `https://h/hook/TOKEN` → hidden
  - `N: int`, 70×`é` → first 60 runes quoted + `…`
  - `N: int`, `"a\nb"` → control char escaped by `strconv.Quote`
- Delete `TestURLSecondCredentialHidden`, `TestOpaqueAndStrayPercentCredentialHidden`.
- `WriteText` calls lose the last argument; delete the one assertion that
  passes `true` and expects `\x1b[` (in `TestWriteTextSmall`).
- `TestWriteJSON`: remove the `Default`/`"default"` case. `TestBadKeyNameNeverPrinted`
  and `TestWriteTextBadKeyOrder`: build bad-key problems with `Var: ""`.
- Replace every `value hidden (…): ` expectation with `value hidden: `.

`internal/check/run_test.go`:
- Delete `TestRunDefaultRedaction`, `TestRunDefaultEscaped`, and rules/rows that use `default=`.
- Replace `value hidden (…): ` with `value hidden: `; remove `Default:` fields and `Hide:` options.
- A test rule written `enum(a, b, ci)` must become `enum(a, b, ci=true)` (plan 010 makes bare words in `enum` members).

**Verify**: `go vet ./internal/check ./internal/dotenv` → exit 0; `gofmt -l internal/check internal/dotenv` → no output.

## Done criteria

- [ ] `go build ./internal/...` and `go vet ./internal/check ./internal/dotenv` exit 0
- [ ] `rg -n 'credLike|unescapeOnce|redact\(|freeForm|Expanded|Hide' internal/` → no matches
- [ ] `rg -c '' internal/check/report.go` ≤ 200
- [ ] `git status --short` lists only in-scope files
- [ ] `go test` was not run

## STOP conditions

- The drift check prints files and the excerpts no longer match.
- `go vet` still fails after two fix attempts for a reason inside the in-scope files.
- A change seems to need an edit in `cmd/` or `internal/schema/`.

## Maintenance notes

- Reviewer: check that no code path prints `value` or file content except
  `quote(value)` inside `Describe`, and that `Describe` is the only caller of `quote`.
- Behaviour deliberately lost: URL values shown as `scheme://****@host/…`
  (now hidden entirely; the message such as `missing database name` stays);
  the reason in brackets after `value hidden`; `default` in messages and JSON;
  bold group headers; `MONKEY`-style names are now secret.
- If someone reports a value leak later, the answer is to add the type to
  `hiddenTypes` or a word to `secretWords`, not to add value inspection.
