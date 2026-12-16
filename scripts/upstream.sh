#!/usr/bin/env bash
# Discover or apply compatibility-tested updates to pinned upstream tools.
#
# Usage:
#   scripts/upstream.sh            Report newer releases; never modify files.
#   scripts/upstream.sh --update   Verify the latest tdl and v2rayN releases,
#                                  then update the pinned versions in place.
#
# --update is used by .github/workflows/upstream.yml. It requires a clean Git
# worktree plus curl, jq, tar, unzip, sha256sum and Go. The generated change is
# left uncommitted; the workflow validates it and opens a pull request. New
# v2rayN images are additionally exercised by scripts/ci-webapi.sh before the
# pull request is created.
set -euo pipefail
export LC_ALL=C

mode=check
case ${1:-} in
    "") ;;
    --update|update) mode=update ;;
    -h|--help)
        sed -n '2,13p' "$0" | sed 's/^# \{0,1\}//'
        exit 0
        ;;
    *)
        printf 'usage: %s [--update]\n' "$0" >&2
        exit 2
        ;;
esac

repo_root=$(cd -- "$(dirname -- "$0")/.." && pwd)
cd "$repo_root"

die() {
    printf 'upstream: %s\n' "$*" >&2
    exit 1
}

command -v curl >/dev/null 2>&1 || die "curl is required"
command -v jq >/dev/null 2>&1 || die "jq is required"

api=https://api.github.com/repos
headers=(-H 'Accept: application/vnd.github+json' -H 'User-Agent: televault-upstream')
if [[ -n ${GH_TOKEN:-} ]]; then
    headers+=(-H "Authorization: Bearer $GH_TOKEN")
fi

old_tdl=$(sed -n 's/^const supported = "\(.*\)"$/\1/p' internal/vault/tdl.go)
old_v2rayn=$(sed -n 's/^ARG V2RAYN_VERSION=//p' deploy/v2rayn/Containerfile)
image_tdl=$(sed -n 's/^ARG TDL_VERSION=//p' Containerfile)
[ -n "$old_tdl" ] || die "cannot read the tdl pin from internal/vault/tdl.go"
[ -n "$image_tdl" ] || die "cannot read the tdl pin from Containerfile"
[ "$image_tdl" = "$old_tdl" ] ||
    die "tdl pins disagree (Go $old_tdl, image $image_tdl)"
[ -n "$old_v2rayn" ] || die "cannot read the v2rayN pin from deploy/v2rayn/Containerfile"

latest_tag() { # repo asset
    local repo=$1 asset=$2 json
    json=$(curl -fsSL --retry 3 "${headers[@]}" "$api/$repo/releases?per_page=30") ||
        die "cannot list releases for $repo"
    # WebAPI debuted in prereleases. Keep the tested pin eligible, but
    # never upgrade to another prerelease or downgrade to an older stable.
    jq -er --arg asset "$asset" --arg pin "${3:-}" '
        def version: split(".") | map(tonumber);
        [.[] | select(.draft == false and any(.assets[]; .name == $asset))
             | select(.prerelease == false or .tag_name == $pin)
             | .tag_name]
        | if $pin == "" then .[0]
          else map(select(test("^[0-9]+[.][0-9]+[.][0-9]+$"))
                   | select(version >= ($pin | version))) | max_by(version)
          end' \
        <<<"$json" || die "no release of $repo contains $asset"
}

asset_digest() { # repo tag asset
    local repo=$1 tag=$2 asset=$3 json
    json=$(curl -fsSL --retry 3 "${headers[@]}" "$api/$repo/releases/tags/$tag") ||
        die "cannot read release $repo $tag"
    jq -er --arg asset "$asset" \
        '.assets[] | select(.name == $asset) | .digest | select(startswith("sha256:")) | sub("^sha256:"; "")' \
        <<<"$json" || die "release $repo $tag has no SHA-256 digest for $asset"
}

replace_version() { # old new file...
    local old=$1 new=$2 file
    shift 2
    for file in "$@"; do
        [ -f "$file" ] || continue
        sed -i "s|${old//./[.]}|$new|g" "$file"
    done
}

