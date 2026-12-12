# Plan 005: Nothing passes unvalidated, and what was validated is what the app gets

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving to the
> next step. If anything in the "STOP conditions" section occurs, stop and
> report — do not improvise. When done, update the status row for this plan
> in `plans/README.md` — unless a reviewer dispatched you and told you they
> maintain the index.
>
> **Drift check (run first)**: `git diff --stat a22ce38..HEAD -- cmd/envbouncer internal/check/run.go internal/dotenv README.md`
> If an in-scope file changed since this plan was written, compare the
> "Current state" excerpts against the live code before proceeding; on a
> mismatch in an excerpt, treat it as a STOP condition. (Plan 004 changes one
> condition near `r.Default` in `internal/check/run.go` and plan 006 changes its
> enum-normalize loop; neither overlaps the hunks below.)

## Status

- **Priority**: P1
- **Effort**: S–M
- **Risk**: LOW–MED (step 1 turns a previously "ok" run with an empty schema into exit 2; step 3 lowers the `*_FILE` size cap)
- **Depends on**: none
- **Category**: bug / security
- **Planned at**: commit `a22ce38`, 2026-12-12

## Why this matters

envbouncer exists so that "a container with bad config never starts". Six
defects break that promise or its mirror image ("the value that was validated
is the value the app reads"):

1. **Fail-open on an empty schema.** A schema file that is empty, only
   comments, only `$schema:`, or truncated/mis-mounted loads as zero rules.
   The run prints `envbouncer: ok (0 vars checked)`, exits 0 and execs the app.
2. **Env entries without `=`.** `execve` allows an env entry like `PORT`
   (no `=`). envbouncer reads it as `PORT=""`, last entry wins; libc `getenv`
   in the app ignores it. With env `[PORT=abc, PORT]` and rule `PORT?: port`
   envbouncer validates `""` (missing, optional → ok) while the app reads `abc`.
3. **`*_FILE` content between 128 KiB and 1 MiB.** Validation passes, then
   `execve` fails with `argument list too long` (exit 126): Linux caps one
   `NAME=value` string at 128 KiB. The documented 1 MiB can never be delivered.
4. **`X_FILE` path is printed.** A common mistake is putting the secret itself
   into `X_FILE`; the "cannot read" message then prints it whole.
5. **Empty `*_FILE` content changes the child env without validation.** For
   `X?: string` and an empty file, the app gets `X=` (set, empty) and `X_FILE`
   removed, although nothing was validated.
6. **`.env` lines with an invalid key bypass the total-size cap.** Their values
   are still expanded (up to 1 MiB each) but not counted, so a 2 MiB file with
   one large var and many `1=$A` lines burns tens of seconds of CPU
   (`--env-file`, `init --from`).

Plus two one-liners in `init`: it drafts rules for envbouncer's own
`ENVBOUNCER_*` vars, and ignores a failed write to stdout.

## Current state

Go 1.26, module `github.com/kosovojs/envbouncer`.

- `cmd/envbouncer/main.go` — `validate()`: loads rules, builds the env map, runs checks, prints.
- `cmd/envbouncer/exec_unix.go` — `childEnv()`: builds the env passed to `syscall.Exec`.
- `cmd/envbouncer/init.go` — `runInit()`.
- `internal/check/run.go` — `readFile()` and the `*_FILE` branch of `Run()`.
- `internal/dotenv/dotenv.go` — `Parse()`.

`main.go:157-163` and `main.go:182-187`:

```go
	var fileRules []*schema.Rule
	if path != "" {
		if fileRules, err = schema.LoadFile(path); err != nil {
			return fail(err)
		}
	}
	rules := schema.Merge(fileRules, inline)
```

```go
	} else {
		for _, kv := range os.Environ() {
			k, v, _ := strings.Cut(kv, "=")
			env[k] = v
		}
	}
```

(`fail` is the local helper that prints `envbouncer: <err>` and returns exit 2.
When `rules` is empty, `path` is always non-empty: with no inline rules a
schema path is required earlier in the function.)

`exec_unix.go:59-63`:

```go
	for _, kv := range environ {
		k, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(k, "ENVBOUNCER_") || slices.Contains(unset, k) {
			continue
		}
```

`run.go:22-47`:

```go
const maxFile = 1 << 20

// readFile reads path (max 1 MiB), strips one trailing newline. Returns an error message built without OS error text.
func readFile(name, path string) (content, errMsg string) {
	// ponytail: a FIFO/tty path with no writer blocks here; docker stop still works via the SIGTERM handler. Add O_NONBLOCK + regular-file check if it bites (breaks <(cmd)).
	f, err := os.Open(path)
	if err != nil {
		return "", "cannot read " + name + " " + strconv.Quote(path)
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxFile+1))
	if err != nil {
		return "", "cannot read " + name + " " + strconv.Quote(path)
	}
	if len(b) > maxFile {
		return "", name + " " + strconv.Quote(path) + " is larger than 1 MiB"
	}
	if bytes.IndexByte(b, 0) >= 0 {
		return "", "file contains NUL byte"
	}
	s := strings.TrimSuffix(string(b), "\n")
	if len(s) < len(b) {
		s = strings.TrimSuffix(s, "\r")
	}
	return s, ""
}
```

`run.go:70-78` (inside `Run`, `x` is the var name):

```go
			content, msg := readFile(x+"_FILE", path)
			if msg != "" {
				fail(KindFileUnreadable, msg, nil)
				continue
			}
			v, present, fromFile = content, true, true
			res.Set[x] = content
			res.Unset = append(res.Unset, x+"_FILE")
		}
```

`dotenv.go:240-249`:

```go
		if key == "" || !isStart(key[0]) || nameRun(key, 0) != len(key) {
			findings = append(findings, Finding{key, start, "bad-key"})
		} else {
			total += len(val)
			if len(val) > maxValue || total > maxTotal {
				return fail(errTooLarge)
			}
			entries = append(entries, Entry{key, val, start})
			vars[key] = val
		}
```

`init.go:55-65` and `init.go:100-103`:

```go
		for _, e := range os.Environ() {
			k, v, _ := strings.Cut(e, "=")
			if !schema.ValidName(k) {
				continue
			}
			if prefix != "" && !strings.HasPrefix(k, prefix) ||
				prefix == "" && (slices.Contains(envNoise, k) || strings.HasPrefix(k, "LC_")) {
				continue
			}
```

```go
	if out == "" {
		io.WriteString(stdout, b.String())
		return 0
	}
```

Conventions: CLI errors are one line `envbouncer: <message>` on stderr, exit 2.
Problem messages never contain values or file content. Tests are table tests;
`cmd/envbouncer/main_test.go` uses `setup(t)`, `write(t, name, body)` and
`runT(t, args...) (code, stdout, stderr)`.

## Commands you will need

| Purpose | Command | Expected on success |
|---|---|---|
| Build | `go build ./...` | exit 0 |
| Vet | `go vet ./...` | exit 0 |
| Format check | `gofmt -l .` | prints nothing |
| Tests | `go test ./...` | all `ok` |

## Scope

**In scope**:
- `cmd/envbouncer/main.go`, `exec_unix.go`, `init.go`
- `internal/check/run.go` (only `maxFile`, `readFile`, and the `*_FILE` branch shown above)
- `internal/dotenv/dotenv.go`
- Tests: `cmd/envbouncer/main_test.go`, `exec_test.go`, `init_test.go`, `internal/check/run_test.go`, `internal/dotenv/dotenv_test.go`; `e2e/image.sh` only for an expectation string this plan breaks
- `README.md` — only the sentences named in step 7

**Out of scope**:
- `internal/schema/file.go`: `LoadFile` keeps returning `nil, nil` for an empty document (`TestLoadFileEmpty` pins it). The zero-rules check belongs in `validate()`, where inline rules are known.
- Signal handling, `-h` handling, `--warn-only` semantics, `ENVBOUNCER_*` env-var overrides: considered, by design or negligible (see `plans/README.md`).
- The FIFO-blocks-`readFile` `ponytail:` comment: keep it.
- `docs/superpowers/**`: historical design docs, not updated.

## Git workflow

- Branch: `improve/fail-closed`
- Commit per step; conventional commits as in `git log`, e.g. `fix(exec): exit 127 for empty, . and .. command names`.
- Do NOT push or open a PR unless the operator instructed it.

## Steps

### Step 1: a schema with zero rules is an error (exit 2)

In `main.go` `validate()`, right after `rules := schema.Merge(fileRules, inline)`:

```go
	if len(rules) == 0 { // an empty or truncated schema must not wave the app through
		return fail(fmt.Errorf("%s: schema has no rules", path))
	}
```

Tests in `main_test.go`: in `TestCheckUsageErrors`, before the `for` loop add
`write(t, "empty.yaml", "")` and `write(t, "meta.yaml", "$schema: x\n# nothing\n")`,
and add `{"-s", "empty.yaml"}, {"-s", "meta.yaml"}` to the args list (the loop
asserts exit 2 and empty stdout).

**Verify**: `go test ./cmd/envbouncer/ -run TestCheck` → `ok`. If another
existing test relied on an empty schema passing, change it to expect exit 2.

### Step 2: ignore env entries without `=` everywhere

`main.go` env loop becomes:

```go
		for _, kv := range os.Environ() {
			if k, v, ok := strings.Cut(kv, "="); ok { // no "=": invisible to getenv in the app, so not a value
				env[k] = v
			}
		}
```

`exec_unix.go` `childEnv` loop head becomes:

```go
	for _, kv := range environ {
		k, _, ok := strings.Cut(kv, "=")
		if !ok || strings.HasPrefix(k, "ENVBOUNCER_") || slices.Contains(unset, k) {
			continue
		}
```

Update the `childEnv` doc comment to mention it drops entries without `=`.
Add a unit test `TestChildEnvDropsMalformed` in `exec_test.go` (it has the
`//go:build unix` constraint of that file; keep the new test in the same file):

```go
func TestChildEnvDropsMalformed(t *testing.T) {
	got := childEnv([]string{"A=1", "PORT", "ENVBOUNCER_SCHEMA=x", "B=2"}, map[string]string{"PORT": "80"}, nil)
	if want := []string{"A=1", "B=2", "PORT=80"}; !slices.Equal(got, want) {
		t.Errorf("got %q", got)
	}
}
```

(add `slices` to the imports of `exec_test.go` if missing).

**Verify**: `go test ./cmd/envbouncer/ -run 'TestChildEnv|TestExec'` → `ok`

### Step 3: `readFile` — kernel-sized cap, no path in messages

In `run.go` replace the `maxFile` const and `readFile` with:

```go
// maxEnvString: Linux refuses one "NAME=value" env string of 128 KiB or more (MAX_ARG_STRLEN),
// so larger file content could pass validation and then fail execve with E2BIG.
const maxEnvString = 128 << 10

// readFile reads the file named by x_FILE, strips one trailing newline. The error message is built
// without OS error text and without the path: X_FILE sometimes holds the secret itself by mistake.
func readFile(x, path string) (content, errMsg string) {
	// ponytail: a FIFO/tty path with no writer blocks here; docker stop still works via the SIGTERM handler. Add O_NONBLOCK + regular-file check if it bites (breaks <(cmd)).
	limit := maxEnvString - len(x) - 2 // "x=" + content + NUL
	f, err := os.Open(path)
	if err != nil {
		return "", "cannot read the file named by " + x + "_FILE"
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	if err != nil {
		return "", "cannot read the file named by " + x + "_FILE"
	}
	if len(b) > limit {
		return "", "the file named by " + x + "_FILE is too large for an environment variable (128 KiB)"
	}
	if bytes.IndexByte(b, 0) >= 0 {
		return "", "file contains NUL byte"
	}
	s := strings.TrimSuffix(string(b), "\n")
	if len(s) < len(b) {
		s = strings.TrimSuffix(s, "\r")
	}
	return s, ""
}
```

Change the call site from `readFile(x+"_FILE", path)` to `readFile(x, path)`.
Remove the `strconv` import from `run.go` only if the compiler says it is
unused (it is still used by the normalize block).

Update `TestRunResolveFiles` in `run_test.go`:
- `big` fixture: `strings.Repeat("a", 128<<10)`; `exact` fixture: `strings.Repeat("a", 128<<10-3)` (var name `X`: limit = 131072 − 1 − 2 = 131069).
- rows `unreadable` and `directory`: message `cannot read the file named by X_FILE`.
- row `too big`: message `the file named by X_FILE is too large for an environment variable (128 KiB)`.
- row `exactly 1 MiB`: rename to `exactly at limit`, expected `Set` value `strings.Repeat("a", 128<<10-3)`.

**Verify**: `go test ./internal/check/` → `ok`;
`rg -n "strconv.Quote\(path\)" internal/check/run.go` → no matches.

### Step 4: empty `*_FILE` content does not touch the child env

In `Run`, replace the three lines after the `msg != ""` block with:

```go
			v, present, fromFile = content, true, true
			if content != "" || r.AllowEmpty { // an empty file resolves nothing: X and X_FILE pass through as they were
				res.Set[x] = content
				res.Unset = append(res.Unset, x+"_FILE")
			}
```

Update the `empty file` row of `TestRunResolveFiles`: expected `Set` is
`map[string]string{}` and `Unset` is `nil` (the problem stays
`{Kind: KindMissing, Message: "empty"}`). Add a row
`{"empty file, allowEmpty", []string{"X: string(allowEmpty)"}, map[string]string{"X_FILE": empty}, Options{ResolveFiles: true}, []Problem{}, map[string]string{"X": ""}, []string{"X_FILE"}},`.

**Verify**: `go test ./internal/check/` → `ok`

### Step 5: `.env` size caps count invalid-key lines too

In `dotenv.go` replace the block shown in "Current state" with:

```go
		total += len(val) // invalid-key lines count too: their values were expanded all the same
		if len(val) > maxValue || total > maxTotal {
			return fail(errTooLarge)
		}
		if key == "" || !isStart(key[0]) || nameRun(key, 0) != len(key) {
			findings = append(findings, Finding{key, start, "bad-key"})
		} else {
			entries = append(entries, Entry{key, val, start})
			vars[key] = val
		}
```

Append to `TestParseExpansionBomb` in `dotenv_test.go`:

```go
	// invalid keys must count against the total cap as well
	in = "A=" + strings.Repeat("x", 1<<19) + "\n" + strings.Repeat("1=$A$A\n", 40)
	if _, _, err := Parse([]byte(in)); !errors.As(err, &pe) || pe.Msg != "expanded value too large" {
		t.Errorf("bad-key total cap: err = %v", err)
	}
```

**Verify**: `go test ./internal/dotenv/` → `ok`

### Step 6: `init` one-liners

In `init.go`:
- Extend the skip condition so `ENVBOUNCER_*` is never drafted:

```go
			if !schema.ValidName(k) || strings.HasPrefix(k, "ENVBOUNCER_") {
				continue
			}
```

- Replace the stdout branch with:

```go
	if out == "" {
		if _, err := io.WriteString(stdout, b.String()); err != nil {
			return fail(err)
		}
		return 0
	}
```

Add to `init_test.go` (model on the existing `--from-env` test there): with
`t.Setenv("ENVBOUNCER_SCHEMA", "x")` and `--from-env --prefix ENVB`, stdout
contains no `ENVBOUNCER_SCHEMA` line.

**Verify**: `go test ./cmd/envbouncer/ -run TestInit` → `ok`

### Step 7: README sentences

- CLI flag table, `-s` row: after `Nothing found: exit 2.` add ` A schema with no rules: exit 2.`
- "`*_FILE` resolution" section: `(max 1 MiB)` → `(max 128 KiB, the kernel limit for one environment variable)`; `An unreadable file is an error that names the path.` → `An unreadable file is an error that names the variable, never the path.`; append to the "Only a successful resolution changes the child env" bullet: ` An empty file is not a resolution (unless `allowEmpty`).`
- "Docker" section, after the paragraph that starts `` `distroless/static:nonroot` runs as ``: add one sentence: `` `ENV ENVBOUNCER_SCHEMA=…` and `ENVBOUNCER_WARN_ONLY` can be overridden with `docker run -e`; to pin them, put `-s FILE` and `--warn-only=false` in the `ENTRYPOINT` (flags win over env vars). ``
- "`.env` files" section, the sentence ending `all expanded values together at most 16 MiB.`: insert ` (lines with an invalid key count too)` before its final full stop.

**Verify**: `go test ./...` → all `ok`; `gofmt -l .` prints nothing. Then
`rg -n "cannot read|1 MiB|0 vars|nope" e2e/image.sh` and update any expectation
string broken by steps 1 and 3. Known one: the `check "resolve-files unreadable"` line expects the
substring `/run/secrets/nope`; change that expected substring to `cannot read the file named by API_KEY_FILE`.

## Test plan

Covered per step: `TestCheckUsageErrors` (+2 args), `TestChildEnvDropsMalformed`
(new), `TestRunResolveFiles` (rows edited + 1 new), `TestParseExpansionBomb`
(+1 case), one `init` assertion.

## Done criteria

- [ ] `go build ./... && go vet ./...` exit 0; `gofmt -l .` prints nothing
- [ ] `go test ./...` passes
- [ ] `rg -n "1 << 20|1 MiB" internal/check/run.go` → no matches
- [ ] `rg -n "schema has no rules" cmd/envbouncer/main.go` → 1 match
- [ ] `git status --short` shows only in-scope files
- [ ] `plans/README.md` status row updated

## STOP conditions

- An excerpt in "Current state" does not match the file.
- An existing exec test (`TestExec*`) starts failing after step 2 or 3 for a reason you cannot trace to a message string or the new size cap.
- Step 1 breaks a test that deliberately validates with an empty schema *and* inline rules — that combination must keep working (rules are non-empty); if it fails, the check was placed before `Merge`.

## Maintenance notes

- `maxEnvString` is the Linux per-string limit. The *total* env + argv size limit (`ARG_MAX`, stack-dependent) is not checked; exceeding it still gives `ok` followed by exit 126 with `argument list too long`. Deliberately left: it needs megabytes of env.
- On Windows `check` mode the same 128 KiB cap now applies to `*_FILE`; harmless (Windows caps a var at 32 KiB).
- Reviewer: confirm no message in `readFile` includes `path`, and that `Set`/`Unset` are only recorded in the two places (`*_FILE` success, normalize).
