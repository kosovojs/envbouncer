# Plan 002: Close small schema/validator gaps (YAML nulls, no-op `of=` options, numeric hosts, dup `validName`)

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving to the
> next step. If anything in the "STOP conditions" section occurs, stop and
> report — do not improvise. When done, update the status row for this plan
> in `plans/README.md`.
>
> **Drift check (run first)**: `git diff --stat aeeed5b..HEAD -- internal/schema/ cmd/envbouncer/init.go`
> If any in-scope file changed since this plan was written, compare the
> "Current state" excerpts against the live code; on a mismatch, STOP.

## Status

- **Priority**: P3
- **Effort**: S
- **Risk**: LOW
- **Depends on**: none (independent of 001)
- **Category**: bug / tech-debt (bundle of small items)
- **Planned at**: commit `aeeed5b`, 2026-12-10

## Why this matters

envbouncer sells "precise schema errors, exit 2" (README: "Schema errors (exit 2): unknown types or options, wrong option value types …"). Three spots silently accept schema input and do nothing useful with it, or validate a value that isn't valid. One helper is duplicated. Each item is independent: four steps, one commit each.

All behaviour below was confirmed with scratch tests at `aeeed5b`:

1. **YAML null option values become literal strings.** In the object form, `default: null` gives a default of `"null"`, `desc: ~` gives desc `"~"`, `pattern: ~` gives regex `~`. Same for `values: [a, ~]` (member `"~"`) and `schemes: [~]`.
2. **Generic options inside `of=` are accepted but have no effect.** `list(of=string(allowEmpty, default=x, desc=y, file=false))` builds fine, but `list` checks `p == ""` before calling `Of.Validate` (`validate.go:456-460`), and `Of.Default/Desc/NoFile/Optional` are never read. The user believes they configured something.
3. **`host` accepts dotted all-numeric strings that aren't IPs.** `256.1.1.1` and `999.999.999.999` pass `host` because each label matches the hostname regex. A typo'd IP should fail.
4. **`validName` is copy-pasted** in `cmd/envbouncer/init.go:19-28` and `internal/schema/parse.go:31-40` (identical bodies).

## Current state

`internal/schema/file.go:146-203` — `(*loader).object`, the loop over object-form keys:
```go
	for i := 0; i < len(m.Content); i += 2 {
		k, v := m.Content[i], m.Content[i+1]
		if k.Kind != yaml.ScalarNode {
			return e, nil, l.errf(k, "option names must be strings")
		}
		key := k.Value
		if seen[key] {
			return e, nil, l.errf(k, "duplicate key %q", key)
		}
		seen[key] = true
		scalar := v.Kind == yaml.ScalarNode
		switch {
		case key == "type":
		...
		case key == "values":
			...
			for _, c := range v.Content {
				if c.Kind != yaml.ScalarNode {
					return e, nil, l.errf(c, `"values" members must be strings`)
				}
		...
		case key == "schemes" && v.Kind == yaml.SequenceNode:
			...
			for _, c := range v.Content {
				if c.Kind != yaml.ScalarNode {
					return e, nil, l.errf(c, `"schemes" members must be strings`)
				}
```
yaml.v3 gives a null scalar `Kind == yaml.ScalarNode`, `Tag == "!!null"` (the code already relies on this at `file.go:107` and `file.go:46`).

`internal/schema/rule.go:168-186` — `set`, `kOf` branch:
```go
func (r *Rule) set(name string, k optKind, a Arg) error {
	if k == kOf {
		...
		of, err := Build(r.Name, false, sub)
		r.Of = of
		if err != nil {
			return errors.New(strings.TrimPrefix(err.Error(), r.Name+": "))
		}
		return nil
	}
```
Note: `secret` inside `of=` **is** meaningful. `check.IsSecret` (`internal/check/report.go:76-84`) reads `r.Of.Secret`. Don't reject it.

`internal/schema/validate.go:521-531`:
```go
func validHostname(s string) bool {
	if len(s) > 253 {
		return false
	}
	for _, l := range strings.Split(s, ".") {
		if !hostLabel.MatchString(l) {
			return false
		}
	}
	return true
}
```
`host` validation (`validate.go:419-424`) tries `validHostname`, then falls back to `netip.ParseAddr`, so real IPs still pass after the change below.

Error style: `Build` errors are `NAME: message` via its local `errf`. `set` returns unprefixed messages, which `Build` wraps as `option "of": …`. Loader errors use `l.errf(node, …)` → `path:line: NAME: msg`. Match these.

Tests: table-driven. Exemplars are `internal/schema/validate_test.go` `TestValidate` (rows like `{"X: host", "db_1", "not a hostname or IP address"}` at line 48), `internal/schema/file_test.go` (`writeSchema(t, body)` helper, line 11), and `internal/schema/rule_test.go` for `Build` errors.

## Commands you will need

