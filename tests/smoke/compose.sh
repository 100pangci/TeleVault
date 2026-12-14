#!/usr/bin/env bash
# Deploy the Compose files from scratch and exercise the first-run web API.
#
# Usage: tests/smoke/compose.sh [existing|independent|all]
#
# Environment:
#   TELEVAULT_IMAGE   application image (default: televault:check)
#   V2RAYN_IMAGE      v2rayN WebAPI image for the independent deployment
#                     (default: televault-webapi:ci, built by ci-webapi.sh)
#   PORT              host WebUI port (default 18081)
#   SUDO              privilege command for cleaning container-owned host files
#                     (default sudo)
#
# The test uses Docker Compose, host directories through compose.host.yaml,
# host user namespaces (Docker's default for these files) and the fixed
# televault-internal network. It refuses to run if the fixed network or volume
# names already exist, so it cannot overwrite a real deployment.
set -euo pipefail

mode=${1:-all}
case $mode in existing|independent|all) ;; *) echo "usage: $0 [existing|independent|all]" >&2; exit 2;; esac
image=${TELEVAULT_IMAGE:-televault:check}
proxy_image=${V2RAYN_IMAGE:-televault-webapi:ci}
port=${PORT:-18081}
sudo_cmd=${SUDO:-sudo}
root=$(cd -- "$(dirname -- "$0")/../.." && pwd)
base=$(mktemp -d "${TMPDIR:-/tmp}/televault-compose.XXXXXX")
project="televault-smoke-$$"
compose_existing="$root/deploy/compose/compose.existing-proxy.yaml"
compose_independent="$root/deploy/compose/compose.yaml"
compose_host="$root/deploy/compose/compose.host.yaml"
running=0
network_created=0
active_compose=

fail() {
    printf '::error::compose smoke: %s\n' "$*" >&2
    exit 1
}
for command in docker curl jq openssl; do
    command -v "$command" >/dev/null 2>&1 || fail "$command is required"
done
docker compose version >/dev/null 2>&1 || fail "docker compose v2 is required"
docker image inspect "$image" >/dev/null 2>&1 || fail "image not found: $image"

cleanup() {
    if ((running)); then
        docker compose -p "$project" -f "${active_compose:-$compose_independent}" -f "$compose_host" down -v --remove-orphans >/dev/null 2>&1 || true
    fi
    # Only remove networks this invocation created. The fixed volumes are
    # project-scoped and were removed by "down -v"; never delete a fixed volume
    # explicitly here, because a preflight failure must not touch existing data.
    if ((network_created)); then
        docker network rm televault-internal >/dev/null 2>&1 || true
    fi
    # The container writes 0700 subdirectories under /data as UID 10001, which
    # the invoking user cannot traverse after the test. Remove the disposable
    # tree with privileges if the plain removal fails.
    if ! rm -rf -- "$base" 2>/dev/null; then
        $sudo_cmd rm -rf -- "$base" >/dev/null 2>&1 || true
    fi
}
trap cleanup EXIT HUP INT TERM

# Never take ownership of a real deployment's fixed names. In particular, do
# not remove anything here: this check runs before any Compose resource exists.
if docker network inspect televault-internal >/dev/null 2>&1; then
    fail "network televault-internal already exists; run this test on a clean host"
fi
if docker network inspect televault-egress >/dev/null 2>&1; then
    fail "network televault-egress already exists; run this test on a clean host"
fi
for volume in televault-data televault-staging televault-archive televault-v2rayn-data; do
    if docker volume inspect "$volume" >/dev/null 2>&1; then
        fail "volume $volume already exists; run this test on a clean host"
    fi
done
if [[ $mode == independent || $mode == all ]]; then
    docker image inspect "$proxy_image" >/dev/null 2>&1 ||
        fail "v2rayN image not found: $proxy_image (run scripts/ci-webapi.sh first)"
fi

for name in data staging archive; do
    mkdir -p "$base/$name"
    # The image runs as UID 10001 in the host user namespace. This disposable
    # directory is only used for the duration of the test.
    chmod 0777 "$base/$name"
done
export TELEVAULT_DATA_HOST="$base/data"
export TELEVAULT_STAGING_HOST="$base/staging"
export TELEVAULT_ARCHIVE_HOST="$base/archive"
export TELEVAULT_USERNS_MODE=host
# Exercise the published host address, never the container bridge address.
export TELEVAULT_BIND=0.0.0.0 TELEVAULT_PORT="$port" TELEVAULT_UI_HOST=nas.test
host_ip=$(hostname -I | awk '{for (i=1;i<=NF;i++) if ($i ~ /^[0-9]+\./) {print $i; exit}}')
[[ -n $host_ip ]] || fail "no host IPv4 address"
export TELEVAULT_IMAGE="$image"

wait_ready() {
    local origin=$1
    for _ in {1..60}; do
        if curl --noproxy "*" -fsS "$origin/api/session" -o "$base/session.json" 2>/dev/null; then
            return 0
        fi
        sleep 1
    done
    docker compose -p "$project" -f "$active_compose" -f "$compose_host" logs --no-color >&2 || true
    fail "web interface did not become ready on $origin"
}

