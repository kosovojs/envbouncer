# Plan 007: Close five remaining ways a credential reaches the report

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving to the
> next step. If anything in the "STOP conditions" section occurs, stop and
> report — do not improvise. When done, update the status row for this plan
> in `plans/README.md` — unless a reviewer dispatched you and told you they
> maintain the index.
>
> **Drift check (run first)**: `git diff --stat eb271a1..HEAD -- internal/check internal/dotenv cmd/envbouncer/main.go README.md`
> If any of those changed since this plan was written, compare the "Current
> state" excerpts against the live code; on a mismatch, STOP.

## Status

- **Priority**: P1
- **Effort**: S–M
- **Risk**: LOW (only makes more output hidden; exit codes and child env unchanged)
- **Depends on**: none
- **Category**: security
- **Planned at**: commit `eb271a1` (branch `improve/hardening-2`), 2026-12-12

## Why this matters

envbouncer must never print a secret value. After plans 001 and 004 a third
audit (different model family) still found five paths, all probe-confirmed:

1. **`.env` expansion launders secrets.** With `--env-file`, a file containing
   `API_TOKEN=…` and `PORT=$API_TOKEN` fails the `port` rule and prints the
   whole token: redaction looks only at the destination var (`PORT`: not a
   secret name, shown type).
2. **A password containing a raw `@` followed by `/`, `?` or `#`.**
   `postgres://user:pa@ss/word@server/db` parses as userinfo `user:pa`, host
   `ss`. The output `"postgres://****@ss/…"` shows a password fragment as the
   "host". The existing guard only fires when *no* userinfo was parsed.
3. **Secret-name detection misses plurals, digit suffixes and joined words**
   (`API_KEYS`, `API_KEY2`, `TOKENS`, `SECRETKEY`, `ACCESSTOKEN`,
   `PASSPHRASE`). For `string`/`json` rules this no longer matters (hidden by
   default), but `API_KEY2: uuid` or `PASSCODES: int` still print an invalid value.
4. **`//host/path/token`** (protocol-relative) on a shown type skips the URL
   branch, because that branch is entered only for URL-typed rules or values
   containing `://`.
5. **`credLike` decodes only `%3A`, `%40`, `%25`**, so an escape whose hex
   digits are themselves escaped (`%25%33%41`) hides a `user:pw@host` shape.

## Current state

Go 1.26, module `github.com/kosovojs/envbouncer`.

- `internal/dotenv/dotenv.go` — `.env` parser. `Entry{Key, Value string; Line int}`; `expand()` handles one `$…` at `s[i]` and returns `(text, nextIndex, errMsg)`; `expandAll()` expands an unquoted value; the double-quote branch of `Parse` calls `expand` directly.
- `cmd/envbouncer/main.go` — `validate()` copies entries into the `env` map and calls `check.Run`.
- `internal/check/run.go` — `Options`, `Run`.
- `internal/check/report.go` — `secretName`, `credLike`, `redact`.

`dotenv.go` (`expandAll`, and the call sites in `Parse`):

```go
func expandAll(s string, vars map[string]string) (string, string) {
	var b strings.Builder
	for i := 0; i < len(s); {
		if s[i] != '$' {
			b.WriteByte(s[i])
			i++
			continue
		}
		v, n, msg := expand(s, i, vars, false)
```

```go
				case '$':
					v, n, m := expand(s, j, vars, true)
					if m != "" {
						return fail(m)
					}
```

```go
			if val, msg = expandAll(strings.Trim(raw, " \t"), vars); msg != "" {
				return fail(msg)
			}
```

```go
			entries = append(entries, Entry{key, val, start})
			vars[key] = val
```

`expand` returns `("$", i+1, "")` when the `$` is literal (not followed by a
name or `{`); in every case where a variable was substituted the returned
index is greater than `i+1`.

`main.go`:

```go
		for _, e := range entries {
			env[e.Key] = e.Value
		}
```

```go
	res := check.Run(rules, env, check.Options{ResolveFiles: o.resolveFiles, Normalize: o.normalize})
```

