#!/usr/bin/env bash
set -euo pipefail

SKILL_DIR="$(cd "$(dirname "$0")/.." && pwd -P)"
BIN_DIR="$HOME/.local/bin"
TARGET_BIN="$BIN_DIR/swarmctl"
TMP_BIN="$BIN_DIR/.swarmctl.tmp.$$"

cleanup() {
  rm -f "$TMP_BIN"
}
trap cleanup EXIT

# Always install into standard cross-agent and Claude global skill dirs,
# plus any installed harness-specific global skill dirs (Antigravity/agy, Grok, Cursor).
SKILL_ROOTS=(
  "$HOME/.agents/skills"
  "$HOME/.claude/skills"
)
if [ -d "$HOME/.gemini" ] || command -v agy >/dev/null 2>&1; then
  SKILL_ROOTS+=("$HOME/.gemini/config/skills")
fi
if [ -d "$HOME/.grok" ] || command -v grok >/dev/null 2>&1; then
  SKILL_ROOTS+=("$HOME/.grok/skills")
fi
if [ -d "$HOME/.cursor" ]; then
  SKILL_ROOTS+=("$HOME/.cursor/skills")
fi

mkdir -p "$BIN_DIR"
for root in "${SKILL_ROOTS[@]}"; do
  mkdir -p "$root"
  link="$root/agent-swarm"
  if [ "$SKILL_DIR" != "$link" ] && [ -e "$link" ] && [ ! -L "$link" ]; then
    echo "install.sh: $link exists and is not a symlink; refusing to replace it" >&2
    exit 1
  fi
done

echo "building swarmctl..."
"$SKILL_DIR/scripts/build.sh" --out "$TMP_BIN"
chmod +x "$TMP_BIN"
mv -f "$TMP_BIN" "$TARGET_BIN"

for root in "${SKILL_ROOTS[@]}"; do
  link="$root/agent-swarm"
  if [ "$SKILL_DIR" != "$link" ]; then
    ln -sfn "$SKILL_DIR" "$link"
    echo "linked $link -> $SKILL_DIR"
  fi
done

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
