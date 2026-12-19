# Plan 012: merge 009–011, make the build and tests green, bring README in line

> **Executor instructions**: This is the only plan that runs `go build`,
> `go vet` and `go test`. Follow the steps in order. If a STOP condition
> occurs, stop and report. Update the status rows in `plans/README.md` at the end.

## Status

- **Priority**: P1
- **Effort**: M
- **Risk**: MED
- **Depends on**: 009, 010, 011 (all three finished and reviewed)
- **Category**: tests / docs
- **Planned at**: commit `a520131`, 2026-12-19
- **Executor**: opus (failing tests need a judgment: is the test or the code wrong?)

## Why this matters

Plans 009–011 were written in parallel worktrees without compiling against
each other and without running tests. This plan joins them, runs the suite
for the first time, fixes what breaks, and rewrites the parts of `README.md`
that describe removed behaviour (the README is the user-facing specification;
left as is it would be wrong in about fifteen places).

## What 009–011 changed (the intended behaviour; tests and README must agree with this)

1. **Hidden values.** An invalid value is printed only when: not from a
   `*_FILE`; the var is not secret (`secret=true|false` wins, else the
   lowercased name contains one of `pass pwd secret token key credential auth
   private salt`); the type is not `list`/`url`/`postgres-url`/`mysql-url`/
   `redis-url`/`amqp-url`; the type is not `string`/`json` unless
   `secret=false`; the value has no `@` and no `://`. Otherwise the message is
   `value hidden: <msg>`. No reasons in brackets, no partial URL display, no
   `.env` expansion rule.
2. **`default=` is gone** (option, message suffix, JSON `default` field).
3. **`required:` key of the YAML object form is gone**; use the `?` suffix.
4. **In `enum(...)` every bare word is a member.** Options there need `=`:
   `enum(debug, info, ci=true)`.
5. Removed schema errors: nesting depth, YAML anchors/aliases (aliases fail
   with a generic message), case-duplicate enum members under `ci`,
   `kind` + `exists=false`, generic options inside `of=`, `values` on a
   non-enum type, duplicate `$` keys. `ci` folds with `strings.EqualFold`.
   `path(exists)` failure text: `does not exist or is not accessible`.
6. **No `ENVBOUNCER_*` environment variables.** Schema, warn-only and
   resolve-files are flags only; nothing is stripped from the child env.
7. Empty `-s`/`--schema`/`--env-file` value → exit 2. `-h` prints to stdout.
   `--version` works; `version X` → exit 2. Exit-2 usage errors add the line
   `run 'envbouncer -h' for usage`. `init` with no variables → exit 2.
8. No colour. No SIGTERM/SIGINT handler in exec mode. The child env is
   `os.Environ()` after `Setenv`/`Unsetenv` of resolved `*_FILE` and
   normalized values.

## Commands

| Purpose | Command | Expected |
|---|---|---|
| Build | `go build ./...` | exit 0 |
| Vet | `go vet ./...` | exit 0 |
| Tests | `go test ./...` | all packages `ok` |
| Format | `gofmt -l .` | no output |
| Windows build | `GOOS=windows go build ./...` | exit 0 |
| macOS build | `GOOS=darwin go build ./...` | exit 0 |

## Scope

**In scope**: resolving merge conflicts; fixes in `cmd/`, `internal/`,
`e2e/image.sh` needed for the commands above; `README.md`; deleting
`docs/superpowers/` and `plans/001-*.md` … `plans/008-*.md`; `plans/README.md` status.

**Out of scope**: `.github/`, `Dockerfile`, new features, new flags, any
behaviour not in the list above. Do not re-add a removed check to make an old
test pass: delete or rewrite the test.

## Git workflow

- Branch `improve/simplify` from `main` at `a520131`. Merge
  `improve/009-check`, `improve/010-schema`, `improve/011-cmd` into it with
  merge commits (`git merge --no-ff`), in that order.
- Commit style from `git log`: `fix(check): …`, `test(exec): …`, `docs(readme): …`.
- Do not push and do not merge into `main`.

## Steps

### Step 1: merge

