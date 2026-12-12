# envbouncer

A single static Go binary that checks environment variables against rules and fails loudly when they are wrong. Its main use is as a Docker `ENTRYPOINT`: it validates the container env, then `exec`s your app, so a container with bad config never starts. It also works on its own, in CI or against a local `.env` file.

An app started with `PORT=banana`, `DATABASE_URL=` or a short `API_KEY` usually fails deep inside its runtime, far from the cause. envbouncer moves that failure to second zero and prints one report that lists every problem. Secret values are never printed.

```sh
PORT=80 envbouncer 'PORT: port(min=1024)' 'DATABASE_URL: postgres-url(db)'
envbouncer 'PORT: port(min=1024)' -- ./server    # validate, then exec ./server
```

```
envbouncer: 2 problems

missing
  DATABASE_URL  postgres-url  not set
invalid
  PORT          port          "80" out of range 1024..65535
```

## Install

Prebuilt binaries (linux amd64/arm64/armv7, macOS amd64/arm64, windows amd64) are on the [Releases](https://github.com/kosovojs/envbouncer/releases) page, with a `SHA256SUMS` file:

```sh
base=https://github.com/kosovojs/envbouncer/releases/latest/download
curl -fsSLO $base/envbouncer-linux-amd64 -O $base/SHA256SUMS
grep ' envbouncer-linux-amd64$' SHA256SUMS | sha256sum -c -
install -m 0755 envbouncer-linux-amd64 /usr/local/bin/envbouncer
```

Or with Go:

```sh
go install github.com/kosovojs/envbouncer/cmd/envbouncer@latest
```

Or Docker (`ghcr.io/kosovojs/envbouncer`, linux amd64/arm64/arm-v7):

```sh
docker run --rm -e PORT=8080 ghcr.io/kosovojs/envbouncer 'PORT: port'
```

Image tags per git tag `vX.Y.Z`: `X.Y.Z`, `X.Y`, `X` (from v1 on), `latest` (stable tags only, not `-rc.1` etc.), and `sha-<commit>`. Pin `X.Y.Z` or `X.Y` in production.

## Docker

```dockerfile
FROM gcr.io/distroless/static:nonroot
COPY --from=ghcr.io/kosovojs/envbouncer:0.1 /usr/local/bin/envbouncer /usr/local/bin/envbouncer
COPY env.schema.yaml /etc/envbouncer/env.schema.yaml
COPY server /app/server
ENV ENVBOUNCER_SCHEMA=/etc/envbouncer/env.schema.yaml
ENTRYPOINT ["/usr/local/bin/envbouncer", "--resolve-files", "--"]
CMD ["/app/server"]
```

`distroless/static:nonroot` runs as the `nonroot` user. It has no libc, so the app binary must be static (`CGO_ENABLED=0` for Go). Everything after `--` is the command. envbouncer resolves it with `PATH` lookup first (not found: exit 127, found but not executable: exit 126), then validates. If validation fails it prints the report and exits 1. If it passes, envbouncer replaces itself with the app through `execve`: no fork and no shell. The app becomes PID 1 with the same stdio, and its exit code is the container's exit code. The child env is the container env, plus resolved `*_FILE` values and `--normalize` rewrites when enabled, with every `ENVBOUNCER_*` var removed. Nothing else is added. While validating, SIGTERM and SIGINT exit with `128+N`, so `docker stop` does not hang.

`ENV ENVBOUNCER_SCHEMA=…`, `ENVBOUNCER_WARN_ONLY` and `ENVBOUNCER_RESOLVE_FILES` can be overridden with `docker run -e`. To pin them, put `-s FILE`, `--warn-only=false` and `--resolve-files` (or `--resolve-files=false`) in the `ENTRYPOINT`: a flag wins over its env var. An env var with an invalid boolean value still exits 2.

**Use `docker run --init` or tini.** envbouncer does not reap zombies or forward signals once it has exec'd, because by then the app *is* PID 1. If your app spawns children, run the container with `docker run --init`, or put tini in front (copy a static tini binary into the image, since `distroless/static` has none):

```dockerfile
ENTRYPOINT ["tini", "--", "/usr/local/bin/envbouncer", "--resolve-files", "--"]
CMD ["/app/server"]
```

Add `-q` to the entrypoint to drop the `envbouncer: ok (N vars checked)` line from the container log. Exec mode is unix only (`check` also runs on Windows).

## Releasing

Push a tag: `git tag v0.2.0 && git push origin v0.2.0`. That builds and pushes the Docker image (`docker.yml`) and builds the binaries, then creates the GitHub release with them plus `SHA256SUMS` (`release.yml`; tags with `-` become prereleases). If the release already exists (made in the UI), the files are attached to it instead.

Both workflows can also be run by hand from the Actions tab. Run on a tag, they publish like a tag push; run on a branch, binaries are only workflow artifacts. A manual Docker run on a branch only gets `<branch>` and `sha-<commit>` tags. On a stable tag it also moves `latest`, so only re-run the newest tag by hand.

`e2e/image.sh <image> [version]` runs the image tests; CI runs them on amd64 and arm64 after each push.

## Build

Static builds (there is no Makefile; releases are built by `.github/workflows/release.yml`):

```sh
CGO_ENABLED=0 GOOS=<os> GOARCH=<arch> go build -trimpath \
  -ldflags "-s -w -X main.version=$(git describe --tags --always)" \
  -o dist/envbouncer-<os>-<arch> ./cmd/envbouncer
```

The only dependency outside the standard library is `go.yaml.in/yaml/v3`.

## CLI

```
envbouncer [check] [flags] [RULE...] [-- CMD [ARGS...]]
envbouncer init   (--from FILE | --from-env [--prefix P]) [-o FILE [--force]]
envbouncer version
```

`check` is the default subcommand. Flags may be written as `-flag` or `--flag`, before or after the rules (`envbouncer 'PORT: port' -q` works).

| flag | env var | meaning |
|---|---|---|
| `-s`, `--schema FILE` | `ENVBOUNCER_SCHEMA` | Schema file. With no schema and no inline rules, envbouncer looks for `env.schema.yaml`, `env.schema.yml`, `env.schema.json` in the current directory. Nothing found: exit 2. A schema file with no rules: exit 2, even when inline rules are given. A discovered candidate that cannot be accessed (permission error, dangling or looping symlink): exit 2. |
| `--env-file FILE` | | Validate this `.env` file *instead of* the process env (max 16 MiB). Not allowed with `-- CMD`. |
| `--resolve-files` | `ENVBOUNCER_RESOLVE_FILES=1` | Resolve `NAME_FILE` vars (see below). |
| `--normalize` | | Exec mode only: pass normalized values to the app (see below). |
| `--warn-only` | `ENVBOUNCER_WARN_ONLY=1` | Report validation failures, but exit 0 / exec anyway. |
| `--format text\|json` | | Output format, default `text`. |
| `-q`, `--quiet` | | No output on success. |

Flags win over their env vars. The boolean env vars accept `true/false/1/0/yes/no/on/off/t/f` in any case. Inline rules and schema-file rules combine. An inline rule for a var that is also in the file replaces the file's rule entirely.

| exit code | meaning |
|---|---|
| 0 | valid (or `--warn-only`) |
| 1 | validation failed |
| 2 | usage error, bad schema, unparseable `.env` file, unreadable file |
| 126 | exec target not executable, or `execve` failed |
| 127 | exec target not found |
| (app's) | after a successful exec, the app *is* the process |

`--warn-only` covers validation failures only. A broken schema is a bug in the image, so it still exits 2.

## Rules

```
NAME[?]: TYPE[(arg, arg, ...)]
```

```sh
'PORT: port(min=1024)'
'DATABASE_URL: postgres-url'
'LOG_LEVEL?: enum(debug, info, warn, error, ci)'
'API_KEY: string(min=32, pattern="^sk_", secret)'   # unanchored: "contains sk_"; write ^...$ for a full match
'ALLOWED_HOSTS: list(of=host, sep=",")'
'FEATURE_X: bool(strict)'
```

- **Vars are required by default.** `?` after the name makes one optional. `default=V` also makes it optional.
- An arg is `name=value`, a bare flag (`secret`, `strict`, `ci`, `exists`, `db`, `allowEmpty`, meaning `=true`), or a positional value. Only `enum` takes positional values.
- `'...'` and `"..."` are fully literal, with no escapes. To include a quote, use the other kind. Quoting forces a positional value, so `enum('ci', prod)` has a member called `ci`. In the shell, wrap the whole rule in the other kind of quotes.
- Boolean options take only `true`/`false` (`secret=false`).
- `schemes` splits on `|` (`schemes=http|https`). String options are never split, so `pattern='a|b'` is a regex alternation.
- Types nest only where a type is expected: `list(of=port(min=1024), sep=';')`.
- Schema errors (exit 2): unknown types or options, wrong option value types, duplicate vars (`TOKEN` and `TOKEN?`), duplicate options, `min` > `max`, `port(min=0)`, an invalid scheme name in `schemes`, an unquoted enum member containing `=`, enum members that differ only by case under `ci`, an empty option name in the object form. The message names the var and the offending token.

### Schema file

YAML (JSON works too). The top level maps var names to rules. A rule is the same type expression as inline, or an object:

```yaml
$schema: ./envbouncer.schema.json        # optional, for editor autocomplete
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

The object keys are `type` (required), the generic options and that type's options. `required: false` equals the `?` suffix. `required: true` is the default, and it conflicts with `?` and with `default`. Enum members go in `values: [a, b]`, `schemes` takes a string or a list, and `list.of` takes a string or an object. Keys starting with `$` are reserved and ignored. Any other key that is not a var name is an error. Duplicate keys, YAML anchors/aliases and multi-document files are rejected.

`envbouncer.schema.json` in this repo is a JSON Schema (draft 2020-12) of this file format, for editor autocomplete. It checks string rules only loosely, by pattern. envbouncer itself reports the precise error.

### Generic options (any type)

| option | meaning |
|---|---|
| `secret` / `secret=false` | force secret on/off (overrides name detection); `secret=false` is also what makes a `string`/`json` value printable |
| `default=V` | documentation only: makes the var optional and is shown in invalid-value messages of non-secret vars (never for lists, and for `string`/`json` only with `secret=false`), redacted like a value (URL password masked, omitted entirely if it would be hidden). **Not** injected into the env. |
| `allowEmpty` | the empty string is a valid value (skips type checks) |
| `desc=TEXT` | shown next to errors for this var |
| `file=false` | never resolve `NAME_FILE` for this var |

An **unset** var is always missing. A var **set to `""`** also counts as missing unless `allowEmpty` is set. A missing required var is an error, and a missing optional var is skipped. **Values are never trimmed:** `" 8080"` is not an int.

### Types

| type | accepts | options |
|---|---|---|
| `string` | anything | `min`, `max` (length in runes), `pattern` (Go RE2, **not** anchored), `startsWith`, `endsWith` |
| `int` | `-?(0\|[1-9][0-9]*)` that fits int64. No `+`, leading zeros, `_`, hex or exponent | `min`, `max` |
| `number` | decimal float. No NaN, Inf, hex or `_` | `min`, `max` |
| `bool` | `true/false/1/0/yes/no/on/off/t/f`, any case | `strict`: only lowercase `true`/`false` |
| `enum(a, b, ...)` | exact match against one of the members (at least one, no duplicates) | `ci`: case-insensitive for ASCII letters |
| `port` | an int in 1..65535 | `min`, `max` (narrow the range) |
| `url` | parses, has a scheme and a host, and any port is 0..65535 | `schemes=a\|b`, `host=false` (allow no host, e.g. `file:`) |
| `postgres-url` | `url(schemes=postgres\|postgresql)` | `db`: require a database name |
| `mysql-url` | `url(schemes=mysql)` (URL form, not the Go driver DSN) | `db` |
| `redis-url` | `url(schemes=redis\|rediss)` | |
| `amqp-url` | `url(schemes=amqp\|amqps)` | |
| `email` | one bare address, no display name | |
| `host` | an RFC 1123 hostname or an IP literal | |
| `ip` | an IPv4 or IPv6 address | `version=4\|6` |
| `duration` | Go duration with a unit (`30s`, `1h30m`). `30` and `0` fail | `min`, `max` (durations) |
| `uuid` | canonical 8-4-4-4-12 hex, any case | `version=1..8` |
| `json` | valid JSON in valid UTF-8 | |
| `list` | value split on `sep`. Each element is non-empty and valid against `of` | `of=TYPE` (default `string`), `sep=X` (default `,`), `min`, `max` (element count) |
| `path` | a non-empty string | `exists`, `kind=file\|dir` (implies `exists`) |

Presets are types with tuned defaults, and your options override them: `postgres-url(schemes=postgres)`.

## Secrets

A var is secret if any word of its name, in any case, is one of `password passwd pass pwd secret token key apikey credential credentials auth private salt passphrase passcode`, or ends in `password`, `passwd`, `passphrase`, `secret`, `token`, `apikey`, `secretkey` or `privatekey` (`SSLPASSWORD`, `ACCESSTOKEN_V2`). Trailing digits and a plural `s` are ignored (`API_KEY2`, `TOKENS`). Words split on `_`, `-` and `.`. So `DB_PASSWORD`, `GITHUB_TOKEN` and `STRIPE_API_KEY` are secret, and `PASSENGER_COUNT` and `MONKEY` are not. This errs on the side of hiding (`MAX_TOKENS` counts as secret); use `secret=false` to show such a var. `secret` / `secret=false` overrides the detection.

- For a secret var, messages describe the rule only, never the value, its length or its prefix: `value hidden (secret): shorter than 32 characters`.
- Values of `string` and `json` vars are hidden unless the rule says `secret=false`: `value hidden (set secret=false to show): shorter than 3 characters`. Values of the other types are shown quoted, cut at 60 runes, with control characters escaped.
- Any other value with an `@` and a `:` before the last `@` (`app:pw@tcp(db)/x`, `user:pw@host`) is hidden: `value hidden (possible credentials)`. `a@b.com` is shown. This check still applies to `string(secret=false)` vars and to the other shown types.
- A URL value (URL-typed, or any value containing `://` or starting with `//`) is shown as `scheme://host` only: userinfo becomes `****@` and any path, query or fragment becomes `/…`, e.g. `"postgres://****@db:5432/…" missing database name`. A value that does not parse is hidden (`value hidden (unparseable URL)`). A URL with an `@` outside a parsed `user:password@` is hidden (`value hidden (possible credentials)`). So is a URL with more than one raw `@` (percent-encode `@` in passwords as `%40`). Otherwise, a value without a scheme (a keyword DSN in a URL-typed var, `//host/path`) is hidden as `value hidden (no URL scheme)`.
- A list value is never printed. Element errors give the 1-based index only: `element #2: empty`. Its `default` is not printed either.
- A value read from a `*_FILE` is always hidden.
- With `--env-file`, a value containing any `$VAR` / `${…}` substitution (including a `${VAR:-default}` default) is always hidden, whatever its type and even with `secret=false`: `value hidden (built by .env expansion)`.
- `.env` problems report `file:line` and the key, never the line's content. An invalid key is shown as `(invalid key)` in text and `"var": ""` in JSON.
- JSON output follows the same rules.

## `*_FILE` resolution (`--resolve-files`)

Off by default. It follows the docker-library `file_env` convention. For each schema var `X`:

- `X_FILE` is used only if `X` is in the schema, `X_FILE` is **not** in the schema, and `X` does not have `file=false`. A real `LOG_FILE=/var/log/app.log` var is therefore never treated as a reference.
- "Set" means set and non-empty. With only `X_FILE` set, the file is read (max 128 KiB, the kernel limit for one environment variable), one trailing `\n` or `\r\n` is stripped, and the content is validated as `X`.
- Both `X` and `X_FILE` set: error (`both X and X_FILE set`). An unreadable file is an error that names the variable, never the path. A file containing a NUL byte is an error. Content is never printed.
- Only a successful resolution changes the child env: `X=<content>` is set and `X_FILE` is removed. On an error, `X` and `X_FILE` are passed on unchanged, also under `--warn-only`. An empty file is not a resolution (unless `allowEmpty`).
- It applies in `--env-file` mode too, with paths relative to the current directory.

```sh
docker run -e API_KEY_FILE=/run/secrets/api_key -v ./api_key:/run/secrets/api_key:ro myimage
```

## `--normalize`

Exec mode only, off by default. For valid values, it rewrites what the app receives: a non-strict `bool` becomes `true`/`false` (`DEBUG=YES` becomes `DEBUG=true`), and an `enum(..., ci)` value becomes the member as spelled in the schema. Nothing else is touched.

## `.env` files (`--env-file`, `init --from`)

envbouncer has its own parser with dotenv/compose semantics. It is not Docker's `--env-file` format, which keeps quotes literally.

- `KEY=VALUE` lines, with an optional `export ` prefix. Blank lines and `#` comment lines are skipped. CRLF line endings and a UTF-8 BOM are handled.
- Unquoted values are trimmed, and ` #` (whitespace, then `#`) starts a comment, so `PASS=abc#123` keeps its `#`. Single quotes are literal. Double quotes allow `\n \r \t \" \\ \$`. Both kinds of quotes can span lines.
- `$VAR`, `${VAR}`, `${VAR:-default}` and `${VAR-default}` expand from **earlier keys in the same file only**, never from the process env. An undefined var expands to `""`. `$(...)` and backticks are never run; they stay in the value as text (a `$VAR` inside them is still expanded). An expanded value may be at most 1 MiB, and all expanded values together at most 16 MiB (lines with an invalid key count too).
- Exit 2: a line without `=`, an unterminated quote or `${`, text after a closing quote, an unknown escape, nested or other `${...}` forms (`${A:?x}`).
- Exit 1 findings, with `file:line`: duplicate keys (both lines are reported, and the last value is validated) and invalid key names.

## Output

Text goes to stderr, in colour when stderr is a terminal and `NO_COLOR` is unset. Problems are grouped (`missing`; `invalid`; `env file`) and sorted by name. Invalid-value messages of non-secret vars include their `default` when it is safe to show. Lists and `string`/`json` vars without `secret=false` never show it.

```
envbouncer: 5 problems (schema: env.schema.yaml)

missing
  DATABASE_URL  postgres-url  not set
invalid
  API_KEY       string        value hidden (secret): shorter than 32 characters — Stripe secret key
  LOG_LEVEL     enum          "trace" not one of debug, info, warn, error
  PORT          port          "80800" out of range 1024..65535
  TIMEOUT       duration      "0" not a duration (unit required, e.g. 30s) (default: "30s")
```

```
envbouncer: 4 problems (schema: env.schema.yaml)

missing
  API_KEY        string  empty — Stripe secret key
env file
  (invalid key)  .env:3  invalid key name
  PORT           .env:1  duplicate key
  PORT           .env:4  duplicate key
```

On success it prints `envbouncer: ok (12 vars checked)`, or nothing with `-q`. With `--warn-only` the header reads `envbouncer: 1 problem (warn-only, continuing)`.

`--format json` writes one line to stdout. In exec mode it goes to stderr, so the app's stdout stays clean:

```json
{"ok":false,"warnOnly":false,"checked":5,"problems":[{"var":"API_KEY","type":"string","kind":"invalid","message":"value hidden (secret): shorter than 32 characters — Stripe secret key"},{"var":"DATABASE_URL","type":"postgres-url","kind":"invalid","message":"\"postgres://****@db:5432\" missing database name"},{"var":"PORT","type":"port","kind":"invalid","message":"\"80800\" out of range 1024..65535"}]}
```

`kind` is one of `missing`, `invalid`, `duplicate`, `bad-key`, `file-conflict`, `file-unreadable`. Invalid problems of non-secret vars with a showable default carry a `default` field. CLI errors (exit 2) are always one plain-text line on stderr: `envbouncer: <message>`.

## `envbouncer init`

Drafts a schema from existing values. Only types are written, never values.

```sh
envbouncer init --from .env -o env.schema.yaml
envbouncer init --from-env --prefix APP_
```

```yaml
# generated by envbouncer init from ".env" — review before use
PORT: port
DEBUG: bool
TIMEOUT: duration
DATABASE_URL: postgres-url
ADMIN: email
FEATURES: json
EMPTY?: string
NAME: string
```

- Use exactly one of `--from FILE` and `--from-env`. `--prefix` keeps only names with that prefix and needs `--from-env`. Without it, `--from-env` skips `PATH HOME HOSTNAME TERM SHELL SHLVL PWD OLDPWD USER LOGNAME LANG LANGUAGE TZ _` and `LC_*`.
- Keys keep file order (`--from`) or are sorted (`--from-env`). `-o FILE` refuses to overwrite without `--force`.
- Type guessing, first match wins: empty → `NAME?: string`; `true`/`false` → `bool`; integer → `port` (if a name word is `PORT` and the value is 1..65535) or `int`; float → `number`; duration with a unit → `duration`; URL with a scheme and host → its preset or `url`; bare email → `email`; JSON object or array → `json`; otherwise `string`. It never guesses enums or lists, and does not mark secrets (name detection covers them).

## Behaviour details

Decisions the spec left open:

- `envbouncer.schema.json` has no per-type conditionals: options are checked loosely, and envbouncer reports the precise error.
- An empty arg (`enum(a,,b)`, `enum(a,)`) or an unquoted empty value (`min=`) is an error. Use `''` for an empty value.
- `enum` needs at least one member, with no duplicates.
- `file` and `host` are not bare flags, so `enum(file, dir)` has two members.
- List element numbers in messages are 1-based.
- YAML anchors and aliases are schema errors, `$` keys included.
- `type` is required in the object form.
- `.env` files: a leading UTF-8 BOM is stripped and `\r\n` becomes `\n` before parsing.
- In `${VAR:-default}` the default is literal text up to the first `}`, with no escape processing.
- Header parts are joined by `; `: `(schema: PATH; warn-only, continuing)`.
- A required var set to `""` is reported as `missing` with the message `empty`.
- Colour needs a real terminal (an ioctl check), so `/dev/null` and pipes get none.
- A `PATH` match in the current directory is refused (exit 127), as Go's `exec.ErrDot` does.
- `--normalize` without `-- CMD` is a usage error (exit 2).
- `init`: `--prefix` without `--from-env` is a usage error. Repeated `.env` keys keep the position of the first and the value of the last. Invalid keys are skipped with a warning on stderr. `--from-env` skips names that are not valid var names.