| Purpose | Command | Expected |
|---|---|---|
| Build | `go build ./...` | exit 0 |
| Vet | `go vet ./...` | exit 0 |
| Tests | `go test ./...` | all `ok` |
| Format | `gofmt -l .` | no output |

## Scope

**In scope**: `internal/schema/file.go`, `internal/schema/rule.go`, `internal/schema/validate.go`, `internal/schema/parse.go`, `cmd/envbouncer/init.go`, and the matching `_test.go` files in those packages.

**Out of scope**:
- `host` rejecting underscores (`db_1`). That's deliberate and pinned by a test at `validate_test.go:48`. Don't change it.
- `dotenv`'s own `isStart`/`nameRun`. That package stays dependency-free on purpose.
- `envbouncer.schema.json`, README, `docs/`.

## Git workflow

Branch `advisor/002-schema-strictness-nits`. One conventional commit per step, e.g. `fix(schema): reject null option values in object form`. Don't push.

## Steps

### Step 1: Reject YAML null in object-form option values

In `(*loader).object`, right after `seen[key] = true`, add:
```go
		if v.Kind == yaml.ScalarNode && v.Tag == "!!null" {
			return e, nil, l.errf(v, "option %q must not be null", key)
		}
```
In the `values` and `schemes` member loops, extend the existing non-scalar checks so a member with `c.Tag == "!!null"` also errors, reusing the existing messages (`"values" members must be strings` / `"schemes" members must be strings`).

Add cases to `TestLoadFileErrors` in `file_test.go` (line ~94; follow its table shape) where `LoadFile` must fail and the error must contain `must not be null` or `members must be strings`:
- `"A:\n  type: string\n  default: null\n"`
- `"A:\n  type: string\n  desc: ~\n"`
- `"A:\n  type: string\n  default:\n"` (empty value = null in YAML)
- `"A:\n  type: enum\n  values: [a, ~]\n"`

**Verify**: `go test ./internal/schema/` → ok.

### Step 2: Reject no-op generic options inside `of=`

In `rule.go` `set`, `kOf` branch, after `if err != nil {...}` and before `return nil`, add:
```go
		if of.Default != nil || of.AllowEmpty || of.Desc != "" || of.NoFile {
			return errors.New("default, allowEmpty, desc and file have no effect inside of=; set them on the list")
		}
```
(`of.Optional` is only ever set via `default`, so it's covered.)

Add cases to `TestBuildErrors` in `rule_test.go` (line ~63) where `Build`/`Inline` must fail with an error containing `no effect inside of=`:
`X: list(of=string(allowEmpty))`, `X: list(of=port(default=80))`, `X: list(of=string(desc=d))`, `X: list(of=string(file=false))`.
Plus one that must still **succeed**: `X: list(of=string(secret))`.

**Verify**: `go test ./internal/schema/ ./internal/check/` → ok.

### Step 3: `host` rejects an all-numeric last label

In `validHostname`, after the loop, reject when the last label is all digits (a top-level label is never all-numeric, RFC 3696 §2):
```go
	labels := strings.Split(s, ".")
	// ... existing loop over labels ...
	return strings.Trim(labels[len(labels)-1], "0123456789") != ""
```
IPs still pass through the `netip.ParseAddr` fallback in `Validate`.

Add `TestValidate` rows: `{"X: host", "256.1.1.1", "not a hostname or IP address"}`, `{"X: host", "1.2.3", "not a hostname or IP address"}`, `{"X: host", "123", "not a hostname or IP address"}`, `{"X: host", "1.2.3.4", ""}`, `{"X: host", "3com.example", ""}`, `{"X: host", "db1", ""}`.

**Verify**: `go test ./internal/schema/` → ok.

If an existing test asserts that an all-numeric name like `123` is a valid `host`, STOP. That would mean it's a deliberate decision.

### Step 4: Single `validName`

Rename `validName` in `internal/schema/parse.go` to exported `ValidName` and update its callers inside `internal/schema` (`rg -n 'validName\(' internal/schema`). Delete `validName` from `cmd/envbouncer/init.go` and call `schema.ValidName` there (the package is already imported).

**Verify**: `go build ./... && rg -n 'func validName' .` → build ok, no matches.

## Done criteria

- [ ] `go build ./... && go vet ./...` exit 0
- [ ] `go test ./...` all `ok`, including the new cases from steps 1–3
- [ ] `gofmt -l .` prints nothing
- [ ] `rg -n 'func validName' .` → no matches
- [ ] `git status --porcelain` lists only in-scope files (+ `plans/README.md`)

## STOP conditions

- Excerpts don't match the live code.
- Step 1 makes an existing test fail that uses `null`/`~` on purpose (e.g. `required: ~`). Report it, don't delete the test.
- Step 3 breaks an existing `host` or `list(of=host)` test row.

## Maintenance notes

- Whenever a new generic option is added to `genericOpts` (`rule.go:63`), decide whether it means anything on an `of=` element rule and extend the Step 2 check.
- `envbouncer.schema.json` can't express "no generic options inside `of`". That's fine: the JSON Schema is documented as loose.
