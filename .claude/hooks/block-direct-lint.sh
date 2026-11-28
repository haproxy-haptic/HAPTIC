#!/usr/bin/env bash
# Block direct invocation of linting/security tools so the Makefile's pinned versions are used.
INPUT=$(cat)
COMMAND=$(echo "$INPUT" | jq -r '.tool_input.command')
# Command boundary, then optional env assignments, wrappers, and a path or `go run <module>/` prefix.
PREFIX='(^|[;&|()])\s*([A-Za-z_][A-Za-z0-9_]*=\S*\s+)*((env|time|sudo|nice|xargs)\s+)*(go\s+run\s+)?(\S*/)?'

block_tool() {
  if echo "$COMMAND" | grep -qE "${PREFIX}$1(@\S*)?(\s|$)"; then
    echo "Blocked: Do not run $1 directly. Use '$2' instead." >&2
    exit 2
  fi
}

block_tool golangci-lint "make lint"
block_tool govulncheck "make audit"

exit 0
