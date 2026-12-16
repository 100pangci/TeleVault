#!/usr/bin/env bash
set -euo pipefail
umask 077
out=${1:?pass a new destination directory}
case ${2:-$(uname -m)} in
 x86_64|amd64) arch=64bit; sha=d2ac2a7a59453b5a2082338d0e50fe7c47f0a1da0589d2670b704bac1311b45b;;
 aarch64|arm64) arch=arm64; sha=2839b41f9eed138f1edbd5d93bf27a7b785d5743100da52182f14cd657025dbc;;
 *) exit 2;;
esac
mkdir -- "$out"
archive=$(mktemp)
trap 'rm -f -- "$archive"' EXIT
curl --proto '=https' --proto-redir '=https' -fLsS --retry 3 "https://github.com/100pangci/tdl/releases/download/v0.20.4-televault.3/tdl_Linux_${arch}.tar.gz" -o "$archive"
printf '%s  %s\n' "$sha" "$archive" | sha256sum -c -
tar -xzf "$archive" --no-same-owner -C "$out" tdl LICENSE README.md README_zh.md
chmod 0700 "$out/tdl"
