#!/usr/bin/env bash
set -euo pipefail

usage() {
  cat <<'EOF'
Usage: scripts/build.sh [--out PATH | --all]

Build swarmctl for the current OS/architecture, or all supported targets.
EOF
}

INVOKE_DIR="$(pwd -P)"
SKILL_DIR="$(cd "$(dirname "$0")/.." && pwd -P)"
OUT=""
ALL=0

while [ "$#" -gt 0 ]; do
  case "$1" in
    --out)
      if [ "$#" -lt 2 ]; then
        echo "build.sh: --out requires a path" >&2
        exit 2
      fi
      OUT="$2"
      shift 2
      ;;
    --all)
      ALL=1
      shift
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      echo "build.sh: unknown argument: $1" >&2
      usage >&2
      exit 2
      ;;
  esac
done

if [ "$ALL" -eq 1 ] && [ -n "$OUT" ]; then
  echo "build.sh: --out and --all are mutually exclusive" >&2
  exit 2
fi

if ! command -v go >/dev/null 2>&1; then
  echo "build.sh: Go toolchain not found in PATH" >&2
  exit 1
fi

cd "$SKILL_DIR/src/swarmctl"

if [ "$ALL" -eq 0 ]; then
  if [ -z "$OUT" ]; then
    OUT="$SKILL_DIR/dist/swarmctl"
  elif [[ "$OUT" != /* ]]; then
    OUT="$INVOKE_DIR/$OUT"
  fi
  mkdir -p "$(dirname "$OUT")"
  TMP_OUT="${OUT}.tmp.$$"
  trap 'rm -f "$TMP_OUT"' EXIT
  CGO_ENABLED=0 go build -trimpath -o "$TMP_OUT" ./cmd/swarmctl
  chmod +x "$TMP_OUT"
  mv -f "$TMP_OUT" "$OUT"
  trap - EXIT
  echo "built $OUT"
  exit 0
fi

DIST="$SKILL_DIR/dist"
mkdir -p "$DIST"
TARGETS="darwin/arm64 darwin/amd64 linux/amd64 linux/arm64 windows/amd64"
ARTIFACTS=""

for target in $TARGETS; do
  GOOS="${target%%/*}"
  GOARCH="${target##*/}"
  name="swarmctl-${GOOS}-${GOARCH}"
  if [ "$GOOS" = "windows" ]; then
    name="${name}.exe"
  fi
  artifact="$DIST/$name"
  echo "building $target -> $artifact"
  CGO_ENABLED=0 GOOS="$GOOS" GOARCH="$GOARCH" go build -trimpath -o "$artifact" ./cmd/swarmctl
  ARTIFACTS="$ARTIFACTS
$artifact"
done

sha_file() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$1"
  else
    shasum -a 256 "$1"
  fi
}

echo
echo "SHA-256 checksums:"
printf '%s\n' "$ARTIFACTS" | while IFS= read -r artifact; do
  [ -n "$artifact" ] || continue
  sha_file "$artifact"
done
