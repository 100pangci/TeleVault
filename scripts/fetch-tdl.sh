#!/usr/bin/env bash
set -euo pipefail
umask 077
out=${1:?pass a new destination directory}
case ${2:-$(uname -m)} in
 x86_64|amd64) arch=64bit; sha=2f9b5ad154296b40d3a0bcfb3c40c83b0854f5d2076b12b39d86459aacad1539;;
 aarch64|arm64) arch=arm64; sha=b6a6029597219e4ce4c9981dbeeabce71bdd94926c86b2caf31f3ea2439f21f6;;
 *) exit 2;;
esac
mkdir -- "$out"
archive=$(mktemp)
trap 'rm -f -- "$archive"' EXIT
curl --proto '=https' --proto-redir '=https' -fLsS --retry 3 "https://github.com/100pangci/tdl/releases/download/v0.20.4-televault.4/tdl_Linux_${arch}.tar.gz" -o "$archive"
printf '%s  %s\n' "$sha" "$archive" | sha256sum -c -
tar -xzf "$archive" --no-same-owner -C "$out" tdl LICENSE README.md README_zh.md
chmod 0700 "$out/tdl"
