# Plan 010: `internal/schema` — bare words in `enum` are members; `default`, `required` and dead checks removed

> **Executor instructions**: Follow the steps in order. Do NOT run `go test`
> (maintainer rule: tests are written now and run once, in plan 012). Do not
> install anything. If a STOP condition occurs, stop and report. The
> dispatcher maintains `plans/README.md`; do not edit it.
>
> **Drift check (run first)**: `git diff --stat a520131..HEAD -- internal/schema envbouncer.schema.json`
> must print nothing. If it prints files, compare the excerpts below with the
> live code; on a mismatch, STOP.

## Status

- **Priority**: P1 (step 1 is a bug), rest P2
- **Effort**: S
- **Risk**: LOW–MED (schema syntax changes; no backwards compatibility is wanted)
- **Depends on**: none. Runs in parallel with 009 and 011; 012 integrates.
- **Category**: bug / tech-debt
- **Planned at**: commit `a520131`, 2026-12-19
- **Executor**: sonnet (mechanical, every edit is specified)

## Why this matters

1. **Bug**: in `enum(dev, ci, prod)` the word `ci` is silently taken as the
   case-insensitive flag, so `ci` is not a member and `APP_ENV=ci` is rejected.
   Same for `secret`, `allowEmpty`, `strict`, `exists`, `db`. Confirmed:
   `VIS=secret envbouncer 'VIS: enum(public, secret)'` fails with
   `not one of public`.
2. **Foot-gun**: `default=8080` injects nothing. It only makes the var optional
   and decorates error messages, so `PORT: port(default=8080)` with `PORT`
   unset reports `ok` and the app starts without `PORT`.
3. `required: true|false` in the YAML object form duplicates the `?` suffix.
4. Several checks guard cases that cannot hurt (the schema is trusted image
   content): nesting-depth cap, YAML anchor ban, ASCII-only case folding,
   case-duplicate enum members, contradiction checks.

About 90 non-test lines go.

## Current state

Package `internal/schema`: `parse.go` (inline rule parser), `rule.go` (`Rule`,
option table, `Build`), `file.go` (YAML/JSON loader, `Inline`, `Merge`),
`validate.go` (`Rule.Validate`, `Member`, `foldASCII`), `guess.go` (`Guess`
for `init`). `envbouncer.schema.json` in the repo root is a JSON Schema of the
file format for editors; `schemajson_test.go` checks it against the option tables.

`rule.go:113-120` (the bug):

```go
		key := a.Key
		if key == "" && !a.Quoted && a.Sub == nil && bareFlags[a.Value] {
			_, own := ts.opts[a.Value]
			if _, gen := genericOpts[a.Value]; own || gen {
				key = a.Value
				a = Arg{Value: "true"}
			}
		}
```

Other packages: `internal/check/run.go` reads `Rule.Default` today; plan 009
removes that read in a parallel worktree. So in YOUR worktree `go build
./internal/check` breaks after step 2. That is expected: verify with
`go build ./internal/schema` and `go vet ./internal/schema` only.

## Commands

| Purpose | Command | Expected |
|---|---|---|
| Format | `gofmt -l internal/schema` | no output |
| Compile | `go build ./internal/schema` | exit 0 |
| Vet (also compiles tests) | `go vet ./internal/schema` | exit 0 |

Never run `go test`.

## Scope

**In scope**: `internal/schema/*.go` (including tests), `envbouncer.schema.json`.

**Out of scope**: `internal/check`, `internal/dotenv`, `cmd/`, `README.md`,
`plans/`. Do not change validator behaviour beyond what is listed (int, bool,
url, host, uuid, duration parsing stay exactly as they are). Keep the
multi-document rejection and the duplicate-variable check in `LoadFile`.

## Git workflow

- Work on the branch/worktree you were given (expected name `improve/010-schema`).
- One commit per step. Style from `git log`: `fix(schema): validate scheme names before lowercasing`.
- Do not push.

## Steps

### Step 1: bare words inside `enum(...)` are always members

`rule.go:114`: add `e.Type != "enum" &&` as the first condition of that `if`.
Options on an enum are then written `ci=true`, `secret=true`, `allowEmpty=true`.

**Verify**: `rg -n 'e.Type != "enum" && key == ""' internal/schema/rule.go` → 1 match.

### Step 2: remove the `default` option

- `rule.go`: delete the `Default` field of `Rule`; delete `"default": kStr`
  from `genericOpts`; delete `case "default":` and its body in `set`. While in
  the struct, delete the stale `(Task 5)` text in the `Secret` comment.
- `file.go` `(*loader).rule`: delete the `hasDefault` loop and the
  `required: true conflicts with default` branch (the whole `required`
  handling goes in step 3).
- `envbouncer.schema.json`: delete the `"default"` property.

**Verify**: `rg -n -i 'default' internal/schema/rule.go internal/schema/file.go envbouncer.schema.json` → only the `sep` description `default ','` in the JSON and `// list; default ","` in `rule.go`.

### Step 3: remove the `required` key of the object form

`file.go`:
- `(*loader).object` becomes `object(m *yaml.Node) (Expr, error)`: drop the
  `top` parameter, the `req` result and the `case key == "required" && top:`
  branch. A `required:` key then reaches `case scalar:` and `Build` reports
  `unknown option "required"`.
- `(*loader).rule`, `case yaml.MappingNode:` becomes:

```go
	case yaml.MappingNode:
		var err error
		if e, err = l.object(v); err != nil {
			return nil, err
		}
```
- The recursive call for `of` becomes `sub, err := l.object(v)`.

