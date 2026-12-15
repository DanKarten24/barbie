#!/bin/sh
# Run from /opt/barbie after delivering the release sources.
set -eu
case "${1:-}" in
  ""|--prepare|--finish) ;;
  *) echo "Usage: sh publish_specs.sh [--prepare|--finish]" >&2; exit 2 ;;
esac
# After a migration use --finish to restart, verify and rotate the prepared build.
exec 9>/run/lock/barbie-publish.lock
flock -n 9 || { echo "Another Barbie release is in progress" >&2; exit 1; }
if [ "${1:-}" != "--finish" ]; then
  python3 -B deploy_storage.py check
  specs="chatbot-specs-main 12.11.2026/chatbot-specs-main"
  work=$(mktemp -d ./spec-check.XXXXXXXX)
  trap 'rm -rf -- "$work"' EXIT
  python3 -B -m unittest -v test_specs test_deploy_storage
  python3 -B build_spec_bundle.py > "$work/candidate.json"
  chmod 644 "$work/candidate.json"

  # Expose only test sources and the specifications to the offline test container.
  cp ./*_test.go "$work/"
  docker build --force-rm --target build -t barbie-spec-check:local .
  docker run --rm --network none \
    -v "$PWD/${work#./}:/check:ro" \
    -v "$PWD/$specs:/src/$specs:ro" \
    -v barbie-spec-test-cache:/root/.cache/go-build \
    barbie-spec-check:local sh -ec 'cp /check/*_test.go .; CGO_ENABLED=0 go test -count=1 ./...; /out/barbie validate-spec-bundle /check/candidate.json'

  python3 -B deploy_storage.py preserve
  docker compose build migrate
  docker compose run --rm --no-deps -T -v "$PWD/${work#./}/candidate.json:/candidate.json:ro" migrate validate-spec-bundle /candidate.json
  mv "$work/candidate.json" spec-bundle.json
  if [ "${1:-}" = "--prepare" ]; then exit 0; fi
fi
docker compose up -d --force-recreate --no-deps --wait app
docker compose ps
hash=$(python3 -c 'import json; print(json.load(open("spec-bundle.json"))["sha256"])')
docker compose logs --tail 100 app | grep -F "spec bundle loaded: $hash"
curl --fail --silent --show-error https://barbie.bottalkai.ru/healthz
python3 -B deploy_storage.py cleanup
