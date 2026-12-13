#!/usr/bin/env bash
# Administrative commands that do not need a registered Telegram session.
set -euo pipefail
case ${1:-} in nodes|switch|subscribe|health|version|check) ;; *) exit 2;; esac
root=$HOME/.local/share/televault
cfg=$HOME/.config/televault
podman run --rm --network televault-internal --userns keep-id --user "$(id -u):$(id -g)" --cap-drop all --security-opt no-new-privileges --read-only \
 --tmpfs /data:rw,mode=1777 -v "$root/tdl:/opt/tdl:ro,z" \
 -v "$cfg/config.toml:/etc/televault/config.toml:ro,z" -v "$cfg/secrets:/run/secrets:ro,z" \
 localhost/televault:dev "$@"
