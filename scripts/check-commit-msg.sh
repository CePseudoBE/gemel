#!/usr/bin/env bash
set -euo pipefail

if ! grep -q '^Signed-off-by: ' "$1"; then
  echo "Add a DCO sign-off: git commit -s"
  exit 1
fi
