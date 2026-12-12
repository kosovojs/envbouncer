#!/bin/sh
# Black-box tests against a published envbouncer image.
# usage: e2e/image.sh <image> [expected-version]   (DOCKER=podman to override)
set -eu

[ $# -ge 1 ] || { echo "usage: $0 <image> [expected-version]" >&2; exit 2; }
IMAGE=$1
VERSION=${2:-}
DOCKER=${DOCKER:-docker}
COPY_TAG=envbouncer-e2e-copy:local
BIN=/usr/local/bin/envbouncer

TMP=$(mktemp -d)
trap '$DOCKER rmi -f "$COPY_TAG" >/dev/null 2>&1 || true; rm -rf "$TMP"' EXIT INT TERM
chmod 755 "$TMP"  # mktemp is 700; the nonroot uid (65532) must traverse it

FAILED=0
OUT=
fail() { echo "FAIL $1${2:+ ($2)}"; FAILED=1; }

# check NAME WANT_RC WANT_SUBSTR|"" DOCKER_RUN_ARGS...  (sets OUT; stdout+stderr merged)
check() {
  name=$1 want=$2 sub=$3; shift 3
  rc=0
  OUT=$($DOCKER run --rm "$@" 2>&1) || rc=$?
  if [ "$rc" -ne "$want" ]; then
    fail "$name" "exit $rc, want $want: $OUT"
  elif [ -n "$sub" ] && ! printf '%s' "$OUT" | grep -qF -- "$sub"; then
    fail "$name" "output lacks '$sub': $OUT"
  else
    echo "PASS $name"
  fi
}

# refute NAME SUBSTR: previous OUT must not contain SUBSTR
refute() {
  if printf '%s' "$OUT" | grep -qF -- "$2"; then fail "$1" "output contains '$2': $OUT"; else echo "PASS $1"; fi
}

# version
if [ -n "$VERSION" ]; then
  check "version" 0 "envbouncer $VERSION" "$IMAGE" version
else
  check "version" 0 "envbouncer " "$IMAGE" version
fi

# non-root
user=$($DOCKER image inspect -f '{{.Config.User}}' "$IMAGE")
case $user in nonroot*|65532*) echo "PASS non-root user ($user)" ;; *) fail "non-root user" "got '$user'" ;; esac

# inline rules
check "inline ok" 0 "ok" -e PORT=8080 "$IMAGE" 'PORT: port'
check "inline invalid" 1 "PORT" -e PORT=80 "$IMAGE" 'PORT: port(min=1024)'
check "missing required" 1 "not set" "$IMAGE" 'PORT: port'
check "optional unset" 0 "" "$IMAGE" 'X?: int'
check "bad rule is usage error" 2 "" "$IMAGE" 'X: nosuchtype'

# secret redaction
check "secret redacted" 1 "DB_PASSWORD" -e DB_PASSWORD=hunter2 "$IMAGE" 'DB_PASSWORD: int'
refute "secret not leaked" hunter2
check "secret redacted (json)" 1 "DB_PASSWORD" -e DB_PASSWORD=hunter2 "$IMAGE" --format json 'DB_PASSWORD: int'
refute "secret not leaked (json)" hunter2

# json output
check "json invalid" 1 '"ok":false' -e PORT=80 "$IMAGE" --format json 'PORT: port(min=1024)'
if command -v jq >/dev/null 2>&1; then
  if printf '%s' "$OUT" | jq -e '.ok == false and .problems[0].var == "PORT"' >/dev/null 2>&1; then
    echo "PASS json parses (jq)"
  else
    fail "json parses (jq)" "$OUT"
  fi
fi
check "json ok" 0 '"ok":true' -e PORT=8080 "$IMAGE" --format json 'PORT: port'

# quiet
check "quiet ok" 0 "" -e PORT=8080 "$IMAGE" -q 'PORT: port'
[ -z "$OUT" ] && echo "PASS quiet is silent" || fail "quiet is silent" "$OUT"

# schema file via ENVBOUNCER_SCHEMA and -s
mkdir "$TMP/schema" "$TMP/secrets"
chmod 755 "$TMP/schema" "$TMP/secrets"
printf 'PORT: port(min=1024)\nLOG_LEVEL?: enum(debug, info)\n' >"$TMP/schema/env.schema.yaml"
printf 'sekrit-value\n' >"$TMP/secrets/api_key"
chmod 644 "$TMP/schema/env.schema.yaml" "$TMP/secrets/api_key"
check "schema via ENVBOUNCER_SCHEMA ok" 0 "ok" -v "$TMP/schema:/s:ro" -e ENVBOUNCER_SCHEMA=/s/env.schema.yaml -e PORT=8080 "$IMAGE"
check "schema via ENVBOUNCER_SCHEMA invalid" 1 "PORT" -v "$TMP/schema:/s:ro" -e ENVBOUNCER_SCHEMA=/s/env.schema.yaml -e PORT=80 "$IMAGE"
check "schema via -s" 1 "LOG_LEVEL" -v "$TMP/schema:/s:ro" -e PORT=8080 -e LOG_LEVEL=trace "$IMAGE" -s /s/env.schema.yaml
check "schema missing file" 2 "" -e ENVBOUNCER_SCHEMA=/nope.yaml "$IMAGE"

