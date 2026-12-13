#!/usr/bin/env bash
# Install TeleVault Quadlet units for the current rootless user.
#
# Usage:
#   scripts/install-quadlet.sh [--image IMAGE] [--with-proxy] [--local-storage] [--with-tdl]
#
# --image   Override Image= (default: localhost/televault:dev).
# --with-proxy
#           Also install the v2rayN WebAPI units. Build the proxy image and
#           create the televault-webapi secret first (see README).
#
# --local-storage  Build and install the host agent for a private local archive.
# --with-tdl       Install the checksum-pinned external tdl release.
# Existing unit files are not replaced. Services are not started.
set -euo pipefail

image=
with_proxy=0
local_storage=0
with_tdl=0
while [ "$#" -gt 0 ]; do
    case $1 in
        --image)
            [ "$#" -ge 2 ] || { echo "--image requires a value" >&2; exit 2; }
            image=$2
            shift 2
            ;;
        --local-storage) local_storage=1; shift ;;
        --with-tdl) with_tdl=1; shift ;;
        --with-proxy)
            with_proxy=1
            shift
            ;;
        -h|--help)
            sed -n '2,12p' "$0" | sed 's/^# \{0,1\}//'
            exit 0
            ;;
        *)
            echo "usage: $0 [--image IMAGE] [--with-proxy] [--local-storage] [--with-tdl]" >&2
            exit 2
            ;;
    esac
done

repo_root=$(cd -- "$(dirname -- "$0")/.." && pwd)
units=${XDG_CONFIG_HOME:-$HOME/.config}/containers/systemd
data=$HOME/.local/share/televault
umask 077
if [[ -n "$image" && ! "$image" =~ ^[a-zA-Z0-9._/@:-]+$ ]]; then
    printf 'Invalid image reference\n' >&2
    exit 2
fi
files=("$units/vault.network" "$units/televault.container")
if ((with_proxy)); then files+=("$units/vault-out.network" "$units/v2rayn-data.volume" "$units/v2rayn.container"); fi
if ((with_tdl)); then files+=("$data/tdl"); fi
if ((local_storage)); then
    config=$HOME/.config/televault/agent.toml
    service=$HOME/.config/systemd/user/televault-storage.service
    binary=$HOME/.local/bin/televault-storage
    files+=("$service" "$config" "$binary" "$data/archive")
    [[ "$HOME" =~ ^/[a-zA-Z0-9_./-]+$ ]] || { printf 'Unsupported home path for generated TOML\n' >&2; exit 2; }
fi
for file in "${files[@]}"; do
    if [[ -e "$file" || -L "$file" ]]; then printf 'Already exists: %s\n' "$file" >&2; exit 1; fi
done
mkdir -p "$data"
if ((with_tdl)); then bash "$repo_root/scripts/fetch-tdl.sh" "$data/tdl"; fi

mkdir -p "$units" "$data/data" "$data/staging" "$data/tdl"
chmod 700 "$data/data" "$data/staging"

cp "$repo_root/deploy/quadlet/vault.network" "$units/vault.network"
cp "$repo_root/deploy/quadlet/televault.container" "$units/televault.container"
if ((local_storage)); then
    mkdir -p "${service%/*}" "${config%/*}" "${binary%/*}" "$data/archive"
    (cd "$repo_root" && go build -o "$binary" ./cmd/storage-agent)
    cat > "$config" <<EOF
staging = "$data/staging"
state_dir = "$data/agent-state"
[[backends]]
id = "media"
kind = "local"
mount_point = "$data/archive"
subdirectory = "Telegram"
reserve_bytes = 5368709120
EOF
    "$binary" -config "$config" -check
    cp "$repo_root/deploy/systemd/televault-storage.service" "$service"
    sed -i -e '/^After=network-online.target/a Wants=televault-storage.service\nAfter=televault-storage.service' \
        -e 's/^#Volume=%t/Volume=%t/' "$units/televault.container"
fi
if [ -n "$image" ]; then
    sed -i "s|^Image=.*|Image=$image|" "$units/televault.container"
    case $image in
        localhost/*|127.0.0.1/*)
            sed -i 's|^Pull=missing$|Pull=never|' "$units/televault.container"
            ;;
        *)
            sed -i 's|^Pull=never$|Pull=missing|' "$units/televault.container"
            sed -i '/^#AutoUpdate=registry$/s/^#//' "$units/televault.container"
            ;;
    esac
fi
if [ -z "$image" ] && ! podman image exists localhost/televault:dev >/dev/null 2>&1; then
    printf 'warning: build the default image before starting the service:\n' >&2
    printf '  podman build -t localhost/televault:dev -f Containerfile .\n' >&2
fi

if [ "$with_proxy" -eq 1 ]; then
    cp "$repo_root/deploy/quadlet/vault-out.network" "$units/vault-out.network"
    cp "$repo_root/deploy/quadlet/v2rayn-data.volume" "$units/v2rayn-data.volume"
    cp "$repo_root/deploy/quadlet/v2rayn.container" "$units/v2rayn.container"
    if ! podman secret inspect televault-webapi >/dev/null 2>&1; then
        printf 'warning: create the proxy secret before starting v2rayn.service:\n' >&2
        printf '  podman secret create televault-webapi /path/to/management-key\n' >&2
    fi
fi

if command -v systemctl >/dev/null 2>&1; then
    systemctl --user daemon-reload
fi

printf 'Quadlet units installed in %s\n' "$units"
printf 'Data directories: %s\n' "$data"
printf 'Next: systemctl --user start televault.service\n'
if [ "$with_proxy" -eq 1 ]; then
    printf 'Proxy: systemctl --user start v2rayn.service\n'
fi
