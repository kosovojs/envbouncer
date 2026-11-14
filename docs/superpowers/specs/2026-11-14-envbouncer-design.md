# envbouncer — design

Status: draft for review · 2026-11-14

## 1. Intent

A single static Go binary that checks environment variables against a schema and fails loudly when they're wrong. Main use: as a Docker `ENTRYPOINT` wrapper. It validates the container env, then `exec`s the app, so a container with bad config never starts. It also works standalone (CI, local `.env` files).

Why: an app with `PORT=banana`, `DATABASE_URL=` or `API_KEY=changeme` fails deep inside its runtime, far from the cause. envbouncer moves that failure to second zero, with one clear report listing every problem.

Inspiration: [BinaryBard27/env-check](https://github.com/BinaryBard27/env-check) (the validation part only). Ideas are also taken from varlock (`@type=port(min=1024)` options, presets), envalid (bool vocabulary, grouped error report), caarlos0/env (collect all errors, required vs notEmpty), go-envconfig (`key,opt=val` grammar), dotenv-linter (file validity checks) and gosu/chamber (exec handoff).

## 2. Goals / non-goals / anti-goals

**Goals**
- Validate the process env, or a `.env` file, against rules.
- Short inline rules for the 1–2 var case: no schema file needed.
- A schema file (YAML/JSON) for real configs, using the **same rule syntax** as inline.
- Built-in, tunable presets (`port(min=1024)`, `postgres-url`, …).
- Exec mode for container entrypoints, done the way gosu/chamber do it.
- Opt-in Docker `*_FILE` secret resolution and opt-in value normalization.
- `init` command: draft a schema from an existing env / `.env`.
- Secret values never appear in output.

**Non-goals (v1)**
- Drift detection, comparing env files, cross-environment rules.
- Loading `.env` files into the app's env (envbouncer is a gate, not a loader).
- Applying `default` values to the app's env.
- Process supervision: signal forwarding, zombie reaping (use `docker run --init` / tini).
- Cross-variable rules (`requiredWhen`, `if/then`), plugins, remote schemas, encryption.
- Flagging env vars that aren't in the schema.
- Docker `--env-file` semantics (which keep quotes literally). Files are parsed with dotenv/compose semantics.
- Exec mode on Windows (`check` works there; exec is unix-only).

**Anti-goals (a failure even if it "works")**
- Printing a secret value anywhere: errors, JSON, debug output.
- Loose coercion that passes bad input: `"3.7"` → 3, `""` → 0/false, `080` as a port.
- Executing anything while parsing (`$(cmd)`, backticks) or running the app via a shell.
- Swallowing a validation error (the json-schema-env-validator bug).
- Slow, chatty startup: a pass should be one line, or silent.

## 3. Approaches considered

| | Approach | Trade-off |
|---|---|---|
| A | Real JSON Schema (2020-12) + type-driven coercion + `x-` extensions | Standard and familiar, but verbose. `required` lives in a separate array, coercion is unclear with `oneOf`, errors are JSON pointers, and the inline syntax would be a second, unrelated language. |
| **B (chosen)** | Own flat format: one entry per var. The file entry and the inline rule are the same model | One way of thinking, short, precise errors. Not a standard. We ship a JSON Schema *of the file format* for editor autocomplete. |
| C | varlock-style annotated `.env.schema` (decorators in comments) | One file that doubles as `.env.example`, but it's a rule language hidden in comments. Could be added later as another way to read the same model. |

The user picked B. Their main reason for wanting JSON Schema was familiarity, not interop.

## 4. CLI

```
envbouncer [check] [flags] [RULE...] [-- CMD [ARGS...]]
envbouncer init   [--from FILE | --from-env [--prefix P]] [-o FILE [--force]]
envbouncer version
```

`check` is the default subcommand. Rules always contain `:`, so they can't collide with subcommand names.

**check flags**

| flag | env var | meaning |
|---|---|---|
| `-s, --schema FILE` | `ENVBOUNCER_SCHEMA` | schema file. If neither is given and there are no inline rules, look for `env.schema.yaml`, `env.schema.yml`, `env.schema.json` in cwd. No schema and no rules → exit 2 |
| `--env-file FILE` | | validate this file *instead of* the process env. Not allowed together with `-- CMD` |
| `--resolve-files` | `ENVBOUNCER_RESOLVE_FILES=1` | `*_FILE` resolution (§8) |
| `--normalize` | | exec mode only: pass normalized values to the app (§9) |
| `--warn-only` | `ENVBOUNCER_WARN_ONLY=1` | report validation failures, but exit 0 / exec anyway |
| `--format text\|json` | | output format, default `text` |
| `-q, --quiet` | | no output on success |

Flags win over their env vars. Boolean env vars accept the non-strict bool vocabulary (§6). All `ENVBOUNCER_*` vars are removed from the child env before exec.

Inline rules and schema-file rules combine. An inline rule for a var that's also in the file **replaces** the file's rule entirely.

**Exit codes**

| code | meaning |
|---|---|
| 0 | valid (or `--warn-only`) |
| 1 | validation failed |
| 2 | usage error, bad schema, unparseable `.env` file, unreadable file |
| 126 | exec target not executable |
| 127 | exec target not found |
| (app's) | after a successful exec, the app *is* the process |

`--warn-only` covers validation failures only. Schema and usage errors still exit 2, because a broken schema is a bug in the image, not a config problem.

## 5. Rule syntax (inline and file)

### 5.1 Grammar

```
rule      := NAME ['?'] ':' WS* typeexpr
typeexpr  := TYPE [ '(' [ arg { ',' arg } ] ')' ]
arg       := WS* ( IDENT '=' value | IDENT | value ) WS*
value     := quoted | typeexpr | bare
quoted    := "'" any-but-' "'"  |  '"' any-but-" '"'      -- literal, no escapes
bare      := run of chars except , ( ) ' "    -- surrounding whitespace trimmed
NAME      := [A-Za-z_][A-Za-z0-9_]*
TYPE, IDENT := [a-z][a-zA-Z0-9-]*
```

- `?` after the name = optional. **Vars are required by default.**
- **Parsing is two-stage.** First, the parser produces untyped tokens: `name=value` pairs and bare values. Then each token is interpreted against the declared option of the type. A value is parsed as a `typeexpr` **only** where the option expects a type (`list`'s `of`). Everywhere else it's a plain string, so `enum(debug, info)` never looks up a type named `debug`.
- A **bare, unquoted** token that matches a boolean option of the type or the generic options (`secret`, `strict`, `ci`, `exists`, `db`, `allowEmpty`) is that option set to true. Any other bare or **quoted** token is a positional value. Quoting therefore forces a positional value, e.g. an enum member literally named `ci`: `enum('ci', prod)`. Options and positionals can be interleaved.
- Only `enum` accepts positional values. Positionals on any other type → schema error.
- Boolean option values accept only `true`/`false` (`secret=false`).
- Quoted values are fully literal. To include a quote character, use the other kind of quote. This keeps regexes readable: `pattern='^\d{1,3}$'`. Inline, wrap the whole rule in shell quotes of the other kind.
- Options whose value is a list (`schemes`) split on `|`, quoted or not: `schemes=http|https`. String options (`pattern`, `startsWith`, …) are never split, so `pattern='a|b'` is a regex alternation.
- `typeexpr` as a value allows nesting: `list(of=port(min=1024), sep=';')`.
- `default=V` makes the var optional, as `?` does. The two can be combined. Inline has no `required` option; the object form's `required: true` + `default` → schema error.
- **Duplicates → schema error:** the same var twice after stripping `?` (`TOKEN` and `TOKEN?`), duplicate keys in an object or in the YAML mapping, the same option twice in one rule (`secret, secret=false`), or the same var in two inline rules. The one exception: an inline rule may replace a file rule (§4).
- Unknown types, unknown options, wrong option value types, or `?` + `required: true` together → schema error, exit 2. The message gives the var name and the offending token.

Examples:
```
'PORT: port(min=1024)'
'DATABASE_URL: postgres-url'
'LOG_LEVEL?: enum(debug, info, warn, error, ci)'
'API_KEY: string(min=32, pattern="^sk_", secret)'   # unanchored: "starts with sk_"
'ALLOWED_HOSTS: list(of=host, sep=",")'
'FEATURE_X: bool(strict)'
```

### 5.2 Schema file

YAML (JSON parses too, since it's a YAML subset). The top level maps var name → rule. A rule is either a **string** (the inline `typeexpr`) or an **object**. Keys starting with `$` are reserved (`$schema` for editors). Any other non-var key is an error.

```yaml
$schema: ./envbouncer.schema.json        # optional, editor support
PORT: port(min=1024)
LOG_LEVEL?: enum(debug, info, warn, ci)
DATABASE_URL: postgres-url
API_KEY:
  type: string
  min: 32
  pattern: '^sk_'
  desc: Stripe secret key
CACHE_KEY_PREFIX: string(secret=false)
```

The object form keys are `type`, the generic options (§6.1) and that type's options (§6.2). `required: false` is the same as the `?` suffix. `required: true` is the default and may be written for clarity. Enum members go in `values: [a, b]`. Nested types (`list.of`) take a string or an object.

The repo ships `envbouncer.schema.json`, a JSON Schema describing this file format (string-form rules are validated only loosely, by pattern).

## 6. Types

### 6.1 Generic options (any type)

| option | meaning |
|---|---|
| `secret` / `secret=false` | force secret on/off (overrides name detection, §7) |
| `default=V` | documentation only: shown in `init`/messages, makes the var optional. **Not** injected into the env |
| `allowEmpty` | the empty string is a valid value (skips type checks) |
| `desc=TEXT` | shown next to errors for this var |
| `file=false` | never resolve `NAME_FILE` for this var (§8) |

**Missing vs empty:** an **unset** var is always missing; `allowEmpty` never changes that. A var **set to the empty string** also counts as missing, unless `allowEmpty` is set, in which case `""` is a valid value. A missing required var is an error. A missing optional var is skipped. Values are **never trimmed**: `" 8080"` is not an int.

### 6.2 Built-in types

| type | accepts | options |
|---|---|---|
| `string` | anything | `min`, `max` (length in runes), `pattern` (Go RE2, **not** anchored, like JSON Schema; write `^…$` for a full match), `startsWith`, `endsWith` |
| `int` | `-?(0\|[1-9][0-9]*)`, fits int64. No `+`, leading zeros, `_`, hex or exponent | `min`, `max` |
| `number` | decimal float (`strconv.ParseFloat`), rejects NaN, Inf, hex, `_` | `min`, `max` |
| `bool` | case-insensitive `true/false/1/0/yes/no/on/off/t/f` | `strict`: only lowercase `true`/`false` |
| `enum(a, b, …)` | exact match against positional members | `ci`: case-insensitive |
| `port` | an `int` rule with range 1–65535 | `min`, `max` (narrow the range) |
| `url` | `net/url.Parse` succeeds, has a scheme and a host | `schemes=a\|b`, `host=false` (allow no host, e.g. `file:`) |
| `postgres-url` | `url(schemes=postgres\|postgresql)` | `db`: require a non-empty database path |
| `mysql-url` | `url(schemes=mysql)` (URL form, not the Go-driver DSN) | `db` |
| `redis-url` | `url(schemes=redis\|rediss)` | |
| `amqp-url` | `url(schemes=amqp\|amqps)` | |
| `email` | one bare address (`net/mail.ParseAddress`, display name not allowed) | |
| `host` | an RFC 1123 hostname or an IP literal | |
| `ip` | `net/netip.ParseAddr` | `version=4\|6` |
| `duration` | `time.ParseDuration` (a unit is required: `30` fails) | `min`, `max` (durations) |
| `uuid` | canonical 8-4-4-4-12 hex, any case | `version=1..8` |
| `json` | `json.Valid` | |
| `list` | value split on `sep`. Each element is non-empty and valid against `of` | `of=TYPE` (default `string`), `sep=X` (default `,`), `min`, `max` (element count) |
| `path` | a non-empty string | `exists`, `kind=file\|dir` (implies exists) |

Presets are just types with tuned defaults. A user's options override the preset's defaults.

**Sanity check of `min`/`max`:** min > max, or `port(min=0)`, → schema error.

## 7. Secrets

- A var is **secret** if any `_`-separated word of its name (case-insensitive) is one of: `password passwd pass pwd secret token key apikey credential credentials auth private salt`. Examples: `DB_PASSWORD`, `GITHUB_TOKEN`, `STRIPE_API_KEY` are secret. `PASSENGER_COUNT` and `MONKEY` are not.
- The `secret` / `secret=false` option overrides detection.
- Output for secret vars never includes the value, or its length or prefix. Messages describe only the rule: `value hidden (secret): shorter than 32 characters`.
- For non-secret vars, the value is shown quoted and truncated to 60 runes, with control chars escaped.
- URL-typed values always mask the userinfo password: `postgres://app:****@db:5432/app`. If a URL-typed value **fails to parse**, it is hidden entirely (`value hidden (unparseable URL)`), because the password can't be located.
- `.env` parse errors and findings report `file:line` and the key, never the line's content.
- **Lists:** a list value is **never** printed, whole or per element. Element errors cite the index only: `element #2: out of range 1..65535`. A list is secret if either the list or its `of` type is secret, or detection marks the name.
- Every message is built by envbouncer from the rule, never by echoing a parser's error string. Go's `url.Parse` and `strconv` errors embed the input, so they must not be passed through.
- The JSON output follows the same rules.

## 8. `*_FILE` resolution (`--resolve-files`)

Off by default. When it's on, for each schema var `X`:
- `X_FILE` is resolved only if `X` is in the schema, `X_FILE` is **not** in the schema, and `X` doesn't have `file=false`. This way a real `LOG_FILE=/var/log/app.log` is never treated as a reference.
- **Trigger:** this follows the docker-library `file_env` convention, and "set" here means **set and non-empty**. An empty `X_FILE` counts as unset, so nothing is resolved. An empty `X` counts as unset too, so `X=""` plus a non-empty `X_FILE` resolves the file. `allowEmpty` does not affect resolution.
- `X` and `X_FILE` both set and non-empty → error for `X` ("both X and X_FILE set").
- Only `X_FILE` set and non-empty → read the file (max 1 MiB) and strip **one** trailing `\n` or `\r\n`. The content becomes `X`'s value for validation. A missing or unreadable file → error for `X`, naming the path but never the content.
- File content containing a NUL byte → error for `X` (`file contains NUL byte`), because env strings can't hold NUL. The content is never printed.
- Resolution is per var and all-or-nothing. **Only a successful resolution changes the child env:** `X=<content>` is set and `X_FILE` is removed. On a resolution error (conflict, unreadable, NUL) the child env keeps `X` and `X_FILE` exactly as they were. This also applies under `--warn-only`, where the app then starts with its original env for that var.
- It applies to `--env-file` mode too (paths resolve relative to cwd).

## 9. Normalization (`--normalize`)

Exec mode only. Off by default. For **valid** values only, it rewrites the value passed to the app:
- `bool` (non-strict) → `true` / `false`
- `enum(…, ci)` → the member as spelled in the schema

Nothing else is normalized. Durations, URLs and numbers could change meaning or break an app's parser. Whitespace trimming is out too, because values are never trimmed (§6.1).

## 10. `.env` file parsing (`--env-file`, `init --from`)

envbouncer's own parser (no third-party dotenv lib), dotenv/compose semantics:
- `KEY=VALUE` lines with an optional `export ` prefix. Blank lines and full-line `#` comments are ignored. Whitespace around the key and the `=` is allowed and trimmed.
- **Unquoted values:** surrounding whitespace is trimmed, and ` #…` (whitespace then `#`) starts a comment. `${VAR}` and `$VAR` are expanded.
- **Single-quoted values:** literal, can span lines.
- **Double-quoted values:** can span lines. The escapes are `\n \r \t \" \\ \$`, and `${VAR}` is expanded.
- **Expansion** forms are `${VAR}`, `$VAR`, `${VAR:-default}` and `${VAR-default}`. They resolve from **earlier keys in the same file only**, never the process env, so host vars can't quietly satisfy a CI check. An undefined var expands to the empty string, which then fails a required rule as missing. Other `${…}` forms (`${VAR:?msg}`, `${VAR:+x}`, …) → exit 2. `$(…)` and backticks are kept **literally** and never executed.
- **After a closing quote** only whitespace, or whitespace plus a `#` comment, may follow. `A="abc"junk` → exit 2. A quote char that isn't the first char of an unquoted value is literal: `A=ab"c` → `ab"c`.
- **Unknown escapes** in double quotes (`"\d"`) → exit 2. Single quotes have no escapes and can't contain `'`.
- **`$VAR` boundary:** the name is the longest `[A-Za-z_][A-Za-z0-9_]*` run after `$`. A `$` not followed by a name char or `{` is literal (`a$`, `$1`, `$-`).
- **`${VAR:-default}` / `${VAR-default}`:** the default is literal text up to the first `}`. Nested expansion (`${A:-${B}}`, `${A:-$B}`) → exit 2. `${}` or an invalid name inside `${…}` → exit 2.
- **Exit 2 (parse errors):** a line without `=`, an unterminated quote, an unterminated `${`, plus every exit-2 case listed above.
- **Validation findings (exit 1, with `file:line`):** duplicate keys (both lines reported; the last one wins for validation), and invalid key names (not `[A-Za-z_][A-Za-z0-9_]*`).

## 11. Exec mode

Triggered by `-- CMD [ARGS…]`. It follows the gosu/chamber pattern:

1. Parse args. `--` with nothing after it → exit 2.
2. Resolve `CMD` with `exec.LookPath` **before** validating. Not found → 127, not executable → 126, with the message on stderr. Keep Go's refusal to run a `PATH` match in the current directory (`exec.ErrDot`).
3. During validation, install a SIGTERM/SIGINT handler that exits `128+N`. As PID 1 we have no default handlers, and `docker stop` would otherwise hang.
4. Validate. On failure without `--warn-only`, print the report and exit 1.
5. Build the child env: start from `os.Environ()`, apply `*_FILE` resolution and normalization if enabled, and remove `ENVBOUNCER_*`. Nothing else is added.
6. `signal.Reset()`, then `syscall.Exec(resolvedPath, [CMD as typed, ARGS…], env)`. No fork, no shell. The app becomes PID 1 with the same stdio/TTY.
7. If `syscall.Exec` itself fails → print the error, exit 126.

Docs recommend `docker run --init`, or `ENTRYPOINT ["tini","--","envbouncer",…,"--","app"]`, for zombie reaping. Example Dockerfile:

```dockerfile
COPY --from=envbouncer /envbouncer /usr/local/bin/envbouncer
COPY env.schema.yaml /etc/envbouncer/env.schema.yaml
ENV ENVBOUNCER_SCHEMA=/etc/envbouncer/env.schema.yaml
ENTRYPOINT ["envbouncer", "--resolve-files", "--"]
CMD ["/app/server"]
```

## 12. Output

Text goes to stderr. Colour only when stderr is a TTY and `NO_COLOR` is unset. Errors are grouped and sorted by name within each group:
- `missing`: kind `missing`
- `invalid`: kinds `invalid`, `file-conflict`, `file-unreadable`
- `env file`: kinds `duplicate`, `bad-key`, shown with `file:line`

The type column shows the type name only (`port`), not its options.

```
envbouncer: 3 problems (schema: /etc/envbouncer/env.schema.yaml)

missing
  DATABASE_URL   postgres-url      not set
invalid
  API_KEY        string            value hidden (secret): shorter than 32 characters — Stripe secret key
  PORT           port              "80800" out of range 1..65535
```

On success: `envbouncer: ok (12 vars checked)` on stderr, unless `-q`. With `--warn-only`, the header says `envbouncer: 3 problems (warn-only, continuing)`.

`--format json` writes to **stdout**, but in exec mode it writes to **stderr**, so the app's stdout stays clean. Text output is suppressed:
```json
{"ok":false,"warnOnly":false,"checked":12,
 "problems":[{"var":"PORT","type":"port","kind":"invalid","message":"\"80800\" out of range 1..65535"},
             {"var":"FOO","kind":"duplicate","message":"duplicate key","source":".env","line":7}]}
```
`kind` is one of `missing invalid duplicate bad-key file-conflict file-unreadable` (NUL content counts as `file-unreadable`). Schema/usage errors (exit 2) are plain text on stderr in both formats.

## 13. `envbouncer init`

Drafts a schema from values. **Values are never written**, only types.

- `--from FILE`: parse a `.env` file (§10).
- `--from-env`: use the process env. Either `--prefix P` (only vars starting with P), or a built-in skip list: `PATH HOME HOSTNAME TERM SHELL SHLVL PWD OLDPWD USER LOGNAME LANG LANGUAGE TZ _` and `LC_*`.
- Exactly one of `--from` / `--from-env`.
- **Type guessing**, first match wins. It's conservative and never guesses enums or lists:
  1. empty → `NAME?: string`
  2. `true`/`false` (any case) → `bool`
  3. int syntax → `port` if a name word is `PORT` and the value is 1–65535, else `int`
  4. float syntax → `number`
  5. `time.ParseDuration` succeeds and the value contains a letter → `duration`
  6. URL with a scheme and a host → the matching preset (`postgres-url`, …), else `url`
  7. bare email → `email`
  8. JSON object/array (starts with `{` or `[`) and valid → `json`
  9. otherwise → `string`
- Secrets aren't annotated, because name detection already covers them.
- Output: YAML on stdout, keys in source order (file) or sorted (env), with a header comment: `# generated by envbouncer init from <source> — review before use`. `-o FILE` writes the file and refuses to overwrite without `--force`.

## 14. Constraints & build

- Go (current stable). `CGO_ENABLED=0` static binaries for linux/amd64 and linux/arm64, plus darwin.
- Dependencies: stdlib + one YAML library (`go.yaml.in/yaml/v3` or `goccy/go-yaml`; builder's choice). CLI uses stdlib `flag`. No cobra.
- The YAML parser must preserve key order (needed for deterministic output and `init`).
- Startup cost: negligible (no network, no reflection-heavy frameworks).

## 15. Decided by the user vs. my calls

**User decided:** approach B; same syntax inline and in the file; varlock-style tunable presets including DB URL flavours; exec mode, secure and best-practice; check-only by default; `--resolve-files` opt-in, with a way to have a literal `*_FILE` var; `bool(strict)`; opt-in normalization; auto-secret by name *words*, overridable; an `init` command from `.env` or the env; no drift or file comparison.

**My calls (open to correction):**
- Name `envbouncer`. Required by default with `?` for optional. `check` is the default subcommand.
- Empty = missing; values never trimmed.
- `--env-file` replaces the process env (no merging), and is not allowed with exec.
- `--warn-only` doesn't cover schema errors.
- Normalization limited to bool and ci-enum. Whitespace trimming dropped (earlier proposal) because of the never-trim rule.
- The exact secret word list, the `init` skip list and the type-guessing order.
- Inline rule replaces a file rule for the same var.
- Exit-code table. JSON output on stdout (stderr in exec mode), text on stderr.
- From the builder check: `pattern` unanchored (JSON Schema semantics); two-stage rule parsing; quoted tokens always positional; `default` implies optional; unparseable URL values hidden entirely; `.env` expansion from file keys only, undefined → empty; output groups as listed in §12.

## 16. Left to the builder

Package layout, YAML library choice, test organization (table tests per type, parser tests, golden output tests, an exec test that runs the built binary against `/bin/sh -c`), module path (placeholder `github.com/kosovojs/envbouncer`), release tooling (out of scope for v1), and the wording of error messages within the §12 shape.
