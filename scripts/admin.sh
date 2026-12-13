#!/usr/bin/env bash
# Administrative commands that do not need a registered Telegram session.
# The web interface is the normal path; this script is for recovery and for
# deployments that keep a config.toml.
set -euo pipefail
case ${1:-} in nodes|switch|subscribe|health|version|check) ;; *) exit 2;; esac
cfg=${XDG_CONFIG_HOME:-$HOME/.config}/televault
image=${IMAGE:-ghcr.io/100pangci/televault:latest}
[ -f "$cfg/config.toml" ] || { echo "admin.sh: $cfg/config.toml is required for CLI commands" >&2; exit 1; }
podman run --rm --network televault-internal --userns keep-id:uid=10001,gid=10001 --cap-drop all --security-opt no-new-privileges --read-only \
 --tmpfs /data:rw,mode=1777 -v "$cfg/config.toml:/etc/televault/config.toml:ro,z" -v "$cfg/secrets:/run/secrets:ro,z" \
 "$image" "$@"
