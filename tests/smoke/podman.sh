#!/usr/bin/env bash
# Verify rootless Podman bind propagation and both mount strategies.
#
# Usage: tests/smoke/podman.sh [IMAGE]
#
# The script starts the image as a rootless Podman container with keep-id and
# rslave on /archive, mounts a real tmpfs below the host archive directory
# AFTER the container starts, makes the parent search-only, then saves the
# directory using each mount strategy and waits for Ready.
#
# Environment:
#   CONTAINER_ENGINE  podman (default)
#   PORT              host WebUI port (default 18082)
#   SUDO              privilege command for the host tmpfs mount (default sudo)
#
# SELinux relabels the new tmpfs with container_file_t when SELinux is enabled.
set -euo pipefail

engine=${CONTAINER_ENGINE:-podman}
image=${1:-${IMAGE:-televault:check}}
port=${PORT:-18082}
sudo_cmd=${SUDO:-sudo}
name="televault-podman-$$"
base=$(mktemp -d "${TMPDIR:-/tmp}/televault-podman.XXXXXX")
mounted=0
running=0
network_created=0

fail() {
    printf '::error::podman smoke: %s\n' "$*" >&2
    exit 1
}
cleanup() {
    if ((running)); then
        "$engine" rm -f "$name" >/dev/null 2>&1 || true
    fi
    if ((network_created)); then
        "$engine" network rm televault-internal >/dev/null 2>&1 || true
    fi
    if ((mounted)); then
        chmod 700 "$base/archive" || true
        $sudo_cmd umount "$base/archive/disk" >/dev/null 2>&1 || true
    fi
    rm -rf -- "$base"
}
trap cleanup EXIT HUP INT TERM

for command in "$engine" curl jq findmnt; do
    command -v "$command" >/dev/null 2>&1 || fail "$command is required"
done
[[ $engine == podman ]] || fail "this test requires Podman"
[[ $($engine info --format '{{.Host.Security.Rootless}}') == true ]] ||
    fail "Podman is not running rootless"
$engine image inspect "$image" >/dev/null 2>&1 || fail "image not found: $image"
if $engine network inspect televault-internal >/dev/null 2>&1; then
    fail "network televault-internal already exists; run this test on a clean host"
fi
$engine network create --internal televault-internal >/dev/null
network_created=1

mkdir -p "$base/data" "$base/staging" "$base/archive"
chmod 700 "$base/data" "$base/staging" "$base/archive"
# Rootless keep-id maps container UID 10001 to the invoking user, so these
# directories remain owned by the unprivileged caller on the host.
$engine run -d --name "$name" --read-only \
    --cap-drop=ALL --security-opt no-new-privileges \
    --userns=keep-id:uid=10001,gid=10001 \
    --network televault-internal \
    -p "0.0.0.0:$port:8080" \
    -v "$base/data:/data:Z" \
    -v "$base/staging:/staging:z" \
    -v "$base/archive:/archive:z,rslave" \
    "$image" >/dev/null
running=1

host_ip=$(hostname -I | awk '{for (i=1;i<=NF;i++) if ($i ~ /^[0-9]+\./) {print $i; exit}}')
[[ -n $host_ip ]] || fail "no host IPv4 address"
origin="http://$host_ip:$port"
for _ in {1..60}; do
    if curl --noproxy "*" -fsS "$origin/api/session" -o "$base/session.json" 2>/dev/null; then break; fi
    sleep 1
done
jq -e '.Create == true' "$base/session.json" >/dev/null || fail "web interface did not start"

# Mount after the container exists: only rslave can propagate this mount.
mkdir -p "$base/archive/disk"
if [[ $EUID -eq 0 ]]; then
    mount -t tmpfs -o "size=16m,mode=0700,uid=$(id -u),gid=$(id -g)" tmpfs "$base/archive/disk"
else
    $sudo_cmd mount -t tmpfs -o "size=16m,mode=0700,uid=$(id -u),gid=$(id -g)" tmpfs "$base/archive/disk"
fi
mounted=1
if command -v selinuxenabled >/dev/null 2>&1 && selinuxenabled; then
    $sudo_cmd chcon -Rt container_file_t "$base/archive/disk"
fi

read -r device fstype <<<"$(findmnt -n -o MAJ:MIN,FSTYPE -T "$base/archive/disk")"
[[ $device =~ ^[0-9]+:[0-9]+$ && $fstype == tmpfs ]] ||
    fail "cannot read the tmpfs mount basis: $device $fstype"

curl --noproxy "*" -fsS -c "$base/cookies" -H 'Content-Type: application/json' -H "Origin: $origin" \
    -d "$(jq -n --rawfile token "$base/data/setup-token" '{Create:true, Password:"Smoke-Test-Password-2026", SetupToken:$token}')" \
    "$origin/api/login" >"$base/login.json"
csrf=$(jq -er '.CSRF | select(length > 0)' "$base/login.json") || fail "login did not return a CSRF token"
# Reproduce the permission shape of an SELinux mnt_t archive parent: the
# container can reach the mounted child but cannot open the parent for reading.
chmod 111 "$base/archive"
if (cd "$base/archive" && ls -a . >/dev/null 2>&1); then
    fail "archive parent is still readable"
fi
for strategy in mount_auto mount_confirm; do
    curl --noproxy "*" -fsS -b "$base/cookies" -H 'Content-Type: application/json' -H "Origin: $origin" -H "X-CSRF: $csrf" \
        -d "{\"Targets\":[{\"Name\":\"disk\",\"Path\":\"/archive/disk\",\"Strategy\":\"$strategy\",\"Device\":\"$device\",\"FSType\":\"$fstype\",\"MinFree\":0}]}" \
        "$origin/api/storage_save" >"$base/save.json"

    ready=false
    for _ in {1..30}; do
        curl --noproxy "*" -fsS -b "$base/cookies" -H 'Content-Type: application/json' -H "Origin: $origin" -H "X-CSRF: $csrf" \
            -d '{}' "$origin/api/storage" >"$base/storage.json"
        if jq -e --arg strategy "$strategy" \
            '.Status.disk.Ready == true and any(.Targets[]; .Name == "disk" and .Strategy == $strategy)' \
            "$base/storage.json" >/dev/null; then
            ready=true
            break
        fi
        sleep 1
    done
    if [[ $ready != true ]]; then
        $engine logs "$name" >&2 || true
        fail "$strategy target did not propagate through rootless rslave"
    fi
done
test -s "$base/data/tasks.db" || fail "storage target was not persisted"

printf 'podman smoke passed: rootless rslave mount_auto and mount_confirm targets are Ready with a search-only parent\n'