`run.go`:

```go
type Options struct{ ResolveFiles, Normalize bool }
```

```go
		secret := fromFile || IsSecret(r)
```

`report.go`:

```go
var secretWords = map[string]bool{
	"password": true, "passwd": true, "pass": true, "pwd": true, "secret": true, "token": true, "key": true,
	"apikey": true, "credential": true, "credentials": true, "auth": true, "private": true, "salt": true,
}
```

```go
// secretName: any word of name (split on _ - .), lowercased, is a secret word; also "*password" (sslpassword).
func secretName(name string) bool {
	name = strings.ToLower(name)
	if strings.HasSuffix(name, "password") {
		return true
	}
	return slices.ContainsFunc(strings.FieldsFunc(name, func(c rune) bool { return c == '_' || c == '-' || c == '.' }),
		func(w string) bool { return secretWords[w] })
}
```

```go
func credLike(s string) bool {
	for range 4 {
		if i := strings.LastIndex(s, "@"); i >= 0 && strings.Contains(s[:i], ":") {
			return true
		}
		d := credDecoder.Replace(s)
		if d == s {
			return false
		}
		s = d
	}
	return true // ponytail: >4 encoding layers, hide rather than keep decoding
}

var credDecoder = strings.NewReplacer("%3A", ":", "%3a", ":", "%40", "@", "%25", "%")
```

```go
	if urlTypes[r.Type] || strings.Contains(value, "://") {
		u, err := url.Parse(value)
		if err != nil {
			return "", "unparseable URL"
		}
		if u.User == nil && strings.Contains(value, "@") { // '@' not parsed as userinfo: a username or password landed in scheme/opaque/host
			return "", "possible credentials"
		}
```

Tests are table tests. `internal/check/report_test.go`: `TestIsSecret` rows are
`{rule string; want bool}` built with `rule(t, "NAME: type")`; `TestDescribe`
rows are `{rule string; secret bool; value, msg, want string}`.
`TestIsSecret` currently pins `{"TOKENS: list", false}`, `{"MONKEY: string", false}`,
`{"KEYBOARD_LAYOUT: string", false}`, `{"TOKENIZER: string", false}`,
`{"PASSENGER_COUNT: int", false}`.

## Commands you will need

| Purpose | Command | Expected |
|---|---|---|
| Build / vet | `go build ./... && go vet ./...` | exit 0 |
| Format | `gofmt -l .` | prints nothing |
| Tests | `go test ./...` | all `ok` |

## Scope

**In scope**: `internal/dotenv/dotenv.go`, `internal/dotenv/dotenv_test.go`,
`cmd/envbouncer/main.go`, `cmd/envbouncer/main_test.go`, `internal/check/run.go`,
`internal/check/run_test.go`, `internal/check/report.go`,
`internal/check/report_test.go`, `README.md` (sentences in step 6 only).

**Out of scope**: `cmd/envbouncer/init.go` (uses dotenv entries but prints no
values); `internal/schema/**`; the rule that `secret=false` overrides name
detection (documented, pinned by `TestIsSecret`) — do not change it.

## Git workflow

Stay on the current branch unless the operator says otherwise. One commit per
step, conventional commits as in `git log` (e.g. `fix(check): …`). Do not push.

## Steps

### Step 1: values built by `.env` expansion are never shown

`dotenv.go`:
- Add a field: `type Entry struct { Key, Value string; Line int; Expanded bool }` with the comment `// Expanded: the value contains text substituted from another key`.
- `expandAll` returns a third value: `func expandAll(s string, vars map[string]string) (out string, expanded bool, errMsg string)`; inside the loop, after a successful `expand`, set `expanded = expanded || n > i+1`.
- In `Parse`, declare `expanded := false` next to `var val, msg string`; in the double-quote branch after the `m != ""` check add `expanded = expanded || n > j+1`; change the unquoted call to `if val, expanded, msg = expandAll(...); msg != ""`.
- Build the entry as `Entry{key, val, start, expanded}`.

