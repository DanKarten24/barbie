#!/bin/sh
# Run from the Compose project directory with the release image already built.
set -eu
candidate=$(mktemp ./spec-bundle.json.XXXXXX)
trap 'rm -f "$candidate"' EXIT
python3 -B build_spec_bundle.py > "$candidate"
chmod 644 "$candidate"
docker compose run --rm --no-deps -T -v "$PWD/${candidate#./}:/candidate.json:ro" migrate validate-spec-bundle /candidate.json
mv "$candidate" spec-bundle.json
