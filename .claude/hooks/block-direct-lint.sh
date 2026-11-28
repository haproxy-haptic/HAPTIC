#!/usr/bin/env bash
# Block direct invocation of linting/security tools so the Makefile's pinned versions are used.
INPUT=$(cat)
COMMAND=$(echo "$INPUT" | jq -r '.tool_input.command')
INVOKES='(^|[;&|(]|\$\()\s*'

if echo "$COMMAND" | grep -qE "${INVOKES}golangci-lint\b"; then
  echo "Blocked: Do not run golangci-lint directly. Use 'make lint' instead." >&2
  exit 2
fi

if echo "$COMMAND" | grep -qE "${INVOKES}govulncheck\b"; then
  echo "Blocked: Do not run govulncheck directly. Use 'make audit' instead." >&2
  exit 2
fi

exit 0
