#!/usr/bin/env bash
# Disposable mount namespace; the unprivileged test process only sees a tmpfs.
set -euo pipefail
engine=${CONTAINER_ENGINE:-docker}
tmp=$(mktemp -d)
image="localhost/televault-mount-test:$$"
trap 'rm -f -- "$tmp/test"; rmdir "$tmp"; "$engine" image rm "$image" >/dev/null 2>&1 || true' EXIT
CGO_ENABLED=0 GOOS=linux go test -c -o "$tmp/test" ./internal/vault
if unshare --user --map-root-user --mount --propagation private true 2>/dev/null; then
  TV_TEST_DETACH=1 unshare --user --map-root-user --mount --propagation private \
    "$tmp/test" -test.run='^TestDetachDuringCopy$' -test.v
else
  printf 'SKIP detach test: unprivileged user namespaces unavailable\n' >&2
fi
"$engine" build -t "$image" -f - "$tmp" <<'EOF'
FROM scratch
COPY test /test
USER 10001:10001
ENTRYPOINT ["/test", "-test.run=^TestRealMountConfirmation$", "-test.v"]
EOF
"$engine" run --rm --network none --read-only --cap-drop ALL \
  --security-opt no-new-privileges --tmpfs /tmp:mode=1777,size=64m \
  --tmpfs /archive/disk:uid=10001,gid=10001,mode=0700,size=16m \
  -e TV_TEST_TMPFS=1 "$image"
