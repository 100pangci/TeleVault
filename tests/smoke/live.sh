#!/usr/bin/env bash
# This script only observes a running, rootless Podman installation. It never
# mounts, unmounts or changes storage. Supply your own permitted test document.
set -euo pipefail
container=${CONTAINER:-televault}
db=${DB:-$HOME/.local/share/televault/data/tasks.db}
web=${WEB:-http://127.0.0.1:8080}
for command in podman curl jq getenforce; do
  command -v "$command" >/dev/null || { printf 'live.sh: %s is required\n' "$command" >&2; exit 1; }
done
[[ $(podman inspect --format '{{len .NetworkSettings.Networks}}' "$container") == 1 ]]
[[ $(podman network inspect --format '{{.Internal}}' televault-internal) == true ]]
podman inspect --format '{{json .NetworkSettings.Networks}}' "$container" | jq -e 'has("televault-internal")' >/dev/null
[[ $(getenforce) == Enforcing ]]
[[ $(podman info --format '{{.Host.Security.Rootless}}') == true ]]
mounts=$(podman inspect --format '{{range .Mounts}}{{println .Destination}}{{end}}' "$container")
for path in /data /staging /archive; do
  grep -qx "$path" <<<"$mounts" || { printf 'live.sh: missing mount %s\n' "$path" >&2; exit 1; }
done
podman exec "$container" /usr/bin/televault -h >/dev/null 2>&1
tmp=$(mktemp -d "${TMPDIR:-/tmp}/televault-live.XXXXXX")
trap 'rm -rf -- "$tmp"' EXIT HUP INT TERM
curl -fsS "$web/" -o "$tmp/index.html"
grep -q 'id="app"' "$tmp/index.html"
curl -fsS "$web/licenses.md" -o "$tmp/licenses.md"
grep -q 'licenses' "$tmp/licenses.md"
curl -fsS "$web/api/session" -o "$tmp/session.json"
jq -e 'has("Create") and has("CSRF")' "$tmp/session.json" >/dev/null
if [[ ${1:-} == forward ]]; then
  command -v sqlite3 >/dev/null
  printf 'Forward a permitted document over 20 MiB from the logged-in owner to the bot. Paste the new 32-character job ID: '
  read -r task
  [[ $task =~ ^[0-9a-f]{32}$ ]]
  for ((i=0;i<720;i++)); do
    state=$(sqlite3 -readonly "$db" "SELECT state FROM jobs WHERE id='$task' AND json_extract(CAST(source AS TEXT),'$.Forward.Size')>20971520;")
    case $state in
      COMPLETED) sqlite3 -readonly "$db" "SELECT count(*) FROM files WHERE job='$task' AND size>20971520 AND length(receipt)>0;" | grep -qx 1; printf 'Large forward archived with receipt.\n'; exit 0;;
      CANCELLED|FAILED|'') printf 'Missing, undersized, non-forwarded or failed task.\n' >&2; exit 1;;
      *) printf '%s\n' "$state";;
    esac
    sleep 5
  done
  exit 1
fi
printf 'Live container checks passed.\n'
