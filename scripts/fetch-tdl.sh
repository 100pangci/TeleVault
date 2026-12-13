#!/usr/bin/env bash
set -euo pipefail
umask 077
out=${1:?pass a new destination directory}
case ${2:-$(uname -m)} in
 x86_64|amd64) arch=64bit; sha=be251adca3ff96c14fd0417f179e9ff119b8073ed3b3c0ac6fe43ec05ebbda77;;
 aarch64|arm64) arch=arm64; sha=d51f9f5d018a5dde6e208dbf27f61439aec30fc61b349e1363af5a3a576ec357;;
 *) exit 2;;
esac
mkdir -- "$out"
archive=$(mktemp)
trap 'rm -f -- "$archive"' EXIT
curl --proto '=https' --proto-redir '=https' -fLsS --retry 3 "https://github.com/iyear/tdl/releases/download/v0.20.4/tdl_Linux_${arch}.tar.gz" -o "$archive"
printf '%s  %s\n' "$sha" "$archive" | sha256sum -c -
tar -xzf "$archive" --no-same-owner -C "$out" tdl LICENSE README.md README_zh.md
chmod 0700 "$out/tdl"
