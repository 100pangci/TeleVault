#!/bin/sh
set -eu

# The main image never ships WebAPI; this entrypoint makes the independent
# container behave predictably with a file-based Management Key.

key_file="${V2RAYN_WEB_API_KEY_FILE:-/run/secrets/v2rayn_web_api_key}"
if [ -z "${V2RAYN_WEB_API_KEY:-}" ] && [ -f "$key_file" ]; then
    # Command substitution drops trailing newlines from Docker/Podman secrets.
    V2RAYN_WEB_API_KEY="$(cat "$key_file")"
    export V2RAYN_WEB_API_KEY
fi

if [ -z "${V2RAYN_WEB_API_KEY:-}" ]; then
    echo "v2rayN WebAPI Management Key is required: set V2RAYN_WEB_API_KEY or mount it at $key_file." >&2
    exit 1
fi
key_length=${#V2RAYN_WEB_API_KEY}
if [ "$key_length" -lt 12 ] || [ "$key_length" -gt 4096 ]; then
    echo "v2rayN WebAPI Management Key must contain 12 to 4096 characters." >&2
    exit 1
fi

# v2rayN.WebAPI resolves its data root and Core binaries through
# Environment.SpecialFolder.LocalApplicationData. With V2RAYN_DATA_HOME set,
# Program.cs sets XDG_DATA_HOME=<V2RAYN_DATA_HOME>, so StartupPath() becomes
# <V2RAYN_DATA_HOME>/v2rayN and Core binaries are expected in
# <V2RAYN_DATA_HOME>/v2rayN/bin. The image stores the architecture-matched
# bundle in /app/bin; expose it at the path ServiceLib actually probes without
# copying roughly 200 MB into the persistent volume on every start.
data_root="${V2RAYN_DATA_HOME:-/data}"
mkdir -p "$data_root/v2rayN"
if [ ! -e "$data_root/v2rayN/bin" ] && [ ! -L "$data_root/v2rayN/bin" ]; then
    ln -s /app/bin "$data_root/v2rayN/bin"
fi
mkdir -p "${DOTNET_BUNDLE_EXTRACT_BASE_DIR:-$data_root/.net-bundle}"

if [ "$#" -eq 0 ]; then
    set -- --foreground
fi

exec /app/v2rayN.WebAPI "$@"
