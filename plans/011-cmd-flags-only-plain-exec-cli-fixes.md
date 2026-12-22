# Plan 011: `cmd/envbouncer` — configuration by flags only, plain `execve`, CLI fixes

> **Executor instructions**: Follow the steps in order. Do NOT run `go test`
> or `go build` (this package will not compile until plan 012 merges plans 009
> and 010; maintainer rule: tests run once, in plan 012). Do not install
> anything. If a STOP condition occurs, stop and report. The dispatcher
> maintains `plans/README.md`; do not edit it.
>
> **Drift check (run first)**: `git diff --stat a520131..HEAD -- cmd e2e`
> must print nothing. If it prints files, compare the excerpts below with the
> live code; on a mismatch, STOP.

## Status

- **Priority**: P1
- **Effort**: M
- **Risk**: MED (CLI surface changes; no backwards compatibility is wanted)
- **Depends on**: none to write. Compiles only together with 009 and 010 (plan 012).
- **Category**: bug / security / tech-debt / dx
- **Planned at**: commit `a520131`, 2026-12-19
- **Executor**: sonnet (every edit is specified)

## Why this matters

- `--env-file "$UNSET"` (empty string) silently validates the process
  environment instead of the file and reports `ok`. `-s "$UNSET"` with inline
  rules silently skips the schema file. Both are fail-open.
- `ENVBOUNCER_SCHEMA`, `ENVBOUNCER_WARN_ONLY` and `ENVBOUNCER_RESOLVE_FILES`
  let `docker run -e` switch off enforcement or swap the schema of an image,
  and they are the reason for the prefix-stripping in the child env, a second
  boolean parser path, and help failing on a bad value. Flags in `ENTRYPOINT`
  do the same job in one place.
- `init --from-env --prefix TYPO -o env.schema.yaml --force` overwrites a good
  schema with an empty one that `check` then rejects.
- Theatre: a signal handler whose only effect is exit code 143 instead of 2,
  three `tty_*.go` files with raw ioctls for one bold line, a hand-rolled
  child-env builder, a dangling-symlink special case in schema discovery.
- CLI rough edges: `-h` prints to stderr, no `--version`, `version junk` exits 0,
  two different `init` synopses.

## Interfaces provided by plans 009 and 010 (code against these; do not edit those packages)

```go
// package check
type Options struct{ ResolveFiles, Normalize bool }           // no Hide field any more
func WriteText(w io.Writer, rep Report, schemaPath string)     // no color parameter any more
// check.Run, check.Result{Problems, Checked, Set, Unset}, check.Report, check.Problem
// (no Default field), check.WriteJSON, check.KindDuplicate, check.KindBadKey: as before

// package dotenv
type Entry struct{ Key, Value string; Line int }               // no Expanded field
type Finding struct{ Key string; Line int; BadKey bool }       // Key == "" when BadKey; no Kind field
```

`schema.Inline`, `schema.LoadFile`, `schema.Merge`, `schema.Guess`,
`schema.ValidName` are unchanged. `schema.ParseBool` is no longer needed here.

## Current state

- `cmd/envbouncer/main.go` (250 lines): `usage`, `options`, `run`, `runCheck`,
  `envBool`, `parseCheck`, `validate`, `readLimited`, `loadDotenv`.
- `cmd/envbouncer/exec_unix.go` (95 lines): `execMode`, `childEnv`, `pathHas`.
- `cmd/envbouncer/exec_other.go`: stub for non-unix. Leave as is.
- `cmd/envbouncer/init.go` (125 lines): `runInit`.
- `cmd/envbouncer/tty_linux.go`, `tty_darwin.go`, `tty_other.go`: `isTerminal`.
- `e2e/image.sh`: docker black-box script (not run by you).

## Scope

**In scope**: every file in `cmd/envbouncer/`, `e2e/image.sh`.

**Out of scope**: `internal/`, `README.md` (plan 012), `Dockerfile`,
`.github/`, `plans/`. Keep unchanged: the `LookPath` handling and exit codes
126/127 in `execMode`, `pathHas`, the interleaved flag/rule loop in
`parseCheck`, `readLimited` and its 16 MiB cap, `envNoise`.

## Git workflow

- Work on the branch/worktree you were given (expected name `improve/011-cmd`).
- One commit per step. Style from `git log`: `fix(init): --from-env skips entries without '='`.
- Do not push.

## Steps

