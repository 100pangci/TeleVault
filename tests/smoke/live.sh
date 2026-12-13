#!/usr/bin/env bash
# This script only observes a running installation. Supply your own permitted test document.
set -euo pipefail
container=${CONTAINER:-televault}
db=${DB:-$HOME/.local/share/televault/data/tasks.db}
for command in check version health nodes storage; do podman exec "$container" /usr/bin/televault "$command"; done
[[ $(podman inspect --format '{{len .NetworkSettings.Networks}}' "$container") == 1 ]]
[[ $(podman network inspect --format '{{.Internal}}' televault-internal) == true ]]
podman inspect --format '{{json .NetworkSettings.Networks}}' "$container" | jq -e 'has("televault-internal")' >/dev/null
[[ $(getenforce) == Enforcing ]]
[[ $(podman info --format '{{.Host.Security.Rootless}}') == true ]]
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
