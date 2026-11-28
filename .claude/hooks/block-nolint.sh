#!/usr/bin/env bash
# Block //nolint directives in Go files written via Edit or Write.
# Rule: "NEVER use //nolint directives" (CLAUDE.md)
INPUT=$(cat)
FILE=$(echo "$INPUT" | jq -r '.tool_input.file_path // empty')
[[ "$FILE" == *.go ]] || exit 0
TEXT=$(echo "$INPUT" | jq -r '.tool_input.new_string // .tool_input.content // empty')

if echo "$TEXT" | grep -qE '//\s*nolint'; then
  echo "Blocked: //nolint directives are not allowed. Fix linting issues by refactoring code." >&2
  exit 2
fi

exit 0
