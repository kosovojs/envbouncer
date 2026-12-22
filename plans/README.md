# Implementation Plans

Fourth improve run: deep audit on 2026-12-19 against commit `a520131`, by two
independent auditors (Claude Fable 5.2 and gpt-6.3-astra, high), merged and
vetted by the first. Scope set by the maintainer: secure and bug-free, without
over-engineering or over-securing; no backwards compatibility; CI, test
coverage, docs and new features out of scope. Guiding text:
`geocoding-engine/PRINCIPLES.md` (proportionate security and robustness, no
speculative machinery, less code for the same behaviour).

Plans 001–008 (three earlier hardening rounds) are all DONE and are deleted by
plan 012. This run reverses part of them: see "Is the hardening at the right level?".

## Execution order & status

| Plan | Title | Priority | Effort | Depends on | Executor | Status |
|------|-------|----------|--------|------------|----------|--------|
| 009 | `internal/check` + `internal/dotenv`: one short rule for hiding values; `default` display, expansion taint, colour removed | P1 | M | — | opus | DONE |
| 010 | `internal/schema`: bare words in `enum` are members (bug); `default`, `required:` and dead strictness checks removed | P1 | S | — | sonnet | DONE |
| 011 | `cmd/envbouncer`: flags only (no `ENVBOUNCER_*`), empty file flags rejected, plain `execve`, `init` refuses an empty schema, help/version fixes | P1 | M | — | sonnet | DONE |
| 012 | Merge 009–011, first build and test run, fix, README, delete old plans/specs | P1 | M | 009, 010, 011 | opus | DONE |

Status values: TODO | IN PROGRESS | DONE | BLOCKED (reason) | REJECTED (reason)

## How to run them

- 009, 010, 011 touch disjoint files and run in parallel, each in its own git
  worktree on `improve/009-check`, `improve/010-schema`, `improve/011-cmd`
  (branched from `a520131`). Go needs no dependency install in a worktree.
- They agree on the cross-package interfaces written in 009 ("Interfaces after
  this plan") and repeated in 011. None of them runs `go test`; 011 cannot
  even compile alone. 012 is the first and only build-and-test run.
- After each of 009–011: one fresh-context review (opus) of the diff against
  the plan, reading code only, no test runs.

## Is the hardening at the right level? (advisor's answer)

No: too much in one place, too little in two.

- **Too much: guessing which values are safe to print.** `report.go` grew a
  URL re-assembler, four-layer percent-decoding, `@` counting, secret-name
  suffix/plural/digit rules and a `.env` expansion taint. It is theatre in the
  strict sense: each round found a way past it, and the second auditor walked
  a credential through a `bool` var in this round too. Plan 009 replaces it
  with a five-clause rule by type and name. Not perfect either (a token put in
  `PORT` is printed if it has no `@`), and deliberately so: that is a
  miswiring nobody has, and hiding every value would make the report useless
  for `PORT=80`.
- **Too much: small defences of a trusted input.** The schema is image
  content. Depth cap, anchor ban, ASCII-only folding, contradiction checks,
  the SIGTERM handler, raw-ioctl colour detection, a custom child-env builder.
  Plans 010 and 011 delete them.
- **Too little: fail-open input selection.** Empty `--env-file`/`-s` values,
  enforcement switchable by env var, `default=` that looks like a default and
  is not, `ci`/`secret` swallowed inside `enum`. Plans 010 and 011.
- **Right as it is, keep**: `LookPath` before validation, 126/127, no shell,
  `execve`; strict `int`/`bool`/`port` parsing; empty schema → exit 2;
  duplicate-variable and multi-document rejection in the loader; `*_FILE`
  conflict/NUL/size rules and path-free errors; the `.env` parser (never
  executes, never reads the process env, size caps); messages built from the
  rule, not from library errors.

Expected size: about 2390 → 2050 non-test lines, and roughly a third of the
redaction tests.

## Decisions taken for the maintainer (veto before dispatch)

1. `ENVBOUNCER_SCHEMA`, `ENVBOUNCER_WARN_ONLY`, `ENVBOUNCER_RESOLVE_FILES`
   removed (011). Cost: no `docker run -e ENVBOUNCER_WARN_ONLY=1` escape
   hatch; override the entrypoint instead.
2. URL values are no longer shown as `scheme://****@host/…`; they are hidden
   and only the reason is printed (009).
3. Names are secret by substring (`key`, `auth`, `pass`, …), so `MONKEY` and
   `AUTHOR` are hidden until `secret=false` (009).
4. `enum(a, b, ci)` now has three members; the flag is `ci=true` (010).
5. `default=` and `required:` removed (010).

## Findings considered and rejected

- URL with two ports (`redis://cache:99999:5432`) passes: the cheap fix also
  rejects legitimate multi-host PostgreSQL URLs; nobody types this.
- `*_FILE` content replaces the var before validation, so under `--warn-only`
  an invalid file value is still passed on: that is what warn-only means.
- Report write errors ignored (JSON to a full disk exits 0): needs a full disk.
- NUL bytes in a `.env` value; millions of duplicate `.env` lines using
  memory: local file the user supplies, bounded by the 16 MiB cap.
- `GODEBUG=execerrdot=0` bypasses the current-directory refusal: the deployer
  already controls `PATH`.
- FIFO as `*_FILE` blocks; total env above `ARG_MAX`: one-in-a-million.
- `pathHas`, the interleaved flag/rule loop, `--normalize`, the `.env` size
  caps, the report column cap: small, used, left alone.
- Float rounding in `number` bounds, trailing-dot hostnames, quoted email
  local parts, IPv6 zones: legal or stdlib behaviour.
- CI ordering (image pushed before e2e), unpinned actions, no release
  signatures: out of scope by maintainer decision.

## Not audited

- `go test` and `e2e/image.sh` were not run (maintainer instruction); "tests
  pass at `a520131`" is assumed. Probes ran on a binary built outside the repo, on Linux.
- Windows and macOS runtime behaviour; `.github/workflows` beyond a read.
- `https://github.com/hapibarians/cli-tool-guidelines` returned 404; general
  CLI conventions were applied instead (help on stdout, `--version`, usage
  errors exit 2 with a pointer to `-h`).