### Step 1: `main.go` — flags only, empty values rejected, help on stdout, `--version`

1. One synopsis. Replace the `usage` constant:

```go
const initUsage = "envbouncer init (--from FILE | --from-env [--prefix P]) [-o FILE [--force]]"

const usage = `usage:
  envbouncer [check] [flags] [RULE...] [-- CMD [ARGS...]]
  ` + initUsage + `
  envbouncer version
`
```

2. `run`: the version case becomes

```go
		case "version", "--version":
			if len(args) > 1 {
				fmt.Fprintf(stderr, "envbouncer: %s takes no arguments\n", args[0])
				return 2
			}
			fmt.Fprintf(stdout, "envbouncer %s\n", version)
			return 0
```

3. `runCheck`: call `parseCheck(args, stdout)`. On an error other than
   `flag.ErrHelp` print two lines: `envbouncer: <err>` and
   `run 'envbouncer -h' for usage`.

4. Delete `envBool`. In `parseCheck`:
   - delete the two `envBool` calls and the `def := os.Getenv("ENVBOUNCER_SCHEMA")` line;
   - string/bool defaults become `""` / `false`; flag descriptions lose the
     `(default $ENVBOUNCER_…)` text (`-s`: `"schema file (default ./env.schema.yaml|yml|json)"`);
   - the parameter is named `stdout`; help is written there
     (`fmt.Fprint(stdout, usage)`, `fs.SetOutput(stdout)`, `fs.PrintDefaults()`);
   - after the parse loop, before the `--format` check, add:

```go
	var empty string
	fs.Visit(func(f *flag.Flag) {
		if (f.Name == "s" || f.Name == "schema" || f.Name == "env-file") && f.Value.String() == "" {
			empty = f.Name
		}
	})
	if empty != "" {
		return o, fmt.Errorf("-%s: empty file name", empty)
	}
```

5. `validate`, schema discovery: replace the body of the `for _, n := range …` loop with

```go
			if _, err := os.Lstat(n); err == nil { // a broken candidate is picked and fails in LoadFile, not skipped
				path = n
				break
			}
```
   and change the "no schema" text to
   `no schema: use -s FILE, ./env.schema.yaml, or inline rules`.

6. `validate`, env loading: delete the `hide` map. The `.env` branch becomes

```go
		for _, e := range entries {
			env[e.Key] = e.Value
		}
		for _, f := range findings {
			kind, msg := check.KindDuplicate, "duplicate key"
			if f.BadKey {
				kind, msg = check.KindBadKey, "invalid key name"
			}
			problems = append(problems, check.Problem{Var: f.Key, Kind: kind, Message: msg, Source: o.envFile, Line: f.Line})
		}
```
   and the call becomes `check.Run(rules, env, check.Options{ResolveFiles: o.resolveFiles, Normalize: o.normalize})`.

7. `validate`, output: the text branch becomes `check.WriteText(stderr, rep, path)`
   (delete the `isFile`/`NO_COLOR` lines).

8. Delete `tty_linux.go`, `tty_darwin.go`, `tty_other.go` (`git rm`).

**Verify**: `rg -n 'ENVBOUNCER_|envBool|isTerminal|NO_COLOR|hide|Lstat\(n\); lerr' cmd/envbouncer --glob '!*_test.go'` → no matches. `gofmt -l cmd` → no output.

### Step 2: `exec_unix.go` — plain exec

- Delete the three signal lines (`ch := make…`, `signal.Notify…`, `go func…`),
  their comment, and `signal.Reset()`.
- Delete `childEnv`. After a successful `validate`:

```go
	for _, k := range res.Unset {
		os.Unsetenv(k)
	}
	for k, v := range res.Set {
		if err := os.Setenv(k, v); err != nil {
			fmt.Fprintf(stderr, "envbouncer: %s: %v\n", k, err)
			return 126
		}
	}
	err = syscall.Exec(path, o.cmd, os.Environ()) // returns only on error
```
- Remove the now-unused imports (`maps`, `os/signal`, `slices`).

**Verify**: `rg -n 'signal|childEnv|ENVBOUNCER_' cmd/envbouncer/exec_unix.go` → no matches.

### Step 3: `init.go`

- Help: `fmt.Fprintln(stdout, "usage: "+initUsage)`, `fs.SetOutput(stdout)`.
- In the `--from-env` loop remove `|| strings.HasPrefix(k, "ENVBOUNCER_")`.
- After `vars` is filled (before `var b strings.Builder`):

