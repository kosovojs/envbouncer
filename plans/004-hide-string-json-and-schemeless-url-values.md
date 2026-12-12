# Plan 004: Values of `string`/`json` vars and scheme-less URL-ish values are never printed

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving to the
> next step. If anything in the "STOP conditions" section occurs, stop and
> report — do not improvise. When done, update the status row for this plan
> in `plans/README.md` — unless a reviewer dispatched you and told you they
> maintain the index.
>
> **Drift check (run first)**: `git diff --stat a22ce38..HEAD -- internal/check README.md cmd/envbouncer e2e`
> If `internal/check/report.go` changed since this plan was written, compare the
> "Current state" excerpts against the live code before proceeding; on a
> mismatch, treat it as a STOP condition. (Plans 005 and 006 edit other hunks of
> `internal/check/run.go`; that is expected.)

## Status

- **Priority**: P1
- **Effort**: S
- **Risk**: LOW (output only gets more hidden; exit codes and child env do not change)
- **Depends on**: none
- **Category**: security
- **Planned at**: commit `a22ce38`, 2026-12-12

## Why this matters

envbouncer's top anti-goal is "printing a secret value anywhere". Today an
invalid value is **shown unless a heuristic recognises it as dangerous**
(secret-looking var name, parseable URL, `user:pw@host` shape). Every leak
found in the audit slipped past those heuristics, all in the same two places:

1. **`string` and `json` vars.** These are the types that hold API keys,
   service-account JSON, connection strings and bearer headers. A var named
   `API_KEYS`, `API_KEY2`, `SECRETKEY`, `PASSPHRASE`, `GOOGLE_CREDS` or
   `SENTRY_DSN` is not caught by the name word-list, so a failed
   `string(min=32)` or `json` check prints the first 60 characters.
2. **URL-ish values with no scheme.** A `postgres-url` var given a libpq
   keyword DSN (`host=… user=… password=…`) or an ADO.NET string, and any
   value that contains `://` but parses without a scheme (e.g. a command line
   containing a webhook URL), is printed in full.

The fix is to stop relying on heuristics for those two cases: `string`/`json`
values are hidden unless the schema says `secret=false`, and a URL-ish value
is shown only when a scheme was parsed. Typed values (`int`, `port`, `enum`,
`duration`, …) keep being shown: that is where the echoed value is the useful
part of the message and credentials are rare.

## Current state

Go 1.26, module `github.com/kosovojs/envbouncer`.

- `internal/check/report.go` — `redact` (what part of a value may be shown), `Describe` (builds the message for an invalid value).
- `internal/check/run.go` — `Run`: validates each rule; calls `Describe`, and appends the rule's `default=` to the message.
- `internal/check/report_test.go`, `run_test.go` — table tests pinning the messages.
- `README.md` — "Secrets" section documents the redaction rules.

`report.go:108-147`, the tail of `redact` (the URL branch runs when the rule is
URL-typed or the value contains `://`):

```go
		// no scheme: not a URL we can structure; hide anything structured, else fall through to the DSN check below
		if u.Host != "" || u.RawQuery != "" || u.Fragment != "" {
			return "", "possible credentials"
		}
	}
	if credLike(value) { // DSN-style user:pw@host
		return "", "possible credentials"
	}
	return shown, ""
}
```

`report.go:149-165`:

```go
// Describe builds the message for an invalid value: value rendering + " " + msg, or a hidden marker.
func Describe(r *schema.Rule, secret bool, value, msg string) string {
	if secret {
		return "value hidden (secret): " + msg
	}
	if r.Type == "list" {
		return msg
	}
	shown, why := redact(r, value)
	switch {
	case why == "unparseable URL" && msg == "unparseable URL":
		return "value hidden (" + why + ")"
	case why != "":
		return "value hidden (" + why + "): " + msg
	}
	return quote(shown) + " " + msg
}
```

`r.Secret` is a `*bool` on `schema.Rule`: `nil` = not written in the schema,
otherwise the explicit `secret` / `secret=false` option. The `secret` bool
passed to `Describe` is already true when the option is true, the name is
detected as secret, or the value came from a `*_FILE`.

