#!/bin/sh
# Runs the newest Claude Code version from the host installation mounted at
# /opt/claude, so host-side updates are picked up without rebuilding.
latest=$(ls -1 /opt/claude/versions 2>/dev/null | grep -E '^[0-9]+\.[0-9]+\.[0-9]+$' | sort -t. -k1,1n -k2,2n -k3,3n | tail -n1)
if [ -z "$latest" ]; then
  echo "Claude Code not found: mount ~/.local/share/claude at /opt/claude" >&2
  exit 127
fi
exec "/opt/claude/versions/$latest" "$@"
