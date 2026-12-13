#!/usr/bin/env bash
# Discover new releases without changing production pins or executing new binaries.
set -euo pipefail
for repo in iyear/tdl 2dust/v2rayN; do
  releases=$(curl -fsSL --retry 3 "https://api.github.com/repos/$repo/releases?per_page=20")
  case $repo in
    iyear/tdl) pin=v0.20.4; pattern=tdl_Linux_64bit.tar.gz;;
    2dust/v2rayN) pin=8.0.5; pattern=v2rayN-linux-64-WebAPI.zip;;
  esac
  latest=$(jq -er --arg asset "$pattern" '[.[]|select(.draft==false and any(.assets[];.name==$asset))][0].tag_name' <<<"$releases")
  if [[ $latest != "$pin" ]]; then printf '::warning::Review upstream %s %s (current %s); update only after compatibility tests.\n' "$repo" "$latest" "$pin"; fi
done
