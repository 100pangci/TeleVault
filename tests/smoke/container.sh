#!/usr/bin/env bash
# Verify a built TeleVault OCI image without external services.
#
# Usage: tests/smoke/container.sh [IMAGE]
#
# The script starts the image with a read-only root filesystem and disposable
# data, staging and archive volumes, exercises the zero-config web interface,
# checks the license bundle, creates the first administrator and saves the
# default direct archive target at /archive. It never contacts Telegram.
#
# Environment:
#   CONTAINER_ENGINE  docker (default) or podman
#   IMAGE             image reference when no positional argument is given
#   PORT              host loopback port (default 18080)
set -euo pipefail

engine=${CONTAINER_ENGINE:-docker}
image=${1:-${IMAGE:-localhost/televault:dev}}
port=${PORT:-18080}
tmp=$(mktemp -d "${TMPDIR:-/tmp}/televault-smoke.XXXXXX")
container=
name=
cleanup() {
    # Use only IDs returned by this invocation. -v removes anonymous volumes.
    if [[ -n "$container" ]]; then "$engine" rm -fv "$container" >/dev/null 2>&1 || true; fi
    if [[ -n "$name" ]]; then "$engine" rm -fv "$name" >/dev/null 2>&1 || true; fi
    rm -rf -- "$tmp"
}
trap cleanup EXIT HUP INT TERM

fail() {
    printf 'container smoke: %s\n' "$*" >&2
    exit 1
}
for command in "$engine" curl jq tar; do
    command -v "$command" >/dev/null 2>&1 || fail "$command is required"
done
"$engine" image inspect "$image" >/dev/null 2>&1 || fail "image not found: $image"

# 1. Image contract: non-root user, zero-config environment and volumes.
[[ $("$engine" image inspect -f '{{.Config.User}}' "$image") == "10001:10001" ]] ||
    fail "image must run as 10001:10001"
envs=$("$engine" image inspect -f '{{range .Config.Env}}{{println .}}{{end}}' "$image")
for entry in TV_DATA=/data TV_LISTEN=:8080 HOME=/data TMPDIR=/data; do
    grep -qxF "$entry" <<<"$envs" || fail "missing environment: $entry"
done
volumes=$("$engine" image inspect -f '{{range $k, $_ := .Config.Volumes}}{{println $k}}{{end}}' "$image")
for path in /data /staging /archive; do
    grep -qxF "$path" <<<"$volumes" || fail "missing volume declaration: $path"
done

# 2. Directory ownership is fixed in the image, before any volume is created.
container=$("$engine" create "$image")
"$engine" export "$container" >"$tmp/rootfs.tar"
tar --numeric-owner -tvf "$tmp/rootfs.tar" >"$tmp/rootfs.txt"
for path in data staging archive; do
    grep -Eq " 10001/10001 .* (\\./)?$path/$" "$tmp/rootfs.txt" ||
        fail "/$path is not owned by 10001:10001 in the image"
done

# 3. The pinned tdl binary and its license are baked into the image.
pinned_tdl=$(sed -n 's/^ARG TDL_VERSION=//p' Containerfile)
[[ -n $pinned_tdl ]] || fail "cannot read the tdl pin from Containerfile"
tdl_full=$("$engine" run --rm --network none --entrypoint /opt/tdl/tdl "$image" version)
tdl_version=${tdl_full%%$'\n'*}
[[ $tdl_version == "Version: $pinned_tdl" ]] ||
    fail "built-in tdl does not report $pinned_tdl: $tdl_version"
"$engine" cp "$container:/licenses/tdl/LICENSE" "$tmp/tdl-LICENSE"
"$engine" cp "$container:/licenses/tdl/SOURCE" "$tmp/tdl-SOURCE"
"$engine" rm -v "$container" >/dev/null
container=
grep -q 'AFFERO GENERAL PUBLIC LICENSE' "$tmp/tdl-LICENSE" || fail "tdl AGPL text is missing"
grep -Fq "github.com/100pangci/tdl/tree/v$pinned_tdl" "$tmp/tdl-SOURCE" || fail "tdl source offer is missing"