`envbouncer.schema.json`: delete the `"required"` property (keep the
`"required": ["type"]` keyword), and replace the object alternative of `of`
with `{ "$ref": "#/$defs/rule" }`.

**Verify**: `rg -n 'req\b|top' internal/schema/file.go` → no matches.

### Step 4: delete checks that protect nothing

| File | Delete | Replace with |
|---|---|---|
| `rule.go:157-163` | the `if r.Kind != ""` block rejecting `exists=false` | nothing; in `validate.go` change `if !r.Exists {` to `if !r.Exists && r.Kind == "" {` |
| `rule.go:164-173` | the `if r.CI` block (case-duplicate members) | nothing |
| `rule.go:200-202` | the `of.Default != nil \|\| of.AllowEmpty …` check | nothing |
| `parse.go` | `maxDepth`, its comment, `parser.depth`, and the first three lines of `expr()` (increment, `nesting too deep`, `defer`) | nothing |
| `file.go` | `noAnchors` and its call | nothing (an alias then fails with `rule must be a string or object` / `option … must be a scalar`) |
| `file.go` | `yamlLine` and the `FindStringSubmatch` branch | the existing `return nil, fmt.Errorf("%s: %v", path, err)` (yaml's own text already says `line N`); drop the `regexp` import |
| `file.go:57-63` | the duplicate check for `$` keys | `if strings.HasPrefix(k.Value, "$") { continue }` |
| `file.go:213-215` | the `values` on a non-enum type check and the `valuesNode` variable | nothing |
| `validate.go` | `foldASCII` | in `Member`: `m == v \|\| r.CI && strings.EqualFold(m, v)`; update the comment to one line |
| `guess.go:15` | `f := foldASCII(value); f == "true" \|\| f == "false"` | `strings.EqualFold(value, "true") \|\| strings.EqualFold(value, "false")` |

**Verify**: `rg -n 'foldASCII|noAnchors|yamlLine|maxDepth|depth|valuesNode|seenCI' internal/schema --glob '!*_test.go'` → no matches; `go build ./internal/schema` → exit 0.

### Step 5: clearer `path` message

`validate.go`, `case "path"`: the `err != nil` message becomes
`"does not exist or is not accessible"` (a permission error is reported as
missing today).

### Step 6: tests (write, do not run)

- `rule_test.go`:
  - `TestBuild`: `enum(debug, 'ci', ci)` row → `enum(debug, 'ci', ci=true)`;
    delete the `string(default=x)` row; add
    `{"E: enum(dev, ci, secret)", …}` asserting `Values == [dev ci secret]`,
    `!r.CI`, `r.Secret == nil`.
  - `TestBuildErrors`: delete the rows expecting `duplicate enum member` for
    `enum(a, A, ci)`, the four `no effect inside of=` rows and the two
    `kind implies exists` rows. Add `{"X: string(default=a)", "unknown option"}`.
- `validate_test.go`: every `enum(…, ci)` → `enum(…, ci=true)`; delete the
  three rows at lines 13–15 (U+017F, U+212A, `\xff`) and
  `TestFoldASCIIKeepsInvalidBytes`; change the expected `path` message
  `does not exist` to the new text.
- `parse_test.go`: delete the `nesting too deep` row. Rows that only assert the
  parsed `Expr` (stage 1) stay as they are, including `default=a=b`.
- `file_test.go`:
  - `specExample` and other fixtures: `enum(debug, info, warn, ci)` →
    `enum(debug, info, warn, ci=true)` where the test asserts `CI`.
  - `TestLoadFileForms`: remove the `OPT`/`REQ` entries and the `required`
    assertion; expected rule count becomes 7.
  - `TestLoadFileErrors`: delete rows for `required` (lines 100–102), anchors
    (105–106), `values` on non-enum (111–113), duplicate `$schema` (117) and
    `default: null` (120, 122). Keep line 110 (`of: {type: port, required: false}`
    → `unknown option "required"`) and add the same expectation for a
    top-level `X: {type: string, required: false}`. Any row
    whose expected text starts with `path:LINE:` for a YAML syntax error:
    expect only a substring of yaml's message.
- `schemajson_test.go`: `wantProps` loses `"required": true`.
- `guess_test.go`: no change expected.

**Verify**: `go vet ./internal/schema` → exit 0; `gofmt -l internal/schema` → no output; `jq empty envbouncer.schema.json` → exit 0 (if `jq` is missing, re-read the file and check for a trailing comma).

## Done criteria

- [ ] `go build ./internal/schema` and `go vet ./internal/schema` exit 0
- [ ] `rg -n 'Default|foldASCII|noAnchors|maxDepth' internal/schema` → no matches
- [ ] `rg -n '"required"|"default"' envbouncer.schema.json` → exactly one line: `"required": ["type"],`
- [ ] `git status --short` lists only in-scope files
- [ ] `go test` was not run

## STOP conditions

- The drift check prints files and the excerpts no longer match.
- `go vet ./internal/schema` still fails after two fix attempts.
- A test row not listed above depends on removed behaviour and it is unclear
  whether to delete or rewrite it: list it in your report instead of guessing.

## Maintenance notes

- Reviewer: `Rule.Member` now folds with Unicode simple folding
  (`strings.EqualFold`); accepted, the schema author chooses `ci`.
- Behaviour deliberately lost: `default=`, `required:`, bare `ci`/`secret`
  flags inside `enum(...)`, the 8-level nesting cap, the explicit anchor error,
  rejection of `enum(a, A, ci=true)` and of `path(kind=file, exists=false)`
  (now simply checked as `kind=file`).
- `README.md` is brought in line by plan 012.
