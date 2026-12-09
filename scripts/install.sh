#!/usr/bin/env bash
set -euo pipefail

SKILL_DIR="$(cd "$(dirname "$0")/.." && pwd -P)"
BIN_DIR="$HOME/.local/bin"
AGENTS_SKILLS_DIR="$HOME/.agents/skills"
CLAUDE_SKILLS_DIR="$HOME/.claude/skills"
TARGET_BIN="$BIN_DIR/swarmctl"
TMP_BIN="$BIN_DIR/.swarmctl.tmp.$$"
AGENTS_LINK="$AGENTS_SKILLS_DIR/agent-swarm"
CLAUDE_LINK="$CLAUDE_SKILLS_DIR/agent-swarm"

cleanup() {
  rm -f "$TMP_BIN"
}
trap cleanup EXIT

mkdir -p "$BIN_DIR" "$AGENTS_SKILLS_DIR" "$CLAUDE_SKILLS_DIR"

if [ "$SKILL_DIR" != "$AGENTS_LINK" ] && [ -e "$AGENTS_LINK" ] && [ ! -L "$AGENTS_LINK" ]; then
  echo "install.sh: $AGENTS_LINK exists and is not a symlink; refusing to replace it" >&2
  exit 1
fi

if [ "$SKILL_DIR" != "$CLAUDE_LINK" ] && [ -e "$CLAUDE_LINK" ] && [ ! -L "$CLAUDE_LINK" ]; then
  echo "install.sh: $CLAUDE_LINK exists and is not a symlink; refusing to replace it" >&2
  exit 1
fi

echo "building swarmctl..."
"$SKILL_DIR/scripts/build.sh" --out "$TMP_BIN"
chmod +x "$TMP_BIN"
mv -f "$TMP_BIN" "$TARGET_BIN"

if [ "$SKILL_DIR" != "$AGENTS_LINK" ]; then
  ln -sfn "$SKILL_DIR" "$AGENTS_LINK"
  echo "linked $AGENTS_LINK -> $SKILL_DIR"
fi

if [ "$SKILL_DIR" != "$CLAUDE_LINK" ]; then
  ln -sfn "$SKILL_DIR" "$CLAUDE_LINK"
  echo "linked $CLAUDE_LINK -> $SKILL_DIR"
fi

case ":$PATH:" in
  *":$BIN_DIR:"*) ;;
  *)
    echo "note: $BIN_DIR is not in PATH."
    echo "      add: export PATH=\"$BIN_DIR:\$PATH\""
    ;;
esac

echo "running sanity checks..."
"$TARGET_BIN" version
"$TARGET_BIN" env --json

echo "installed $TARGET_BIN"