api_setup() {
    local origin=$1
    docker cp "$(docker compose -p "$project" -f "$active_compose" -f "$compose_host" ps -q televault):/data/setup-token" "$base/setup-token"
    curl --noproxy "*" -fsS -c "$base/cookies" -H 'Content-Type: application/json' -H "Origin: $origin" \
        -d "$(jq -n --rawfile token "$base/setup-token" '{Create:true, Password:"Smoke-Test-Password-2026", SetupToken:$token}')" \
        "$origin/api/login" >"$base/login.json"
    local csrf
    csrf=$(jq -er '.CSRF | select(length > 0)' "$base/login.json") || fail "login did not return a CSRF token"
    curl --noproxy "*" -fsS -b "$base/cookies" -H 'Content-Type: application/json' -H "Origin: $origin" -H "X-CSRF: $csrf" \
        -d '{"Targets":[{"Name":"archive","Path":"/archive","Strategy":"direct","Device":"","FSType":"","MinFree":0}]}' \
        "$origin/api/storage_save" >"$base/save.json"
    curl --noproxy "*" -fsS -b "$base/cookies" -H 'Content-Type: application/json' -H "Origin: $origin" -H "X-CSRF: $csrf" \
        -d '{}' "$origin/api/storage" >"$base/storage.json"
    jq -e '.Targets[] | select(.Name == "archive" and .Path == "/archive" and .Strategy == "direct")' \
        "$base/storage.json" >/dev/null || fail "direct /archive target was not saved"
    jq -e '.Status.archive.Ready == true' "$base/storage.json" >/dev/null ||
        fail "/archive is not writable through the Compose host mount"
}

# Use a positive control before attempting forbidden destinations. Unlike
# wget, a TCP connect cannot mistake an HTTP refusal for network isolation.
check_isolation() {
    local id=$1
    shift
    docker run --rm --network "container:$id" python:3.13-alpine python -c '
import socket
import sys

with socket.create_connection(("127.0.0.1", 8080), timeout=3):
    pass
for endpoint in sys.argv[1:]:
    host, port = endpoint.rsplit(":", 1)
    try:
        with socket.create_connection((host, int(port)), timeout=3):
            sys.exit("Unexpected direct connectivity to " + endpoint)
    except OSError:
        pass
' "$@" || fail "network isolation probe failed"
}

check_common() {
    local file=$1
    local origin="http://$host_ip:$port"
    local id
    id=$(docker compose -p "$project" -f "$file" -f "$compose_host" ps -q televault)
    [[ -n $id ]] || fail "TeleVault container was not created"
    wait_ready "$origin"
    curl --noproxy "*" -fsS "http://127.0.0.1:$port/api/session" >/dev/null
    [[ $(curl --noproxy "*" -s -o /dev/null -w "%{http_code}" -H "Host: attacker.example" "$origin/api/session") == 403 ]] || fail "untrusted Host accepted"
    curl --noproxy "*" -fsS -H "Host: nas.test:$port" "$origin/api/session" >/dev/null || fail "trusted name rejected"
    curl --noproxy "*" -fsS -H "Host: [2001:db8::1]:$port" "$origin/api/session" >/dev/null || fail "IPv6 Host rejected"
    [[ $(curl --noproxy "*" -s -o /dev/null -w "%{http_code}" -H 'Content-Type: application/json' -H 'Origin: http://attacker.example' -d '{"Create":true,"Password":"Smoke-Test-Password-2026"}' "$origin/api/login") == 403 ]] || fail "cross-origin setup accepted"
    [[ $(curl --noproxy "*" -s -o /dev/null -w "%{http_code}" -H 'Content-Type: application/json' -H "Origin: $origin" -d '{"Create":true,"Password":"Smoke-Test-Password-2026"}' "$origin/api/login") == 403 ]] || fail "setup without token accepted"
    curl --noproxy "*" -fsS "$origin/" -o "$base/index.html"
    grep -q 'id="app"' "$base/index.html" || fail "embedded web interface is missing"
    api_setup "$origin"
    test -s "$TELEVAULT_DATA_HOST/tasks.db" || fail "Compose deployment did not persist /data/tasks.db"
    test -s "$TELEVAULT_DATA_HOST/admin.json" || fail "Compose deployment did not persist /data/admin.json"

    # No generic egress route.
    [[ $(docker inspect -f '{{len .NetworkSettings.Networks}}' "$id") -eq 1 ]] ||
        fail "TeleVault must join exactly one network"
    docker inspect -f '{{json .NetworkSettings.Networks}}' "$id" |
        jq -e 'has("televault-internal")' >/dev/null ||
        fail "TeleVault is not on televault-internal"
    [[ $(docker network inspect -f '{{.Internal}}' televault-internal) == true ]] ||
        fail "televault-internal is not isolated"
    [[ $(docker inspect -f '{{.State.Running}}' "$id") == true ]] || fail "TeleVault stopped"
    # A real process in TeleVault's network namespace cannot dial the public
    # Internet or the forwarder's separate ingress-network address.
    forward=$(docker compose -p "$project" -f "$file" -f "$compose_host" ps -q ui-forward)
    ingress_ip=$(docker inspect -f '{{range $name, $net := .NetworkSettings.Networks}}{{if ne $name "televault-internal"}}{{$net.IPAddress}}{{end}}{{end}}' "$forward")
    [[ -n $ingress_ip ]] || fail "forwarder missing ingress address"
    # Prove the probe works using the local UI socket first. An image pull,
    # namespace setup or a broken probe must fail the smoke test.
    check_isolation "$id" "$ingress_ip:8080" "1.1.1.1:443"
}

