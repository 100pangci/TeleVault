#!/usr/bin/env bash
# Collect license and notice files for the Go dependencies of TeleVault.
#
# Usage: scripts/notices.sh OUTPUT_DIR
#
# Run this from the repository root, for example during the OCI build:
#
#   bash scripts/notices.sh /notices
#
# The builder only needs bash, Go and standard file utilities. No additional
# language runtime or JSON tooling is required. OUTPUT_DIR must be empty or
# not exist yet.
#
# `go mod download -json` with no module arguments lists the modules explicitly
# required by go.mod (for modules at go 1.17 or newer), including indirect
# requirements that are not linked on every platform. Their license/notice
# files are copied from the module cache. The Go runtime license is copied
# from GOROOT because Go is linked into the final static binary.

set -euo pipefail
export LC_ALL=C

die() {
    printf 'notices: %s\n' "$*" >&2
    exit 1
}

if [ "$#" -ne 1 ]; then
    printf 'usage: %s OUTPUT_DIR\n' "${0##*/}" >&2
    exit 2
fi

out=$1
[ -n "$out" ] || die "OUTPUT_DIR must not be empty"
[ -f go.mod ] || die "go.mod not found; run this script from the repository root"
[ -f go.sum ] || die "go.sum not found; run this script from the repository root"
command -v go >/dev/null 2>&1 || die "go command not found"

mkdir -p -- "$out" || die "cannot create output directory: $out"
if [ -n "$(find "$out" -mindepth 1 -maxdepth 1 -print -quit)" ]; then
    die "output directory is not empty: $out"
fi

tmp=$(mktemp -d "${TMPDIR:-/tmp}/televault-notices.XXXXXX") ||
    die "cannot create temporary directory"
trap 'rm -rf -- "$tmp"' EXIT HUP INT TERM

# Convert the concatenated JSON objects from `go mod download -json` into
# unit-separator-delimited records: path, version, source directory.
cat >"$tmp/modules.go" <<'GO'
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
)

type module struct {
	Path    string
	Version string
	Dir     string
	Error   json.RawMessage
}

func main() {
	dec := json.NewDecoder(os.Stdin)
	for {
		var m module
		err := dec.Decode(&m)
		if errors.Is(err, io.EOF) {
			return
		}
		if err != nil {
			fmt.Fprintf(os.Stderr, "decode go mod download output: %v\n", err)
			os.Exit(1)
		}
		if len(m.Error) != 0 && string(m.Error) != "null" {
			var message string
			if err := json.Unmarshal(m.Error, &message); err != nil {
				message = string(m.Error)
			}
			fmt.Fprintf(os.Stderr, "%s@%s: %s\n", m.Path, m.Version, message)
			os.Exit(1)
		}
		if m.Path == "" || m.Dir == "" {
			fmt.Fprintf(os.Stderr, "incomplete module record: path=%q version=%q dir=%q\n",
				m.Path, m.Version, m.Dir)
			os.Exit(1)
		}
		fmt.Printf("%s\x1f%s\x1f%s\n", m.Path, m.Version, m.Dir)
	}
}
GO

# -mod=readonly keeps the source tree untouched if go.sum is incomplete.
if ! GOFLAGS=-mod=readonly go mod download -json >"$tmp/modules.json" 2>"$tmp/download.err"; then
    cat "$tmp/download.err" >&2
    die "go mod download failed"
fi

if ! go run "$tmp/modules.go" <"$tmp/modules.json" >"$tmp/modules.tsv" 2>"$tmp/parse.err"; then
    cat "$tmp/parse.err" >&2
    die "failed to read the module list"
fi

index=$tmp/index.tsv
: >"$index"
module_count=0
file_count=0

while IFS=$'\x1f' read -r module version dir; do
    [ -n "$module" ] || continue
    [ -n "$version" ] || version=devel

    # Paths from go.exe on Windows use backslashes; harmless no-op on Linux.
    dir=${dir//\\//}
    [ -d "$dir" ] || die "module source directory missing for $module@$version: $dir"

    dest=$out/$module@$version
    mkdir -p -- "$dest"
    copied=0

    # Standard modules keep their notices at the module root.
    while IFS= read -r -d '' file; do
        name=${file##*/}
        cp -- "$file" "$dest/$name"
        chmod 0644 -- "$dest/$name"
        printf '%s\t%s\t%s\n' "$module" "$version" "$module@$version/$name" >>"$index"
        copied=$((copied + 1))
        file_count=$((file_count + 1))
    done < <(find "$dir" -maxdepth 1 -type f \
        \( -iname 'LICENSE*' -o -iname 'LICENCE*' -o -iname 'COPYING*' \
           -o -iname 'NOTICE*' -o -iname 'PATENTS*' -o -iname 'COPYRIGHT*' \
           -o -iname 'UNLICENSE*' \) -print0)

    # Fall back to nested notices for modules that keep them in a subdirectory.
    if [ "$copied" -eq 0 ]; then
        while IFS= read -r -d '' file; do
            rel=${file#"$dir"/}
            mkdir -p -- "$(dirname -- "$dest/$rel")"
            cp -- "$file" "$dest/$rel"
            chmod 0644 -- "$dest/$rel"
            printf '%s\t%s\t%s\n' "$module" "$version" "$module@$version/$rel" >>"$index"
            copied=$((copied + 1))
            file_count=$((file_count + 1))
        done < <(find "$dir" -type f \
            \( -iname 'LICENSE*' -o -iname 'LICENCE*' -o -iname 'COPYING*' \
               -o -iname 'NOTICE*' -o -iname 'PATENTS*' -o -iname 'COPYRIGHT*' \
               -o -iname 'UNLICENSE*' \) -print0)
    fi

    [ "$copied" -gt 0 ] ||
        die "no license or notice file found for $module@$version in $dir"

    module_count=$((module_count + 1))
done <"$tmp/modules.tsv"

go_version=$(go env GOVERSION) || die "go env GOVERSION failed"
goroot=$(go env GOROOT) || die "go env GOROOT failed"
goroot=${goroot//\\//}
if [ -f "$goroot/LICENSE" ]; then
    mkdir -p -- "$out/go-runtime"
    cp -- "$goroot/LICENSE" "$out/go-runtime/LICENSE"
    chmod 0644 -- "$out/go-runtime/LICENSE"
    printf 'go-runtime\t%s\tgo-runtime/LICENSE\n' "$go_version" >>"$index"
    file_count=$((file_count + 1))
    if [ -f "$goroot/PATENTS" ]; then
        cp -- "$goroot/PATENTS" "$out/go-runtime/PATENTS"
        chmod 0644 -- "$out/go-runtime/PATENTS"
        printf 'go-runtime\t%s\tgo-runtime/PATENTS\n' "$go_version" >>"$index"
        file_count=$((file_count + 1))
    fi
else
    printf 'notices: warning: Go runtime LICENSE not found at %s\n' "$goroot/LICENSE" >&2
fi

{
    printf '# TeleVault Go dependency license inventory\n'
    printf '# Generated by scripts/notices.sh from go.mod; do not edit.\n'
    printf '# Go version: %s\n' "$go_version"
    printf '# Modules: %s; license/notice files: %s\n' "$module_count" "$file_count"
    printf '# Fields: module<TAB>version<TAB>file (relative to this directory)\n'
    sort -u -- "$index"
} >"$out/MODULES.txt"
chmod 0644 -- "$out/MODULES.txt"

printf 'notices: collected %s license/notice files from %s Go modules into %s\n' \
    "$file_count" "$module_count" "$out"