new_tdl_tag=$(latest_tag iyear/tdl tdl_Linux_64bit.tar.gz)
new_v2rayn_tag=$(latest_tag 2dust/v2rayN v2rayN-linux-64-WebAPI.zip "$old_v2rayn")

[[ $new_tdl_tag =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || die "unexpected tdl tag"
[[ $new_v2rayn_tag =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || die "unexpected WebAPI tag"

# Track official releases without replacing the temporary security rebuild.
base_tdl=${old_tdl%-televault.*}
if [ "$new_tdl_tag" != "v$base_tdl" ]; then
    printf '::warning::Review iyear/tdl %s for a return to upstream. Verify CLI compatibility and Trivy before switching from %s.\n' "$new_tdl_tag" "$old_tdl"
fi

if [ "$mode" = check ]; then
    if [ "$new_v2rayn_tag" != "$old_v2rayn" ]; then
        printf '::warning::Review upstream 2dust/v2rayN %s (current %s); run scripts/upstream.sh --update after compatibility tests.\n' \
            "$new_v2rayn_tag" "$old_v2rayn"
    fi
    if [ "$new_tdl_tag" = "v$base_tdl" ] && [ "$new_v2rayn_tag" = "$old_v2rayn" ]; then
        printf 'upstream: pins are current (tdl %s, v2rayN %s)\n' "$old_tdl" "$old_v2rayn"
    fi
    exit 0
fi

for command in tar unzip sha256sum go; do
    command -v "$command" >/dev/null 2>&1 || die "$command is required for --update"
done
# A local frontend build may have removed the committed dist placeholder.
# Allow that single bootstrap file, but reject all tracked and untracked work.
status=$(git status --porcelain --untracked-files=all)
if [ -n "$status" ] && [ "$status" != "?? web/dist/placeholder" ]; then
    die "--update requires a clean worktree"
fi
if ! git diff --quiet -- . ':(exclude)web/dist/placeholder' || ! git diff --cached --quiet; then
    die "--update requires a clean worktree"
fi

tmp=$(mktemp -d "${TMPDIR:-/tmp}/televault-upstream.XXXXXX") ||
    die "cannot create a temporary directory"
trap 'rm -rf -- "$tmp"' EXIT HUP INT TERM
changed=0

if [[ $old_tdl != *-televault.* && $new_tdl_tag != "v$old_tdl" ]]; then
    new_tdl=${new_tdl_tag#v}
    old_tdl_sha64=$(sed -n 's/^ARG TDL_SHA256_AMD64=//p' Containerfile)
    old_tdl_shaarm=$(sed -n 's/^ARG TDL_SHA256_ARM64=//p' Containerfile)
    checksums=$tmp/tdl_checksums.txt
    curl -fsSL --retry 3 "https://github.com/iyear/tdl/releases/download/$new_tdl_tag/tdl_checksums.txt" \
        -o "$checksums" || die "cannot download tdl checksums"
    for asset in tdl_Linux_64bit.tar.gz tdl_Linux_arm64.tar.gz; do
        curl -fsSL --retry 3 \
            "https://github.com/iyear/tdl/releases/download/$new_tdl_tag/$asset" \
            -o "$tmp/$asset" || die "cannot download $asset"
        hash=$(awk -v name="$asset" '$2 == name {print $1}' "$checksums")
        [[ $hash =~ ^[0-9a-f]{64}$ ]] || die "invalid tdl checksum"
        printf '%s  %s\n' "$hash" "$tmp/$asset" | sha256sum -c - ||
            die "$asset does not match the published checksum"
    done
    sha64=$(awk '$2 == "tdl_Linux_64bit.tar.gz" { print $1 }' "$checksums")
    shaarm=$(awk '$2 == "tdl_Linux_arm64.tar.gz" { print $1 }' "$checksums")
    [ ${#sha64} -eq 64 ] && [ ${#shaarm} -eq 64 ] || die "cannot read tdl checksums"

    mkdir -p "$tmp/tdl64" "$tmp/tdlarm"
    tar -xzf "$tmp/tdl_Linux_64bit.tar.gz" -C "$tmp/tdl64" tdl
    tar -xzf "$tmp/tdl_Linux_arm64.tar.gz" -C "$tmp/tdlarm" tdl
    chmod 0700 "$tmp/tdl64/tdl"

    # The Go pin must accept the new binary before TestOfficialCLI can run.
    # Restore it if the CLI contract changed.
    sed -i "s|^const supported = \"$old_tdl\"$|const supported = \"$new_tdl\"|" internal/vault/tdl.go
    if ! TDL_TEST_BINARY="$tmp/tdl64/tdl" go test -count=1 -run '^TestOfficialCLI$' ./internal/vault; then
        git checkout -- internal/vault/tdl.go
        die "tdl $new_tdl failed the CLI compatibility test; pins were not changed"
    fi
    sed -i "s|v$old_tdl/tdl_Linux_|v$new_tdl/tdl_Linux_|g" scripts/fetch-tdl.sh
    sed -i -E "s|(arch=64bit; sha=)[0-9a-f]{64}|\1$sha64|" scripts/fetch-tdl.sh
    sed -i -E "s|(arch=arm64; sha=)[0-9a-f]{64}|\1$shaarm|" scripts/fetch-tdl.sh
    # The image bundles the same verified tdl release. Keep its pins in sync
    # with the development/download pins.
    sed -i "s|^ARG TDL_VERSION=.*|ARG TDL_VERSION=$new_tdl|" Containerfile
    sed -i -E "s|^(ARG TDL_SHA256_AMD64=)[0-9a-f]{64}|\1$sha64|" Containerfile
    sed -i -E "s|^(ARG TDL_SHA256_ARM64=)[0-9a-f]{64}|\1$shaarm|" Containerfile
    replace_version "$old_tdl" "$new_tdl" \
        README.md README.zh-CN.md THIRD_PARTY.md docs/acceptance.md
    if [ -n "$old_tdl_sha64" ]; then replace_version "$old_tdl_sha64" "$sha64" THIRD_PARTY.md; fi
    if [ -n "$old_tdl_shaarm" ]; then replace_version "$old_tdl_shaarm" "$shaarm" THIRD_PARTY.md; fi
    printf 'upstream: tdl %s -> %s (CLI compatibility test passed)\n' "$old_tdl" "$new_tdl"
    changed=1
fi

if [ "$new_v2rayn_tag" != "$old_v2rayn" ]; then
    new_v2rayn=$new_v2rayn_tag
    old_v2rayn_revision=$(sed -n 's/^ARG V2RAYN_REVISION=//p' deploy/v2rayn/Containerfile)
    old_v2rayn_license=$(sed -n 's/^ARG V2RAYN_LICENSE_SHA256=//p' deploy/v2rayn/Containerfile)
    old_v2rayn_sha64=$(awk -F'sha256="' '/amd64\)/ { arch = 1 } arch && /sha256="/ { split($2, a, "\""); print a[1]; exit }' deploy/v2rayn/Containerfile)
    old_v2rayn_shaarm=$(awk -F'sha256="' '/arm64\)/ { arch = 1 } arch && /sha256="/ { split($2, a, "\""); print a[1]; exit }' deploy/v2rayn/Containerfile)
    [[ $old_v2rayn_sha64 =~ ^[0-9a-f]{64}$ && $old_v2rayn_shaarm =~ ^[0-9a-f]{64}$ ]] ||
        die "cannot read the old v2rayN checksum pins"
    sha64=$(asset_digest 2dust/v2rayN "$new_v2rayn_tag" v2rayN-linux-64-WebAPI.zip)
    shaarm=$(asset_digest 2dust/v2rayN "$new_v2rayn_tag" v2rayN-linux-arm64-WebAPI.zip)
    [[ $sha64 =~ ^[0-9a-f]{64}$ && $shaarm =~ ^[0-9a-f]{64}$ ]] || die "cannot read v2rayN asset digests"

    # Verify the x64 bundle layout and build metadata. The arm64 digest comes
    # from the release API and is checked again by the container build in CI.
    curl -fsSL --retry 3 \
        "https://github.com/2dust/v2rayN/releases/download/$new_v2rayn_tag/v2rayN-linux-64-WebAPI.zip" \
        -o "$tmp/v2rayn.zip" || die "cannot download the v2rayN WebAPI bundle"
    printf '%s  %s\n' "$sha64" "$tmp/v2rayn.zip" | sha256sum -c - ||
        die "v2rayN bundle does not match the release digest"
    mkdir -p "$tmp/v2rayn"
    unzip -q "$tmp/v2rayn.zip" -d "$tmp/v2rayn"
    for file in v2rayN.WebAPI v2rayN.WebAPI.build.json .env.example \
        bin/xray/xray bin/sing_box/sing-box bin/mihomo/mihomo; do
        [ -f "$tmp/v2rayn/$file" ] || die "v2rayN bundle is missing $file"
    done
    jq -e --arg version "$new_v2rayn" \
        '.version == $version and .rid == "linux-x64"' \
        "$tmp/v2rayn/v2rayN.WebAPI.build.json" >/dev/null ||
        die "v2rayN bundle build metadata does not match $new_v2rayn"
    revision=$(jq -er '.commit | select(test("^[0-9a-f]{40}$"))' \
        "$tmp/v2rayn/v2rayN.WebAPI.build.json") ||
        die "v2rayN bundle has no source revision"

    sed -i "s|^ARG V2RAYN_VERSION=.*|ARG V2RAYN_VERSION=$new_v2rayn|" deploy/v2rayn/Containerfile
    sed -i "s|^ARG V2RAYN_REVISION=.*|ARG V2RAYN_REVISION=$revision|" deploy/v2rayn/Containerfile
    curl -fsSL --retry 3 \
        "https://raw.githubusercontent.com/2dust/v2rayN/$revision/LICENSE" \
        -o "$tmp/v2rayn-LICENSE" || die "cannot download the v2rayN license"
    grep -q 'GNU GENERAL PUBLIC LICENSE' "$tmp/v2rayn-LICENSE" ||
        die "v2rayN license text is not GPL"
    license_sha=$(sha256sum "$tmp/v2rayn-LICENSE" | awk '{ print $1 }')
    [[ $license_sha =~ ^[0-9a-f]{64}$ ]] || die "cannot hash the v2rayN license"
    sed -i "s|^ARG V2RAYN_LICENSE_SHA256=.*|ARG V2RAYN_LICENSE_SHA256=$license_sha|" \
        deploy/v2rayn/Containerfile
    awk -v h64="$sha64" -v harm="$shaarm" '
        /amd64\)/ { arch = "x64" }
        /arm64\)/ { arch = "arm64" }
        /sha256="/ {
            if (arch == "x64") sub(/sha256="[0-9a-f]+"/, "sha256=\"" h64 "\"")
            else if (arch == "arm64") sub(/sha256="[0-9a-f]+"/, "sha256=\"" harm "\"")
        }
        { print }
    ' deploy/v2rayn/Containerfile >"$tmp/Containerfile" &&
        mv "$tmp/Containerfile" deploy/v2rayn/Containerfile
    replace_version "$old_v2rayn" "$new_v2rayn" \
        README.md README.zh-CN.md THIRD_PARTY.md docs/proxy.md docs/acceptance.md \
        deploy/v2rayn/Containerfile deploy/v2rayn/compose.yaml \
        deploy/compose/compose.yaml deploy/compose/.env.example \
        deploy/quadlet/v2rayn.container
    if [ -n "$old_v2rayn_revision" ]; then replace_version "$old_v2rayn_revision" "$revision" THIRD_PARTY.md docs/proxy.md; fi
    if [ -n "$old_v2rayn_license" ]; then replace_version "$old_v2rayn_license" "$license_sha" THIRD_PARTY.md; fi
    if [ -n "$old_v2rayn_sha64" ]; then replace_version "$old_v2rayn_sha64" "$sha64" THIRD_PARTY.md docs/proxy.md; fi
    if [ -n "$old_v2rayn_shaarm" ]; then replace_version "$old_v2rayn_shaarm" "$shaarm" THIRD_PARTY.md docs/proxy.md; fi
    printf 'upstream: v2rayN %s -> %s (run scripts/ci-webapi.sh before merging)\n' \
        "$old_v2rayn" "$new_v2rayn"
    changed=1
fi

if [ "$changed" -eq 0 ] && [ "$new_tdl_tag" = "v$base_tdl" ]; then
    printf 'upstream: pins are current (tdl %s, v2rayN %s)\n' "$old_tdl" "$old_v2rayn"
fi
