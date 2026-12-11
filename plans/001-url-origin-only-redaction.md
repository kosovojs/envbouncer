# Plan 001: Show only `scheme://host` of URL values in messages, never path/query/fragment/userinfo

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving to the
> next step. If anything in the "STOP conditions" section occurs, stop and
> report — do not improvise. When done, update the status row for this plan
> in `plans/README.md`.
>
> **Drift check (run first)**: `git diff --stat aeeed5b..HEAD -- internal/check/ cmd/envbouncer/main_test.go README.md`
> If any in-scope file changed since this plan was written, compare the
> "Current state" excerpts against the live code before proceeding; on a
> mismatch, treat it as a STOP condition.

## Status

- **Priority**: P1
- **Effort**: S
- **Risk**: LOW (behaviour change is output-only; makes output strictly less revealing)
- **Depends on**: none
- **Category**: security
- **Planned at**: commit `aeeed5b`, 2026-12-10

## Why this matters

envbouncer's core promise (README "Secrets", design anti-goal) is that secret values never appear in output. For vars whose *name* is not secret-looking, invalid URL values are printed with only the userinfo password masked. That leaks tokens that live elsewhere in the URL. Verified at `aeeed5b` with `url(schemes=https)` / `url(schemes=ssh)` rules on a var named `BLOB_URL` / `REPO_URL`:

| value (failing validation) | printed today |
|---|---|
| Azure SAS `http://acct.blob.core.windows.net/c?sv=2020&sig=SIGVALUE…` | `"http://acct.blob.core.windows.net/c?sv=2020&sig=SIGVALUEABCD"… scheme must be one of https` |
| Slack webhook `http://hooks.slack.com/services/T0/B0/SECRETPATHTOKEN` | full URL incl. token |
| Telegram `https://api.telegram.org/bot123456:AAEsecret/sendMessage` | full URL incl. bot token |
| GitHub token-as-username `https://ghp_TOKEN:x-oauth-basic@github.com/o/r` | `"https://ghp_TOKEN:****@github.com/o/r"` (username = the token) |

The last 7 commits touching `internal/check/report.go` (`git log -- internal/check/report.go`) are all one-off patches for new leak shapes (secret query keys, second credential in query/fragment/path, percent-encoding, opaque URLs). It's a denylist race. Showing only `scheme://[****@]host[:port]` plus a `/…` marker ends the whole class: the only parts shown can't hold a credential. It's also less code.

## Current state

- `internal/check/report.go` — redaction and message building. `redact` (lines 122–150) is the only place a value is turned into displayable text. It's used by `Describe` (line 160) for invalid values and by `internal/check/run.go:97` for `default` display.

`internal/check/report.go:61-73` (becomes dead after this plan):
```go
// secretQuery reports whether any query parameter key looks secret (libpq accepts password= in the URL).
func secretQuery(rawQuery string) bool {
	for kv := range strings.SplitSeq(rawQuery, "&") {
	...
}
```

`internal/check/report.go:104-120` — `credLike` + `credDecoder`. **Keep both**: still used by the non-URL branch.

`internal/check/report.go:122-150`:
```go
// redact returns value with URL passwords masked, or why!="" if it cannot be shown safely.
func redact(r *schema.Rule, value string) (shown, why string) {
	shown = value
	if urlTypes[r.Type] || strings.Contains(value, "://") {
		// Credentials can't be reliably located unless userinfo parsed with a password: hide otherwise.
		u, err := url.Parse(value)
		switch {
		case err != nil:
			return "", "unparseable URL"
		case secretQuery(u.RawQuery): // ponytail: hide whole value rather than rebuild the query
			return "", "possible credentials"
		case u.User == nil && strings.Contains(value, "@"):
			return "", "possible credentials"
		case u.User != nil:
			if _, has := u.User.Password(); !has {
				return "", "possible credentials"
			}
			shown = strings.Replace(u.Redacted(), ":xxxxx@", ":****@", 1)
		}
		if credLike(u.Opaque) || credLike(u.EscapedPath()) || credLike(u.RawQuery) || credLike(u.Fragment) { // a second user:pw@ hidden in opaque/path/query/fragment
			return "", "possible credentials"
		}
		return shown, ""
	}
	if credLike(value) { // DSN-style user:pw@host
		return "", "possible credentials"
	}
	return shown, ""
}
```