`run.go`: `type Options struct { ResolveFiles, Normalize bool; Hide map[string]bool }`
with a comment `// Hide: var names whose value must be treated as secret (built by .env expansion)`,
and `secret := fromFile || opt.Hide[x] || IsSecret(r)`.

`main.go`: declare `hide := map[string]bool{}` next to `env`; in the entries
loop add `hide[e.Key] = e.Expanded` (last entry wins, like the value); pass
`Hide: hide` in the `check.Options` literal.

Tests: fix positional `Entry{…}` literals in `dotenv_test.go` that no longer
compile (add `false`, or `true` where the value comes from `$…` expansion —
decide per row from the input). Add to `main_test.go` a test modelled on
`TestCheckEnvFile`:

```go
func TestCheckEnvFileExpansionHidden(t *testing.T) {
	setup(t)
	write(t, "x.env", "SRC=S3CR3TMARK\nPORT=$SRC\nQ=\"${SRC}\"\nLIT=a$\n")
	for _, format := range []string{"text", "json"} {
		code, out, errs := runT(t, "--env-file", "x.env", "--format", format, "SRC: string", "PORT: port", "Q: int", "LIT: int")
		if code != 1 || strings.Contains(out+errs, "S3CR3TMARK") || !strings.Contains(out+errs, `a$`) {
			t.Errorf("%s: %d %q %q", format, code, out, errs)
		}
	}
}
```

(`LIT=a$` has a literal `$`, no expansion, so its value is still shown.)

**Verify**: `go test ./internal/dotenv/ ./internal/check/ ./cmd/envbouncer/` → `ok`

### Step 2: more than one raw `@` in a URL-ish value hides it

In `redact`, directly after the `u.User == nil && strings.Contains(value, "@")` block add:

```go
		if strings.Count(value, "@") > 1 { // a second raw '@': the userinfo boundary is ambiguous, so "host" may be password text
			return "", "possible credentials"
		}
```

Add to `TestDescribe`:

```go
		{"DB: postgres-url", false, "postgres://user:pa@ss/word@server/db", "m", "value hidden (possible credentials): m"},
		{"DB: postgres-url", false, "postgres://user:pa%40ss@server/db", "m", `"postgres://****@server/…" m`},
```

If an existing row breaks because its value has two raw `@` and it expected a
masked URL, change its expectation to the hidden form.

**Verify**: `go test ./internal/check/ -run TestDescribe` → `ok`

### Step 3: secret names — trailing digits, plural `s`, joined words

Replace `secretName` with:

```go
var secretSuffixes = []string{"password", "passphrase", "secret", "token", "apikey"}

// secretName: lowercased; a word (split on _ - .) is a secret word, ignoring trailing digits and a plural "s"
// (API_KEY2, TOKENS); or the whole name, likewise trimmed, ends in a secret suffix (SSLPASSWORD, ACCESSTOKEN).
func secretName(name string) bool {
	trim := func(w string) string { return strings.TrimRight(w, "0123456789") }
	name = strings.ToLower(name)
	if whole := trim(name); slices.ContainsFunc(secretSuffixes, func(s string) bool {
		return strings.HasSuffix(whole, s) || strings.HasSuffix(whole, s+"s")
	}) {
		return true
	}
	return slices.ContainsFunc(strings.FieldsFunc(name, func(c rune) bool { return c == '_' || c == '-' || c == '.' }),
		func(w string) bool { w = trim(w); return secretWords[w] || secretWords[strings.TrimSuffix(w, "s")] })
}
```

and add `"passphrase": true, "passcode": true` to `secretWords`.

`TestIsSecret`: change `{"TOKENS: list", false}` to `true`; add `true` rows for
`API_KEYS: int`, `API_KEY2: uuid`, `SECRETKEY: int`, `ACCESSTOKEN: int`,
`PASSPHRASE: int`, `PASSCODES: int`, `DB_PASSWORDS: int`; keep the existing
`false` rows (`MONKEY`, `KEYBOARD_LAYOUT`, `TOKENIZER`, `PASSENGER_COUNT`) and
add `false` rows `KEYSTONE_URL: url`, `COMPASS: int`, `CLASS: int`
(guards against the plural trim turning `compass`/`class` into a hit: `compas`
and `clas` are not secret words).