`run.go:92-103`:

```go
		secret := fromFile || IsSecret(r)
		if msg := r.Validate(v); msg != "" {
			msg = Describe(r, secret, v, msg)
			var def *string
			if r.Default != nil && !secret {
				if shown, why := redact(r, *r.Default); why == "" {
					msg += " (default: " + quote(shown) + ")"
					def = &shown
				}
			}
			fail(KindInvalid, msg, def)
			continue
		}
```

For a `list` rule `Describe` never prints the value, but the `default=` of a
list still goes through `redact` and is printed.

Convention: messages are built from constants and the rule, never from library
error text. Tests are table tests; `report_test.go` builds rules with the
helper `rule(t, "NAME: type(...)")`.

## Commands you will need

| Purpose | Command | Expected on success |
|---|---|---|
| Build | `go build ./...` | exit 0 |
| Vet | `go vet ./...` | exit 0 |
| Format check | `gofmt -l .` | prints nothing |
| Tests | `go test ./...` | all `ok` |

## Scope

**In scope**:
- `internal/check/report.go`, `internal/check/run.go` (only the `r.Default != nil` condition)
- `internal/check/report_test.go`, `internal/check/run_test.go`
- `cmd/envbouncer/main_test.go`, `e2e/image.sh` — only expectation strings that this change breaks
- `README.md` — "Secrets" section and the sample outputs, as listed in step 4

**Out of scope**:
- `secretName` / `secretWords` (the name word-list): deliberately unchanged. With `string`/`json` hidden by default its gaps stop being leaks; widening it is recorded as not needed in `plans/README.md`.
- `credLike`: keep as is. It remains the second net for shown types (`host`, `email`, `path`, and `string(secret=false)`).
- `readFile` and its messages in `run.go` — plan 005.
- `internal/schema/**` — plan 006.

## Git workflow

- Branch: `improve/hide-by-default`
- Commit per step; conventional commits as in `git log`, e.g. `fix(check): show only scheme and host of URL values`.
- Do NOT push or open a PR unless the operator instructed it.

## Steps

### Step 1: a URL-ish value without a parsed scheme is always hidden

In `redact` (`report.go`), replace the four lines starting at the
`// no scheme:` comment (the comment and the `if … { return … }` block) with:

```go
		// no scheme: nothing in the value is known to be safe (keyword DSNs, "cmd https://…/token", "//host/…")
		return "", "possible credentials"
```

The `if credLike(value)` block below it stays (it still serves values that
never entered the URL branch).

Add rows to `TestDescribe` in `report_test.go`:

```go
		{"DB: postgres-url", false, "host=db user=app password=hunter2", "missing scheme", "value hidden (possible credentials): missing scheme"},
		{"DB: url", false, "Server=db;User Id=app;Password=hunter2;", "missing scheme", "value hidden (possible credentials): missing scheme"},
		{"C: string(secret=false)", false, "/usr/bin/curl https://h/hook/TOKENLEAK", "m", "value hidden (possible credentials): m"},
```

**Verify**: `go test ./internal/check/ -run TestDescribe` → the three new rows
pass. Other rows may fail until step 2/3; a failing row whose expected string
shows a scheme-less value of a URL-typed var must be changed to expect
`value hidden (possible credentials): <msg>`.

### Step 2: `string` and `json` values are hidden unless `secret=false`

In `Describe`, after the `r.Type == "list"` block, add:

```go
	if (r.Type == "string" || r.Type == "json") && r.Secret == nil {
		// ponytail: free-form types hold the credentials no heuristic recognises; the schema author opts in to display
		return "value hidden (set secret=false to show): " + msg
	}
```

Update existing rows in `report_test.go` and `run_test.go` that now fail
**only because** the rule is `string` or `json` with no `secret` option and the
expected text shows or classifies the value: add `secret=false` to that row's
rule and keep the expected text unchanged. Examples:
`"X: string"` → `"X: string(secret=false)"`,
`"DSN: string(min=99)"` → `"DSN: string(min=99, secret=false)"`,
`"DATABASE_DSN: string(pattern='.*')"` → `"DATABASE_DSN: string(pattern='.*', secret=false)"`.
Do not touch rows that expect `value hidden (secret): …`.