`Describe` (lines 153–168) special-cases `why == "unparseable URL"`; leave it as is.

Conventions: comments are terse, one line; deliberate simplifications get a `// ponytail:` comment naming the trade-off (see `report.go:117`, `run.go:26`). Tests are table-driven in the same package (`internal/check/report_test.go:45-75`, `TestDescribe`).

## Commands you will need

| Purpose | Command | Expected on success |
|---|---|---|
| Build | `go build ./...` | exit 0 |
| Vet | `go vet ./...` | exit 0 |
| Tests | `go test ./...` | all `ok` |
| Format | `gofmt -l .` | no output |

## Scope

**In scope**:
- `internal/check/report.go`
- `internal/check/report_test.go`, `internal/check/run_test.go`, `cmd/envbouncer/main_test.go` (update expectations only)
- `README.md` (the "Secrets" bullets and the example JSON line that shows a URL)

**Out of scope**:
- `credLike`, `credDecoder` and the non-URL branch of `redact`. They protect DSN-style strings (`app:pw@tcp(db)/x`), which aren't URLs.
- `secretWords` / `secretName`. Name-based detection is a separate mechanism.
- `docs/superpowers/**`. That's the historical design record, don't edit it.
- `internal/schema/**`. Validation messages are unaffected.

## Git workflow

- Branch: `advisor/001-url-origin-only-redaction`
- Conventional commits, matching `git log`: e.g. `fix(check): show only scheme and host of URL values`
- Do not push.

## Steps

### Step 1: Rewrite the URL branch of `redact`

Replace the body of the `if urlTypes[r.Type] || strings.Contains(value, "://") { ... }` block with this logic:

```go
	if urlTypes[r.Type] || strings.Contains(value, "://") {
		u, err := url.Parse(value)
		if err != nil {
			return "", "unparseable URL"
		}
		if u.Scheme != "" {
			// ponytail: only scheme://host is ever shown; userinfo, path, query and fragment can all carry tokens.
			if u.Opaque != "" {
				return u.Scheme + ":…", ""
			}
			shown = u.Scheme + "://"
			if u.User != nil {
				shown += "****@"
			}
			shown += u.Host
			if strings.TrimPrefix(u.EscapedPath(), "/") != "" || u.RawQuery != "" || u.Fragment != "" {
				shown += "/…"
			}
			return shown, ""
		}
		// no scheme: not a URL we can structure; fall through to the DSN check below
	}
```

Keep the trailing `if credLike(value) {...}` / `return shown, ""` unchanged. Update the doc comment on `redact` to: `// redact returns the displayable form of value (URLs: scheme://[****@]host only), or why!="" if it cannot be shown safely.`

Then delete the now-unused `secretQuery` function (lines 61–73). `go vet` will not flag unused funcs, so check with `rg -n secretQuery internal/`. It must have no matches.

Note: `quote()` adds `…` when it cuts at 60 runes. A shown origin + `/…` is short, so double ellipses won't happen in practice. Don't add handling for it.

**Verify**: `go build ./... && rg -n 'secretQuery' internal/` → build exit 0, rg prints nothing (exit 1).

### Step 2: Update test expectations

Run `go test ./internal/check/ ./cmd/envbouncer/`. Failures are expected **only** where a test asserts the old shown form. Update each expected string to the new form. The known ones:

`internal/check/report_test.go` (`TestDescribe` table, ~lines 51–66):
- `postgres://app:hunter2@db:5432/app` → want `"postgres://****@db:5432/…" m`
- `redis://:hunter2@cache` → want `"redis://****@cache" m`
- DSN `postgres://u:hunter2@h/db` → want `"postgres://****@h/…" m`
- `https://ghp_secret@github.com/x` (was hidden) → want `"https://****@github.com/…" m`
- `postgres://h/db?password=hunter2`, `…?sslmode=require&api_key=hunter2`, `…?sslpassword=hunter2`, `…?access-token=hunter2` (were hidden) → want `"postgres://h/…" m`, except the one with userinfo `u:pw@` → `"postgres://****@h/…" m`
- `postgres://h/db?sslmode=require` → want `"postgres://h/…" m`
- `/cb?r=https://u:hunter2@h` stays `value hidden (possible credentials): m` (no scheme, so the DSN check catches it)
- unparseable cases stay unchanged

