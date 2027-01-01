#!/usr/bin/env bash
# Inactive template only. All identity values come from reviewed inputs.
set -euo pipefail
exec "$RUNNER_TEMP/releasesign" "$1" dist "${VERSION:?}" "${HEAD_SHA:?}" \
  "${DAEMON_PROTOCOL:?}" "${MIN_SCHEMA:?}" "${MAX_SCHEMA:?}"
