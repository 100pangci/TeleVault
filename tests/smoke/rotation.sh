#!/usr/bin/env bash
# Observe, never mount or unmount. Use a disposable test group with no other jobs.
set -euo pipefail
db=${DB:-$HOME/.local/share/televault/data/tasks.db}
ctr=${CONTAINER:-televault}
command -v sqlite3 >/dev/null
[[ $(getenforce) == Enforcing ]]
check_job(){
  local task=$1 want=$2 state
  [[ $task =~ ^[0-9a-f]{32}$ ]]
  for ((i=0;i<180;i++)); do
    state=$(sqlite3 -readonly "$db" "SELECT state FROM jobs WHERE id='$task';")
    if [[ $state == "$want" ]]; then return 0; fi
    case $state in COMPLETED|FAILED|CANCELLED|'') printf 'Unexpected task state: %s\n' "$state" >&2; return 1;; esac
    sleep 2
  done
  printf 'Timed out waiting for %s\n' "$want" >&2; return 1
}
read -rp 'Mount old vol 6 with vol 7 present. Submit a new small test document and enter job ID: ' task
podman exec "$ctr" /usr/bin/televault storage
check_job "$task" WAITING_FOR_VOLUME
read -rp 'Manually replace the old mount with vol 7. Press Enter to verify automatic archival. ' _
check_job "$task" COMPLETED
read -rp 'Absolute path to the archive on mounted vol 7: ' dest
[[ -f $dest && ! -L $dest ]]
sha=$(sqlite3 -readonly "$db" "SELECT sha FROM files WHERE job='$task' AND receipt IS NOT NULL;")
[[ $sha =~ ^[a-f0-9]{64}$ && $(sha256sum < "$dest" | cut -d' ' -f1) == "$sha" ]]
read -rp 'Add vol 8, leave 7 mounted, submit a different document and enter job ID: ' next
[[ $task != "$next" ]]
podman exec "$ctr" /usr/bin/televault storage
check_job "$next" WAITING_FOR_VOLUME
printf 'Rotation and digest checks passed. Second document remains staged.\n'
