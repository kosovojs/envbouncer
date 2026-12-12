# Plan 008: An empty schema file fails even with inline rules; five small fixes

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving to the
> next step. If anything in the "STOP conditions" section occurs, stop and
> report — do not improvise. When done, update the status row for this plan
> in `plans/README.md` — unless a reviewer dispatched you and told you they
> maintain the index.
>
> **Drift check (run first)**: `git diff --stat eb271a1..HEAD -- cmd/envbouncer/main.go internal/check/report.go internal/schema/validate.go internal/schema/guess.go README.md`
> Plan 007 edits other parts of `main.go`, `report.go` and `README.md`; that is
> expected. Only a mismatch with the excerpts below is a STOP condition.

## Status

- **Priority**: P2
- **Effort**: S
- **Risk**: LOW
- **Depends on**: none (run after 007 to avoid conflicts in shared files)
- **Category**: bug
- **Planned at**: commit `eb271a1` (branch `improve/hardening-2`), 2026-12-12

## Why this matters

Six small defects found by a third audit, all confirmed:

1. **Fail-open remnant.** Plan 005 made a schema with zero rules exit 2, but
   the check runs on the *merged* rule list. `-s empty.yaml 'X?: string' -- app`
   still passes: a truncated or mis-mounted schema file silently loses every
   file rule as long as one inline rule exists.
2. **Schema discovery skips a broken candidate.** With no `-s` and no inline
   rules, envbouncer looks for `env.schema.yaml`, `.yml`, `.json` in order.
   Any `os.Stat` error (permission denied, symlink loop, I/O error) is treated
   as "not there", so a weaker lower-priority file is used silently.
3. **Report padding amplification.** The text report pads the name and type
   columns to the longest entry. A `.env` with one 10,000-character duplicated
   key and 1,000 other findings produces ~10 MB of spaces.
4. **`json` accepts invalid UTF-8.** `json.Valid` does not check encoding.
5. **`init` guesses `bool` for a Unicode look-alike** (`fal` + U+017F + `e`)
   that the `bool` validator rejects, because `Guess` uses `strings.EqualFold`.
6. **README overstates `$(...)` handling**: `X=$(echo $A)` is never executed,
   but `$A` inside it is expanded; the README says it is "kept literally".

## Current state

`cmd/envbouncer/main.go`, in `validate()`:

```go
	path := o.schema
	if path == "" && len(inline) == 0 {
		for _, n := range []string{"env.schema.yaml", "env.schema.yml", "env.schema.json"} {
			if _, err := os.Stat(n); err == nil {
				path = n
				break
			}
		}
		if path == "" {
			return fail(errors.New("no schema: use -s FILE, ENVBOUNCER_SCHEMA, ./env.schema.yaml, or inline rules"))
		}
	}
	var fileRules []*schema.Rule
	if path != "" {
		if fileRules, err = schema.LoadFile(path); err != nil {
			return fail(err)
		}
	}
	rules := schema.Merge(fileRules, inline)
	if len(rules) == 0 { // an empty or truncated schema must not wave the app through
		return fail(fmt.Errorf("%s: schema has no rules", path))
	}
```

(`fail` prints `envbouncer: <err>` and returns exit 2. `main.go` already imports `errors`, `fmt`, `os`.)

`internal/check/report.go`, in `WriteText`:

```go
		nameW, typeW = max(nameW, len([]rune(names[i]))), max(typeW, len([]rune(types[i])))
	}
```

and later `fmt.Fprintf(w, "  %-*s  %-*s  %s\n", nameW, names[i], typeW, types[i], p.Message)`.

`internal/schema/validate.go` (imports `unicode/utf8` already):

```go
	case "json":
		if !json.Valid([]byte(v)) {
			return "not valid JSON"
		}
```

`internal/schema/guess.go`:

```go
	if strings.EqualFold(value, "true") || strings.EqualFold(value, "false") {
		return "bool", false
	}
```

`foldASCII(s string) string` exists in `internal/schema/validate.go` (lowercases A–Z byte-wise).

`README.md`, ".env files" section: `` `$(...)` and backticks are kept literally and never run. ``

## Commands you will need

| Purpose | Command | Expected |
|---|---|---|
| Build / vet | `go build ./... && go vet ./...` | exit 0 |
| Format | `gofmt -l .` | prints nothing |
| Tests | `go test ./...` | all `ok` |

## Scope

**In scope**: `cmd/envbouncer/main.go`, `cmd/envbouncer/main_test.go`,
`internal/check/report.go`, `internal/check/report_test.go`,
`internal/schema/validate.go`, `internal/schema/validate_test.go`,
`internal/schema/guess.go`, `internal/schema/guess_test.go`, `README.md`
(sentences in step 6 only).

**Out of scope**: `internal/schema/file.go` (`LoadFile` keeps returning
`nil, nil` for an empty document; `TestLoadFileEmpty` pins it);
`internal/dotenv/**`.

## Git workflow

Stay on the current branch unless the operator says otherwise. One commit per
step, conventional commits as in `git log`. Do not push.

## Steps

### Step 1: a schema file with no rules is an error, inline rules or not

