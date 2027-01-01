#!/bin/sh
# Test-only entrypoint: optionally start the allowlisted UI proxy in front of
# the loopback control plane, then run the real niuniu-server.
set -eu

if [ -n "${E2E_UI_PROXY_ALLOW:-}" ]; then
  E2E_UI_PROXY_LISTEN="${E2E_UI_PROXY_LISTEN:-0.0.0.0:8080}" \
  E2E_UI_PROXY_TARGET="${E2E_UI_PROXY_TARGET:-http://127.0.0.1:${NIUNIU_SERVER_PORT:-3000}}" \
  /usr/local/bin/e2e-uiproxy &
fi

exec /usr/local/bin/niuniu-server "$@"