The three branches touch disjoint files, so no conflicts are expected.

**Verify**: `git log --oneline --merges -3` shows three merges; `go build ./...` → exit 0. Fix compile errors at the boundary (signatures in "What 009–011 changed" are authoritative).

### Step 2: vet, format, cross-build

**Verify**: `go vet ./...`, `gofmt -l .`, `GOOS=windows go build ./...`, `GOOS=darwin go build ./...` as in the table.

### Step 3: run the tests and fix

Run `go test ./...`. For each failure decide with the behaviour list above:
the test pins removed behaviour → delete or rewrite the test; the code
contradicts the list → fix the code. One commit per package.

**Verify**: `go test ./...` → every package `ok`. Then one real run:

```sh
go build -o /tmp/envbouncer ./cmd/envbouncer
VIS=secret PORT=80 /tmp/envbouncer 'VIS: enum(public, secret)' 'PORT: port(min=1024)'   # exit 1, shows "80", no VIS problem
PORT=8080 /tmp/envbouncer -q 'PORT: port' -- /usr/bin/env | grep -c '^PORT=8080$'       # prints 1
/tmp/envbouncer --env-file "" 'A?: int'; echo $?                                          # 2
```

### Step 4: README

Rewrite only what the behaviour list makes wrong. Keep the README's style
(short declarative sentences, tables). Places to change:

- **Docker**: the Dockerfile example uses `ENTRYPOINT ["/usr/local/bin/envbouncer", "-s", "/etc/envbouncer/env.schema.yaml", "--resolve-files", "--"]` and no `ENV ENVBOUNCER_SCHEMA`; delete the paragraph about overriding/pinning `ENVBOUNCER_*`; child env sentence: "The child env is the container env plus resolved `*_FILE` values and `--normalize` rewrites"; delete the sentence about SIGTERM/SIGINT exiting with `128+N`.
- **CLI**: flag table loses the `env var` column and the dangling-symlink sentence; delete "Flags win over their env vars…" and the boolean env var sentence; `init` synopsis; mention `--version`.
- **Rules**: examples use `ci=true`; bullet on bare flags: bare flags are `secret`, `strict`, `exists`, `db`, `allowEmpty` and are not recognised inside `enum(...)`; delete `default=V` from the first bullet and the generic options table; schema errors list loses the removed errors; object-form paragraph loses `required`, anchors and duplicate `$` keys.
- **Secrets**: replace the whole section with the five-clause rule (item 1 above) and two examples.
- **`.env` files**: delete nothing except references to expansion hiding.
- **Output**: no colour sentence; examples use `value hidden: …`; remove `(default: "30s")` and the `default` JSON field sentence.
- **Behaviour details**: delete bullets about colour, anchors, `file`/`host` not being bare flags if no longer accurate, and any other bullet contradicted by the list.

**Verify**: `rg -n 'ENVBOUNCER_|default=|required:|NO_COLOR|128\+N|value hidden \(' README.md` → no matches.

### Step 5: delete implemented plans and specs

`git rm -r docs/superpowers plans/00[1-8]-*.md`. They describe work that is
done; the code and README are the specification.

### Step 6: index

Set plans 009–012 to DONE in `plans/README.md`.

## Done criteria

- [ ] `go build ./...`, `go vet ./...`, `go test ./...` exit 0; `gofmt -l .` prints nothing
- [ ] `GOOS=windows go build ./...` and `GOOS=darwin go build ./...` exit 0
- [ ] The three commands of step 3 give the stated results
- [ ] The `rg` check of step 4 has no matches
- [ ] `fd -e go . cmd internal -E '*_test.go' -x cat | wc -l` is below 2100 (was 2389)

## STOP conditions

- A merge conflict in a non-test `.go` file (the plans were meant to be disjoint).
- A test failure that can only be fixed by restoring something 009–011 removed.
- More than ~10 test functions fail for reasons other than expected-text changes.

## Maintenance notes

- `e2e/image.sh` was edited but not run; it needs a built image. Run it once
  by hand before tagging a release.
- After this lands the next tag must be a minor bump with a note listing items
  1–8: every one is a breaking change for existing users.
