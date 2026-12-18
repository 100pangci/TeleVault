#!/usr/bin/env bash
# Spin up a disposable WebAPI instance. No host network, subscriptions, or credentials.
set -euo pipefail
dir=$(mktemp -d)
container=''
cleanup() {
  if [[ -n "$container" ]]; then docker rm -f "$container" >/dev/null; fi
  rm -f "$dir/proxy.test"
  rmdir "$dir"
}
trap cleanup EXIT
CGO_ENABLED=0 go test -c -o "$dir/proxy.test" ./internal/proxy
chmod 0755 "$dir/proxy.test"
docker build -f deploy/v2rayn/Containerfile -t televault-webapi:ci deploy/v2rayn
key=$(openssl rand -hex 32)
container=$(docker run -d --network none -e V2RAYN_WEB_API_KEY="$key" \
 -e V2RAYN_WEB_AUTOSTART=false -e ASPNETCORE_URLS=http://0.0.0.0:5080 \
 -v "$dir/proxy.test:/tmp/proxy.test:ro" televault-webapi:ci)
for i in {1..60}; do
  if docker exec "$container" bash -c 'true >/dev/tcp/127.0.0.1/5080' 2>/dev/null; then break; fi
  sleep 1
done
version=$(sed -n 's/^ARG V2RAYN_VERSION=//p' deploy/v2rayn/Containerfile)
revision=$(sed -n 's/^ARG V2RAYN_REVISION=//p' deploy/v2rayn/Containerfile)
[[ $version =~ ^[0-9]+\.[0-9]+\.[0-9]+$ && $revision =~ ^[0-9a-f]{40}$ ]]
docker exec -e TELEVAULT_V2RAYN_EXPECTED_VERSION="$version" \
 -e TELEVAULT_V2RAYN_EXPECTED_REVISION="$revision" \
 -e TELEVAULT_V2RAYN_API_URL=http://127.0.0.1:5080 \
 -e TELEVAULT_V2RAYN_TEST_SWITCH=1 -e TELEVAULT_V2RAYN_API_KEY="$key" "$container" /tmp/proxy.test -test.run '^TestIntegrationRealV2rayN$' -test.timeout=4m -test.v