In `validate()` move the check to the file itself and drop the merged one:

```go
	var fileRules []*schema.Rule
	if path != "" {
		if fileRules, err = schema.LoadFile(path); err != nil {
			return fail(err)
		}
		if len(fileRules) == 0 { // an empty or truncated schema must not wave the app through, inline rules or not
			return fail(fmt.Errorf("%s: schema has no rules", path))
		}
	}
	rules := schema.Merge(fileRules, inline)
```

(With no path there is at least one inline rule, so `rules` cannot be empty.)
In `TestCheckUsageErrors` (`main_test.go`) add `{"-s", "empty.yaml", "A?: string"}`
to the args list that expects exit 2 (`empty.yaml` is already written there).

**Verify**: `go test ./cmd/envbouncer/ -run TestCheck` → `ok`

### Step 2: discovery stops on an unexpected stat error

Replace the loop body:

```go
			_, err := os.Stat(n)
			if err == nil {
				path = n
				break
			}
			if !errors.Is(err, fs.ErrNotExist) { // unreadable candidate: do not fall through to a lower-priority schema
				return fail(fmt.Errorf("%s: cannot access schema", n))
			}
```

Add `"io/fs"` to the imports. Add a unix-only test to
`cmd/envbouncer/exec_test.go` (that file has `//go:build unix`), using the
helpers from `main_test.go` (`setup`, `write`, `runT`):

```go
func TestSchemaDiscoveryStopsOnBrokenCandidate(t *testing.T) {
	setup(t)
	if err := os.Symlink("env.schema.yaml", "env.schema.yaml"); err != nil { // self-loop: stat fails with ELOOP
		t.Skip(err)
	}
	write(t, "env.schema.yml", "A?: string\n")
	if code, _, errs := runT(t); code != 2 || !strings.Contains(errs, "env.schema.yaml: cannot access schema") {
		t.Errorf("%d %q", code, errs)
	}
}
```

(`cmd/envbouncer/exec_test.go` is therefore also in scope for this step; add
missing imports.)

**Verify**: `go test ./cmd/envbouncer/ -run 'TestSchemaDiscovery|TestCheck'` → `ok`

### Step 3: cap the padded column widths

In `WriteText`, after the loop that computes `nameW, typeW`, add:

```go
	const maxCol = 40 // longer cells overflow their column instead of padding every row
	nameW, typeW = min(nameW, maxCol), min(typeW, maxCol)
```

Add to `report_test.go` a test: a report with two problems, one whose `Var`
is 5,000 `A`s and one `Var: "B"`, both `Kind: KindInvalid`; assert the output
of `WriteText` (into a `strings.Builder`, `color=false`) is shorter than
6,000 bytes. Model the call on `TestWriteTextSmall`.

**Verify**: `go test ./internal/check/` → `ok`. Existing golden-output tests
must still pass unchanged (their names are shorter than 40).

### Step 4: `json` requires valid UTF-8

```go
	case "json":
		if !utf8.ValidString(v) || !json.Valid([]byte(v)) {
			return "not valid JSON"
		}
```

Add to `TestValidate`: `{"X: json", "[\"\xff\"]", "not valid JSON"},`

**Verify**: `go test ./internal/schema/ -run TestValidate` → `ok`

### Step 5: `Guess` folds ASCII only for `bool`

```go
	if f := foldASCII(value); f == "true" || f == "false" {
		return "bool", false
	}
```

Remove nothing else. Add to `TestGuess` (rows `{name, v, typ string; opt bool}`):
`{"X", "fal\u017fe", "string", false},`

**Verify**: `go test ./internal/schema/ -run TestGuess` → `ok`;
`rg -n EqualFold internal/schema/guess.go` → only the `PORT` name-word line remains.

### Step 6: README

- ".env files": replace `` `$(...)` and backticks are kept literally and never run. `` with `` `$(...)` and backticks are never run; they stay in the value as text (a `$VAR` inside them is still expanded). ``
- CLI flag table, `-s` row: change `A schema with no rules: exit 2.` to `A schema file with no rules: exit 2, even when inline rules are given. A candidate that exists but cannot be accessed: exit 2.`
- Types table, `json` row: `valid JSON` → `valid JSON in valid UTF-8`.

**Verify**: `go build ./... && go vet ./... && gofmt -l . && go test ./...` → clean, all `ok`.

## Done criteria

- [ ] build, vet, gofmt clean; `go test ./...` passes
- [ ] `rg -n "len\(rules\) == 0" cmd/envbouncer/main.go` → no matches; `rg -n "len\(fileRules\) == 0" cmd/envbouncer/main.go` → 1 match
- [ ] only in-scope files changed
- [ ] `plans/README.md` status row updated

## STOP conditions

- An excerpt above does not match the live code.
- An existing golden text-output test changes after step 3.
- A test relies on an empty schema file combined with inline rules passing (report it; do not weaken step 1).

## Maintenance notes

- `maxCol` only limits padding; nothing is truncated, so long names still print in full.
- If schema discovery ever gains more candidates, keep the "only ErrNotExist continues" rule.