`internal/check/run_test.go` `TestRunDefaultRedaction` (~lines 123–132):
- `masked` becomes `"postgres://****@db"`, and the want string becomes `(default: "postgres://****@db")`
- `url(default="https://h/x?api_key=S3CR3T")` was hidden, so it now gets a want of `(default: "https://h/…")` with `def` = pointer to `"https://h/…"`
- `https://h:bad/S3CR3T@x` (parse error) and the DSN row stay hidden

`TestURLSecondCredentialHidden` and `TestOpaqueAndStrayPercentCredentialHidden` assert *absence* of `leak`/`pw`. They must keep passing unchanged. `cmd/envbouncer/main_test.go` `TestCheckNeverLeaksSecrets` likewise.

Add these rows to the `TestDescribe` table, matching its existing row shape `{rule, secret, value, msg, want}` (read the struct definition at the top of the test first):
- `{"U: url(schemes=https)", false, "http://a.blob.core.windows.net/c?sv=1&sig=SIGLEAK", "m", `"http://a.blob.core.windows.net/…" m`}`
- `{"U: url(schemes=ssh)", false, "https://api.telegram.org/bot1:TGLEAK/send", "m", `"https://api.telegram.org/…" m`}`
- `{"U: url(schemes=ssh)", false, "https://ghp_LEAK:x-oauth-basic@github.com/o/r", "m", `"https://****@github.com/…" m`}`
- `{"U: url(host=false)", false, "mailto:a@b.co", "m", `"mailto:…" m`}`. If this row instead yields `value hidden (possible credentials)`, the scheme check is wrong; re-read Step 1.

**Verify**: `go test ./...` → all `ok`.

### Step 3: Update README "Secrets" wording

In `README.md` section `## Secrets`, replace the bullet `- URL passwords are masked in any value: ...` and the bullet starting `- A URL-typed value, or any value containing ://, is hidden entirely when ...` with:

```
- A URL value (URL-typed, or any value containing `://`) is shown as `scheme://host` only: userinfo becomes `****@` and any path, query or fragment becomes `/…`, e.g. `"postgres://****@db:5432/…" missing database name`. A value that does not parse is hidden (`value hidden (unparseable URL)`).
```

Also fix the example JSON line in `## Output` (`"postgres://app:****@db:5432/"` becomes `"postgres://****@db:5432"`). Leave the rest of the README alone.

**Verify**: `rg -n ':\*\*\*\*@' README.md` → no matches (exit 1).

## Test plan

Covered in Step 2: four new `TestDescribe` rows (SAS sig, path token, token-as-username, opaque URL), plus updated expectations. The existing absence-of-leak tests remain the regression net.

## Done criteria

- [ ] `go build ./... && go vet ./...` exit 0
- [ ] `go test ./...` all `ok`
- [ ] `gofmt -l .` prints nothing
- [ ] `rg -n 'secretQuery|Redacted\(' internal/` → no matches
- [ ] `git status --porcelain` lists only in-scope files (+ `plans/README.md`)

## STOP conditions

- `redact` no longer matches the excerpt above (drift).
- A test that asserts *absence* of a secret marker (`leak`, `pw`, `S3CR3T`, `S3CR3TMARKER`) fails. That's a real leak. Don't edit the assertion.
- More than ~15 test expectations need changing, or failures appear outside `internal/check` and `cmd/envbouncer`. Report the list instead.

## Maintenance notes

- After this, `redact` has two rules: URL → origin only, anything else → hide if it looks like `user:pw@`. Don't add per-shape special cases back into the URL branch. If the origin itself ever needs hiding (e.g. tokens in subdomains), hide the whole value.
- Trade-off accepted: messages lose path/db/query detail (e.g. which DB name was wrong). The validation message (`missing database name`, `scheme must be one of …`) still says what's wrong.
- Reviewer: confirm `credLike` is still called in the non-URL branch, and that `default` display (`run.go:97`) goes through the same `redact`.