Add rows to `TestDescribe`:

```go
		{"X: string(min=99)", false, "plain-text-value", "m", "value hidden (set secret=false to show): m"},
		{"CREDS: json", false, `{"private_key":"hunter2`, "not valid JSON", "value hidden (set secret=false to show): not valid JSON"},
		{"X: string(secret=false)", false, "plain-text-value", "m", `"plain-text-value" m`},
```

**Verify**: `go test ./internal/check/` → `ok`

### Step 3: a list's `default=` is not printed

In `run.go` change the condition `if r.Default != nil && !secret {` to:

```go
			if r.Default != nil && !secret && r.Type != "list" {
```

Add a row to `TestRunDefaultRedaction` in `run_test.go`:
`{`DB: list(of=int, default="a,S3CR3T")`, "", nil},` (the test's loop validates
the value `"x"`, which fails `of=int`, so a problem is produced).

**Verify**: `go test ./internal/check/` → `ok`

### Step 4: fix remaining expectations and the README

Run `go test ./...`. For each failure in `cmd/envbouncer/*_test.go`, apply the
same rule as step 2 (add `secret=false` to the rule, or change the expected
text to the hidden form) — pick whichever keeps the test's stated intent
(read the test name). Run
`rg -n "string|json|missing scheme" e2e/image.sh` and fix any `check` line
whose expected substring is a `string`/`json` value that is now hidden.

In `README.md`:
- "Secrets" section: replace the bullet `Non-secret values are shown quoted, cut at 60 runes, with control characters escaped.` with
  `Values of `string` and `json` vars are hidden unless the rule says `secret=false`: `value hidden (set secret=false to show): shorter than 3 characters`. Values of the other types are shown quoted, cut at 60 runes, with control characters escaped.`
- Same section, the URL bullet: replace its last sentence (the one starting `A URL with an `@` outside`) with
  `A URL with an `@` outside a parsed `user:password@`, and any such value without a scheme (a keyword DSN in a URL-typed var, `//host/path`), is hidden (`value hidden (possible credentials)`).`
- Same section, the list bullet: append ` Its `default` is not printed either.`
- "Generic options" table, `secret` row: change the meaning to `force secret on/off (overrides name detection); `secret=false` is also what makes a `string`/`json` value printable`.

**Verify**: `go test ./...` → all `ok`; `gofmt -l .` prints nothing.

## Test plan

Rows listed in steps 1–3 added to the existing `TestDescribe` and
`TestRunDefaultRedaction` tables. No new test functions.

## Done criteria

- [ ] `go build ./... && go vet ./...` exit 0; `gofmt -l .` prints nothing
- [ ] `go test ./...` passes
- [ ] `rg -n "u.Host != \"\" \|\| u.RawQuery" internal/check/report.go` → no matches
- [ ] `rg -n "set secret=false to show" internal/check/report.go README.md` → at least one match in each
- [ ] `git status --short` shows only in-scope files
- [ ] `plans/README.md` status row updated

## STOP conditions

- `Describe` or `redact` no longer match the excerpts above.
- A test fails for a reason other than "the value is now hidden" (for example an exit-code or child-env assertion). This plan must not change exit codes.
- More than ~25 existing test rows need editing in one file: report the count before continuing (it would mean the helper or table shape changed since this plan was written).

## Maintenance notes

- This is a behaviour change for users: `LOG_FORMAT: string(pattern=…)` errors no longer echo the value until the rule gets `secret=false`. The message says so. If the maintainer rejects this trade, the fallback is widening the name word-list (plural `s`, trailing digits, suffixes `secret`/`token`/`passphrase`) — weaker, because `GOOGLE_CREDS: json` and `SENTRY_DSN: string` still leak.
- A new free-form type added to `types` in `internal/schema/rule.go` must be added to the `Describe` condition.
- Reviewer: check no row was "fixed" by deleting it, and that no expected string still contains a scheme-less URL-typed value.
