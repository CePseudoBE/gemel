#!/usr/bin/env bash
set -euo pipefail

msg=$1

if grep -Eiq '^(co-authored-by|assisted-by|generated-by):.*(claude|anthropic|copilot|gpt|openai|gemini)|generated with|🤖' "$msg"; then
  echo "Remove AI attribution from the commit message."
  exit 1
fi

if ! grep -q '^Signed-off-by: ' "$msg"; then
  echo "Add a DCO sign-off: git commit -s"
  exit 1
fi