# *_FILE resolution
check "resolve-files ok" 0 "ok" -v "$TMP/secrets:/run/secrets:ro" -e API_KEY_FILE=/run/secrets/api_key "$IMAGE" --resolve-files 'API_KEY: string(min=8)'
check "resolve-files invalid, content hidden" 1 "API_KEY" -v "$TMP/secrets:/run/secrets:ro" -e API_KEY_FILE=/run/secrets/api_key "$IMAGE" --resolve-files 'API_KEY: int'
refute "file content not leaked" sekrit-value
check "resolve-files off by default" 1 "not set" -v "$TMP/secrets:/run/secrets:ro" -e API_KEY_FILE=/run/secrets/api_key "$IMAGE" 'API_KEY: string'
check "resolve-files via env var" 0 "ok" -v "$TMP/secrets:/run/secrets:ro" -e API_KEY_FILE=/run/secrets/api_key -e ENVBOUNCER_RESOLVE_FILES=1 "$IMAGE" 'API_KEY: string'
check "resolve-files unreadable" 1 "cannot read the file named by API_KEY_FILE" -e API_KEY_FILE=/run/secrets/nope "$IMAGE" --resolve-files 'API_KEY: string'
refute "unreadable path not printed" /run/secrets/nope

# exec mode on distroless: the child is envbouncer itself
check "exec runs child" 0 "envbouncer $VERSION" -e PORT=8080 "$IMAGE" 'PORT: port' -- "$BIN" version
check "exec validation fails, child not run" 1 "PORT" -e PORT=80 "$IMAGE" 'PORT: port(min=1024)' -- "$BIN" version
refute "child did not run" "envbouncer $VERSION"
check "exec not found" 127 "" -e PORT=8080 "$IMAGE" 'PORT: port' -- /nope
check "exec not executable" 126 "" -v "$TMP/secrets:/run/secrets:ro" -e PORT=8080 "$IMAGE" 'PORT: port' -- /run/secrets/api_key

# COPY --from pattern into a busybox image (has a shell)
$DOCKER build -q -t "$COPY_TAG" - >/dev/null <<EOF
FROM busybox
COPY --from=$IMAGE $BIN $BIN
ENTRYPOINT ["$BIN"]
EOF
check "copy: version" 0 "envbouncer " "$COPY_TAG" version
check "copy: exec child runs" 0 "child-ran" -e PORT=8080 "$COPY_TAG" 'PORT: port' -- sh -c 'echo child-ran'
check "copy: ENVBOUNCER_* stripped from child" 0 "none" \
  -e PORT=8080 -e ENVBOUNCER_RESOLVE_FILES=1 -e ENVBOUNCER_WARN_ONLY=0 "$COPY_TAG" 'PORT: port' -- sh -c 'env | grep ENVBOUNCER || echo none'
refute "no ENVBOUNCER in child env" ENVBOUNCER
check "copy: child exit code propagates" 7 "" -e PORT=8080 "$COPY_TAG" 'PORT: port' -- sh -c 'exit 7'
check "copy: failing validation skips child" 1 "PORT" -e PORT=80 "$COPY_TAG" 'PORT: port(min=1024)' -- sh -c 'echo child-ran'
refute "copy: child not run" child-ran
check "copy: *_FILE resolved into child env" 0 "val=sekrit-value" -v "$TMP/secrets:/run/secrets:ro" -e API_KEY_FILE=/run/secrets/api_key "$COPY_TAG" --resolve-files -q 'API_KEY: string' -- sh -c 'echo val=$API_KEY; echo file=${API_KEY_FILE:-unset}'
check "copy: *_FILE removed from child env" 0 "file=unset" -v "$TMP/secrets:/run/secrets:ro" -e API_KEY_FILE=/run/secrets/api_key "$COPY_TAG" --resolve-files -q 'API_KEY: string' -- sh -c 'echo val=$API_KEY; echo file=${API_KEY_FILE:-unset}'

if [ "$FAILED" -ne 0 ]; then echo "e2e: FAILED"; exit 1; fi
echo "e2e: all passed"
