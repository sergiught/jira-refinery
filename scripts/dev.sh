#!/usr/bin/env bash
# Local dev stack: refinery against a fake Jira and a fake Claude.
# Usage: scripts/dev.sh [port] [extra refinery args...]
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$root"

mkdir -p dist/dev/data dist/dev/config
go build -o dist/fakejira ./cmd/fakejira
go build -o dist/fakeclaude ./internal/claude/fakeclaude

cat > dist/dev/config.yaml <<CFG
jira_url: http://127.0.0.1:7799
claude_bin: $root/dist/fakeclaude
size_field: "T-Shirt Size"
default_board: 1
CFG

dist/fakejira -port 7799 &
fakejira_pid=$!
trap 'kill "$fakejira_pid" 2>/dev/null || true' EXIT

# The demo replays a chat that drafts one ticket and proposes one edit; override FAKECLAUDE_SCRIPT to use another.
export FAKECLAUDE_SCRIPT="${FAKECLAUDE_SCRIPT:-$root/internal/claude/fakeclaude/demo.jsonl}"

XDG_DATA_HOME="$root/dist/dev/data" XDG_CONFIG_HOME="$root/dist/dev/config" \
  JIRA_EMAIL=dev@example.com JIRA_API_TOKEN=dev \
  dist/refinery --config dist/dev/config.yaml --port "${1:-0}" "${@:2}"