```go
	if len(vars) == 0 {
		return fail(errors.New("init: no variables found"))
	}
```

### Step 4: `e2e/image.sh`

- Lines 85–86: pass `-s /s/env.schema.yaml` after `"$IMAGE"` instead of
  `-e ENVBOUNCER_SCHEMA=…`; rename the checks `schema via -s ok` / `schema via -s invalid`.
- Line 88: `check "schema missing file" 2 "" "$IMAGE" -s /nope.yaml`.
- Delete line 95 (`resolve-files via env var`).
- Delete lines 114–116 (the `ENVBOUNCER_* stripped from child` check and its `refute`).

### Step 5: tests (write, do not run)

`main_test.go`:
- `setup`: remove the `ENVBOUNCER_*` loop and fix its comment.
- `TestCheckSchemaSources`: remove the `ENVBOUNCER_SCHEMA` block and the
  `-s beats env var` assertion's dependence on it (keep a plain `-s` assertion).
- `TestCheckUsageErrors`: `-h` output is now in stdout; the `no schema` text
  changed; delete the `ENVBOUNCER_WARN_ONLY=banana` case; exit-2 errors now have
  the extra `run 'envbouncer -h' for usage` line (rows comparing the full
  stderr must include it). Add rows expecting exit 2: `{"-s", ""}`,
  `{"--env-file", "", "A?: string"}`, `{"version", "x"}`.
- `TestCheckWarnOnly`, `TestCheckEnvFileResolveRelative`: delete the
  `ENVBOUNCER_WARN_ONLY` / `ENVBOUNCER_RESOLVE_FILES` parts.
- Delete `TestCheckEnvFileExpansionHidden`, `TestIsTerminal`, `TestDotenvKindsMatchCheck`.
- `TestVersion`: also assert `--version` prints the same.
- `TestHelpUsage`: read stdout; expect the new `init` synopsis (`initUsage`).
- Any expected `value hidden (…): ` text → `value hidden: `. Any inline rule
  `enum(…, ci)` → `enum(…, ci=true)`; any rule using `default=` → remove the option.

`exec_test.go`:
- Delete the table rows `ENVBOUNCER_ removed` and `ENVBOUNCER_ not re-added via Set`.
- Row `no normalize by default` and the normalize rows: `enum(debug, info, ci)` → `enum(debug, info, ci=true)`.
- Delete `TestExecSignalDuringValidation`, `TestChildEnvDropsMalformed`.
- `TestSchemaDiscoveryStopsOnDanglingSymlink` / `…OnBrokenCandidate`: still
  exit 2, but assert only the exit code and that the candidate's file name is
  in stderr (the wording now comes from `schema.LoadFile`).

`init_test.go`:
- `TestInitFromEnv`: delete the `ENVBOUNCER_SCHEMA` block; add
  `runT(t, "init", "--from-env", "--prefix", "NO_SUCH_PREFIX_")` → exit 2.

**Verify**: `gofmt -l cmd` → no output; `rg -n 'ENVBOUNCER_(SCHEMA|WARN_ONLY|RESOLVE_FILES)' cmd e2e` → no matches.

## Done criteria

- [ ] `gofmt -l cmd` prints nothing
- [ ] `ls cmd/envbouncer/tty_*.go` → no such file
- [ ] `rg -n 'ENVBOUNCER_' cmd e2e` → no matches (the string `ENVBOUNCER_TEST_…` in other packages is not yours)
- [ ] `git status --short` lists only in-scope files
- [ ] `go test` and `go build` were not run

## STOP conditions

- The drift check prints files and the excerpts no longer match.
- An edit seems to need a change under `internal/`.
- A test not listed above depends on removed behaviour and it is unclear
  whether to delete or rewrite it: list it in your report instead of guessing.

## Maintenance notes

- Reviewer: (1) nothing may run between `validate` and `syscall.Exec` except
  the `Setenv`/`Unsetenv` loops; (2) entries of `os.Environ()` without `=` are
  now passed through to the app untouched, as any wrapper does;
  (3) without the handler, SIGTERM during validation as PID 1 exits 2 via the
  Go runtime instead of 143. Validation takes milliseconds; the one blocking
  case is a `*_FILE` pointing at a FIFO.
- Behaviour deliberately lost: the three `ENVBOUNCER_*` settings and their
  removal from the child env, colour, exit 143 on SIGTERM, the dedicated
  dangling-symlink message.
