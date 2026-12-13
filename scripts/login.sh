#!/usr/bin/env bash
# Sign in the Telegram account with the CLI. The web interface is the normal
# path; stop televault.service before using this command.
set -euo pipefail
mode=${1:-qr}
case $mode in qr|code) ;; *) exit 2;; esac
root=${XDG_DATA_HOME:-$HOME/.local/share}/televault
cfg=${XDG_CONFIG_HOME:-$HOME/.config}/televault
image=${IMAGE:-localhost/televault:dev}
[ -f "$cfg/config.toml" ] || { echo "login.sh: $cfg/config.toml is required for CLI login" >&2; exit 1; }
podman run --rm -it --network televault-internal --userns keep-id --user "$(id -u):$(id -g)" --cap-drop all --security-opt no-new-privileges --read-only \
 -v "$root/data:/data:Z" -v "$root/tdl:/opt/tdl:ro,z" \
 -v "$cfg/config.toml:/etc/televault/config.toml:ro,z" \
 "$image" login "$mode"
