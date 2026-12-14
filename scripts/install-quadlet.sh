#!/usr/bin/env bash
# Install TeleVault Quadlet units for the current rootless user.
#
# Usage:
#   scripts/install-quadlet.sh [--image IMAGE] [--archive HOST_DIR] [--with-proxy]
#
# --image       Override Image= (default: ghcr.io/100pangci/televault:latest).
# --archive     Host directory mapped to the container archive root /archive.
#               Default: ~/.local/share/televault/archive.
# --with-proxy  Install the independent v2rayN WebAPI units too. Omit this flag
#               to use an existing proxy attached to televault-internal with
#               the network alias v2rayn.
#
# The image contains tdl. For removable storage, propagate mounts below the
# archive parent and register the submount in the WebUI. Existing unit files
# are not replaced. Services are not started.
set -euo pipefail

image=
bind=${TELEVAULT_BIND:-0.0.0.0}
port=${TELEVAULT_PORT:-8086}
archive_host=
with_proxy=0
while [ "$#" -gt 0 ]; do
    case $1 in
        --image)
            [ "$#" -ge 2 ] || { echo "--image requires a value" >&2; exit 2; }
            image=$2
            shift 2
            ;;
        --archive)
            [ "$#" -ge 2 ] || { echo "--archive requires a value" >&2; exit 2; }
            archive_host=$2
            shift 2
            ;;
        --with-proxy) with_proxy=1; shift ;;
        -h|--help)
            sed -n '2,16p' "$0" | sed 's/^# \{0,1\}//'
            exit 0
            ;;
        *)
            echo "usage: $0 [--image IMAGE] [--archive HOST_DIR] [--with-proxy]" >&2
            exit 2
            ;;
    esac
done

repo_root=$(cd -- "$(dirname -- "$0")/.." && pwd)
units=${XDG_CONFIG_HOME:-$HOME/.config}/containers/systemd
data=$HOME/.local/share/televault
archive_host=${archive_host:-$data/archive}
umask 077
if [[ -n "$image" && ! "$image" =~ ^[a-zA-Z0-9._/@:-]+$ ]]; then
    printf 'Invalid image reference\n' >&2
    exit 2
fi
if [[ $archive_host != /* || ! $archive_host =~ ^/[a-zA-Z0-9_./@+-]+$ ]]; then
    printf 'Invalid archive directory: use a normalized absolute path without spaces\n' >&2
    exit 2
fi
if [[ ! $bind =~ ^[0-9a-fA-F:.]+$ && ! $bind =~ ^\[[0-9a-fA-F:.]+\]$ ]] || [[ ! $port =~ ^[0-9]{1,5}$ ]] || ((10#$port < 1 || 10#$port > 65535)); then
    printf 'Invalid TELEVAULT_BIND or TELEVAULT_PORT\n' >&2
    exit 2
fi
# Podman requires brackets around IPv6 addresses in PublishPort.
if [[ $bind == *:* && $bind != \[*\] ]]; then
    bind="[$bind]"
fi
port=$((10#$port))
files=("$units/vault.network" "$units/televault.container")
if ((with_proxy)); then files+=("$units/vault-out.network" "$units/v2rayn-data.volume" "$units/v2rayn.container"); fi
for file in "${files[@]}"; do
    if [[ -e "$file" || -L "$file" ]]; then printf 'Already exists: %s\n' "$file" >&2; exit 1; fi
done

mkdir -p "$units" "$data" "$data/data" "$data/staging" "$archive_host"
chmod 700 "$data/data" "$data/staging"
if [[ $archive_host == "$data/archive" ]]; then chmod 700 "$archive_host"; fi

cp "$repo_root/deploy/quadlet/vault.network" "$units/vault.network"
cp "$repo_root/deploy/quadlet/televault.container" "$units/televault.container"
sed -i "s|^PublishPort=.*|PublishPort=$bind:$port:8080|" "$units/televault.container"
if [[ $archive_host != "$data/archive" ]]; then
    sed -i "s|^Volume=%h/.local/share/televault/archive:/archive:z,rslave$|Volume=$archive_host:/archive:z,rslave|" \
        "$units/televault.container"
fi
if [ -n "$image" ]; then
    sed -i "s|^Image=.*|Image=$image|" "$units/televault.container"
    case $image in
        localhost/*|127.0.0.1/*)
            sed -i 's|^Pull=missing$|Pull=never|' "$units/televault.container"
            sed -i '/^AutoUpdate=registry$/d' "$units/televault.container"
            ;;
    esac
fi

if [ "$with_proxy" -eq 1 ]; then
    cp "$repo_root/deploy/quadlet/vault-out.network" "$units/vault-out.network"
    cp "$repo_root/deploy/quadlet/v2rayn-data.volume" "$units/v2rayn-data.volume"
    cp "$repo_root/deploy/quadlet/v2rayn.container" "$units/v2rayn.container"
    if ! podman secret inspect televault-webapi >/dev/null 2>&1; then
        printf 'warning: create the proxy secret before starting v2rayn.service:\n' >&2
        printf '  podman secret create televault-webapi /path/to/management-key\n' >&2
    fi
else
    printf 'Existing proxy mode: attach the proxy container to %s with alias v2rayn.\n' \
        'televault-internal'
fi

if command -v systemctl >/dev/null 2>&1; then
    systemctl --user daemon-reload
fi

printf 'Quadlet units installed in %s\n' "$units"
printf 'Data directories: %s\n' "$data"
printf 'Archive target: %s (container path /archive, strategy direct, rslave)\n' "$archive_host"
printf 'Next: systemctl --user start televault.service\n'
if [ "$with_proxy" -eq 1 ]; then
    printf 'Proxy: systemctl --user start v2rayn.service\n'
fi