# 4. Run the zero-config server with a read-only root filesystem.
name=$("$engine" run -d --read-only \
    --cap-drop=ALL --security-opt no-new-privileges \
    -p "127.0.0.1:$port:8080" "$image")
for _ in {1..30}; do
    if curl -fsS "http://127.0.0.1:$port/api/session" -o "$tmp/session.json"; then break; fi
    sleep 1
done
jq -e '.Create == true and .CSRF == ""' "$tmp/session.json" >/dev/null ||
    fail "first-run session is not available"
curl -fsS "http://127.0.0.1:$port/" -o "$tmp/index.html"
grep -q 'id="app"' "$tmp/index.html" || fail "embedded web interface is missing"
curl -fsS "http://127.0.0.1:$port/licenses.md" -o "$tmp/served-licenses.md"
grep -q 'MIT' "$tmp/served-licenses.md" || fail "embedded license bundle is missing"

# 5. License artifacts are present inside the image.
"$engine" cp "$name:/licenses/LICENSE" "$tmp/LICENSE"
"$engine" cp "$name:/licenses/THIRD_PARTY.md" "$tmp/THIRD_PARTY.md"
"$engine" cp "$name:/licenses/webui/licenses.md" "$tmp/webui-licenses.md"
"$engine" cp "$name:/licenses/go/MODULES.txt" "$tmp/MODULES.txt"
grep -q 'Mozilla Public License' "$tmp/LICENSE" || fail "MPL-2.0 text is missing"
grep -q 'Go module dependencies' "$tmp/THIRD_PARTY.md" || fail "third-party notices are missing"
grep -q '@vue/' "$tmp/webui-licenses.md" || fail "web dependency licenses are missing"
grep -q 'modernc.org/sqlite' "$tmp/MODULES.txt" || fail "Go license inventory is incomplete"

# 6. First-run setup writes /data and a direct /archive target must be ready.
origin="http://127.0.0.1:$port"
"$engine" cp "$name:/data/setup-token" "$tmp/setup-token"
curl -fsS -c "$tmp/cookies" -H 'Content-Type: application/json' -H "Origin: $origin" \
    -d "$(jq -n --rawfile token "$tmp/setup-token" '{Create:true, Password:"Smoke-Test-Password-2026", SetupToken:$token}')" \
    "$origin/api/login" >"$tmp/login.json"
csrf=$(jq -er '.CSRF | select(length > 0)' "$tmp/login.json")
curl -fsS -b "$tmp/cookies" -H 'Content-Type: application/json' -H "Origin: $origin" -H "X-CSRF: $csrf" \
    -d '{"Targets":[{"Name":"archive","Path":"/archive","Strategy":"direct","Device":"","FSType":"","MinFree":0}]}' \
    "$origin/api/storage_save" >"$tmp/save.json"
curl -fsS -b "$tmp/cookies" -H 'Content-Type: application/json' -H "Origin: $origin" -H "X-CSRF: $csrf" \
    -d '{}' "$origin/api/storage" >"$tmp/storage.json"
jq -e '.Targets[] | select(.Name == "archive" and .Path == "/archive" and .Strategy == "direct")' \
    "$tmp/storage.json" >/dev/null || fail "default direct /archive target was not saved"
jq -e '.Status.archive.Ready == true' "$tmp/storage.json" >/dev/null ||
    fail "/archive is not writable as a direct target"

# 7. First-run state is durable and the process still runs.
"$engine" cp "$name:/data/admin.json" "$tmp/admin.json"
"$engine" cp "$name:/data/tasks.db" "$tmp/tasks.db"
test -s "$tmp/admin.json" || fail "administrator credentials were not persisted"
test -s "$tmp/tasks.db" || fail "storage targets were not persisted in tasks.db"
[[ $("$engine" inspect -f '{{.State.Running}}' "$name") == true ]] ||
    fail "container stopped during acceptance"

printf 'container smoke passed: %s\n' "$image"
