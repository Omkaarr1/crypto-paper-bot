#!/bin/sh
set -e
mkdir -p "$DATA_DIR" "$HOME"
# Claude Code keeps per-user state in ~/.claude.json; give the container its own.
[ -f "$HOME/.claude.json" ] || echo '{"hasCompletedOnboarding":true}' > "$HOME/.claude.json"
if [ "${LLM_MODE:-claude}" = "claude" ]; then
  if ! /usr/local/bin/claude --version >/dev/null 2>&1; then
    echo "WARNING: Claude Code is not runnable inside the container. Check the /opt/claude mount." >&2
  elif [ ! -f "$HOME/.claude/.credentials.json" ] && [ -z "$ANTHROPIC_API_KEY" ]; then
    echo "WARNING: no Claude Code login found at $HOME/.claude. Mount ~/.claude or set ANTHROPIC_API_KEY." >&2
  else
    echo "Claude Code $(/usr/local/bin/claude --version 2>/dev/null) ready."
  fi
fi
exec /usr/local/bin/firm "$@"
