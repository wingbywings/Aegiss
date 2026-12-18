#!/usr/bin/env bash
# Prepare the optional local worker for native source deployments. The service
# resolves the result to an immutable ID and never builds a user-supplied image.
set -eu
cd "$(dirname "$0")/.."
if [ -n "${AEGISS_PLAYWRIGHT_IMAGE_ID:-${AEGISS_BROWSER_RESOURCE_IMAGE_ID:-}}" ] || ! command -v docker >/dev/null || ! docker info >/dev/null 2>&1; then
  exit 0
fi
docker build -q -f Dockerfile.browser-worker -t aegiss-browser-worker:local . ||
  echo "Browser image build failed. The service will check for an existing local image." >&2
