#!/usr/bin/env bash
set -euo pipefail
mode=${1:-qr}
case $mode in qr|code) ;; *) exit 2;; esac
root=$HOME/.local/share/televault
podman run --rm -it --network televault-internal --userns keep-id --user "$(id -u):$(id -g)" --cap-drop all --security-opt no-new-privileges --read-only \
 -v "$root/data:/data:Z" -v "$root/tdl:/opt/tdl:ro,z" \
 -v "$HOME/.config/televault/config.toml:/etc/televault/config.toml:ro,z" \
 localhost/televault:dev login "$mode"