if [[ $mode != independent ]]; then
    echo "compose smoke: existing proxy deployment"
    active_compose=$compose_existing
    docker network create --internal televault-internal >/dev/null
    network_created=1
    running=1
    docker compose -p "$project" -f "$compose_existing" -f "$compose_host" up -d --no-build
    check_common "$compose_existing"
    # Rebind the published forwarder to a custom loopback-only port and
    # recreate the application while retaining its data and administrator.
    export TELEVAULT_BIND=127.0.0.1 TELEVAULT_PORT=$((port + 1))
    docker compose -p "$project" -f "$compose_existing" -f "$compose_host" up -d --no-deps --force-recreate ui-forward televault
    local_origin="http://127.0.0.1:$TELEVAULT_PORT"
    wait_ready "$local_origin"
    [[ $(curl --noproxy "*" -s -o /dev/null -w "%{http_code}" "http://$host_ip:$TELEVAULT_PORT/api/session") == 000 ]] || fail "loopback binding exposed on host IP"
    jq -e '.Create == false' "$base/session.json" >/dev/null || fail "administrator lost after recreation"
    curl --noproxy "*" -fsS -H 'Content-Type: application/json' -H "Origin: $local_origin" -d '{"Password":"Smoke-Test-Password-2026"}' "$local_origin/api/login" >/dev/null || fail "existing administrator cannot log in"
    export TELEVAULT_BIND=0.0.0.0 TELEVAULT_PORT="$port"
    docker compose -p "$project" -f "$compose_existing" -f "$compose_host" down -v --remove-orphans >/dev/null
    running=0
    docker network rm televault-internal >/dev/null
    network_created=0
    if [[ $mode == all ]]; then
        for name in data staging archive; do mkdir -m 0777 "$base/second-$name"; done
        export TELEVAULT_DATA_HOST="$base/second-data" TELEVAULT_STAGING_HOST="$base/second-staging" TELEVAULT_ARCHIVE_HOST="$base/second-archive"
    fi
fi
if [[ $mode == existing ]]; then
    printf 'compose smoke passed: existing proxy\n'
    exit 0
fi

echo "compose smoke: independent deployment"
active_compose=$compose_independent
export V2RAYN_IMAGE="$proxy_image"
export V2RAYN_WEB_API_KEY
V2RAYN_WEB_API_KEY=$(openssl rand -hex 24)
running=1
docker compose -p "$project" -f "$compose_independent" -f "$compose_host" up -d --no-build
check_common "$compose_independent"

proxy_id=$(docker compose -p "$project" -f "$compose_independent" -f "$compose_host" ps -q v2rayn)
[[ -n $proxy_id ]] || fail "v2rayN container was not created"
# Docker Compose creates the environment-sourced secret as a 0400 file owned by
# UID 10001, which is exactly what the non-root WebAPI process can read.
docker compose -p "$project" -f "$compose_independent" -f "$compose_host" \
    exec -T v2rayn stat -c '%u:%g %a' /run/secrets/v2rayn_web_api_key >"$base/secret.txt"
[[ $(cat "$base/secret.txt") == "10001:10001 400" ]] ||
    fail "v2rayN secret is not 10001:10001 0400: $(cat "$base/secret.txt")"
docker compose -p "$project" -f "$compose_independent" -f "$compose_host" \
    exec -T v2rayn bash -c 'cat /run/secrets/v2rayn_web_api_key' >"$base/secret-value"
[[ $(cat "$base/secret-value") == "$V2RAYN_WEB_API_KEY" ]] || fail "v2rayN secret was not delivered intact"
docker compose -p "$project" -f "$compose_independent" -f "$compose_host" \
    exec -T v2rayn bash -c 'test -s /licenses/v2rayn/LICENSE && test -s /licenses/v2rayn/SOURCE && grep -q "GENERAL PUBLIC LICENSE" /licenses/v2rayn/LICENSE' ||
    fail "v2rayN GPL license or source offer is missing from the image"

# With the real proxy stopped, a process in TeleVault's namespace must not be
# able to fall back to a direct TCP connection to a Telegram DC.
docker stop "$proxy_id" >/dev/null
id=$(docker compose -p "$project" -f "$compose_independent" -f "$compose_host" ps -q televault)
check_isolation "$id" "149.154.167.51:443"

docker compose -p "$project" -f "$compose_independent" -f "$compose_host" down -v --remove-orphans >/dev/null
running=0
network_created=0
active_compose=

printf 'compose smoke passed: existing proxy and independent deployments\n'