**Verify**: `go test ./internal/check/ -run TestIsSecret` → `ok`

### Step 4: protocol-relative values enter the URL branch

In `redact` change the branch condition to:

```go
	if urlTypes[r.Type] || strings.Contains(value, "://") || strings.HasPrefix(value, "//") {
```

Add to `TestDescribe`: `{"H: host", false, "//server/hook/TOKENLEAK", "m", "value hidden (no URL scheme): m"},`

**Verify**: `go test ./internal/check/ -run TestDescribe` → `ok`

### Step 5: `credLike` decodes every `%HH`

Replace the `credDecoder` var and its use with a lenient full decoder:

```go
// unescapeOnce decodes every well-formed %HH once and leaves anything else as is.
func unescapeOnce(s string) string {
	hex := func(c byte) (byte, bool) {
		switch {
		case c >= '0' && c <= '9':
			return c - '0', true
		case c >= 'a' && c <= 'f':
			return c - 'a' + 10, true
		case c >= 'A' && c <= 'F':
			return c - 'A' + 10, true
		}
		return 0, false
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '%' && i+2 < len(s) {
			if hi, ok := hex(s[i+1]); ok {
				if lo, ok := hex(s[i+2]); ok {
					b.WriteByte(hi<<4 | lo)
					i += 2
					continue
				}
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}
```

In `credLike` use `d := unescapeOnce(s)`; update its doc comment (“after
lenient percent-decoding of every %HH, up to 4 layers”). Add to `TestDescribe`:
`{"N: int", false, "user%25%33%41pw%40host", "not an integer", "value hidden (possible credentials): not an integer"},`

**Verify**: `go test ./internal/check/` → `ok`; `rg -n credDecoder internal/` → no matches.

### Step 6: README

"Secrets" section:
- First paragraph (the word list): after `or the name ends in `password` (`SSLPASSWORD`, `DBPASSWORD`)` change to `or the name ends in `password`, `passphrase`, `secret`, `token` or `apikey` (`SSLPASSWORD`, `ACCESSTOKEN`). Trailing digits and a plural `s` are ignored (`API_KEY2`, `TOKENS`).` and add `passphrase passcode` to the word list.
- URL bullet: after the sentence about an `@` outside a parsed `user:password@`, add `So is a URL with more than one raw `@` (percent-encode `@` in passwords as `%40`).` and change `any value containing `://`` to `any value containing `://` or starting with `//``.
- Add a bullet: `With `--env-file`, a value that was built by `$VAR` expansion is always hidden, whatever its type.`

**Verify**: `go build ./... && go vet ./... && gofmt -l . && go test ./...` → clean, all `ok`.

## Done criteria

- [ ] build, vet, gofmt clean; `go test ./...` passes
- [ ] `rg -n "Expanded" internal/dotenv/dotenv.go cmd/envbouncer/main.go` → matches in both
- [ ] `rg -n credDecoder internal/` → no matches
- [ ] only in-scope files changed (`git status --short`)
- [ ] `plans/README.md` status row updated

## STOP conditions

- An excerpt above does not match the live code.
- A `false` row of `TestIsSecret` starts failing after step 3 (the trim is over-matching; report the name, do not delete the row).
- Step 1 seems to require changing `expand()`'s signature or `init.go`.

## Maintenance notes

- `Options.Hide` is the one channel for "treat this var as secret for reasons the rule cannot know"; a future source of tainted values should use it rather than add another flag.
- Expansion taint is conservative: `PORT=${BASE_PORT}` is hidden too. Deliberate — tracking which source was secret would need transitive provenance for a cosmetic gain.
- Reviewer: check no test row was deleted, and that `secret=false` still overrides name detection.
