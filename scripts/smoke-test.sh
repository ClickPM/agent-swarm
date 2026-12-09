#!/usr/bin/env bash
set -euo pipefail

SKILL_DIR="$(cd "$(dirname "$0")/.." && pwd -P)"
TMP_ROOT=""
BIN=""
SWARM_HOME=""
RUN_ID=""
RUN_DIR=""
STARTED=0
SSE_PIDS=""

cleanup() {
  for pid in $SSE_PIDS; do
    kill "$pid" >/dev/null 2>&1 || true
    wait "$pid" >/dev/null 2>&1 || true
  done
  if [ "$STARTED" -eq 1 ] && [ -n "$RUN_ID" ] && [ -n "$BIN" ]; then
    "$BIN" stop --run "$RUN_ID" --json >/dev/null 2>&1 || true
  fi
  if [ -n "$TMP_ROOT" ]; then
    rm -rf "$TMP_ROOT"
  fi
}
trap cleanup EXIT
trap 'echo "smoke-test.sh: failed at line $LINENO: $BASH_COMMAND" >&2' ERR

for tool in git curl jq; do
  if ! command -v "$tool" >/dev/null 2>&1; then
    echo "smoke-test.sh: required tool not found: $tool" >&2
    exit 1
  fi
done

TMP_ROOT="$(mktemp -d)"
export SWARM_HOME="$TMP_ROOT/swarm-home"
REPO="$TMP_ROOT/repo"
mkdir -p "$SWARM_HOME" "$REPO"
BIN="$TMP_ROOT/swarmctl"

# Keep this test completely detached from any live Rex/T3/tmux session.
unset T3CODE_THREAD_ID T3_ACP_MCP_NODE T3_ACP_MCP_CALL T3_ACP_MCP_ENTRYPOINT T3_ACP_MCP_ENDPOINT T3_ACP_MCP_AUTHORIZATION SWARM_T3_CLI
unset REX_BLOCK REX_SESSION TMUX TMUX_PANE

"$SKILL_DIR/scripts/build.sh" --out "$BIN" >/dev/null

git -C "$REPO" init -q
git -C "$REPO" config user.name "Swarm Smoke Test"
git -C "$REPO" config user.email "swarm-smoke@example.invalid"
printf 'initial\n' > "$REPO/tracked.txt"
git -C "$REPO" add tracked.txt
git -C "$REPO" commit -q -m initial

echo "[1/7] env"
"$BIN" env --runtime standalone --json > "$TMP_ROOT/env.json"
jq -e '.runtime == "standalone" and .swarmctl_path != "" and .swarmctl_path != null and .t3.push_channel != ""' "$TMP_ROOT/env.json" >/dev/null

echo "[2/7] init, plan, roster"
"$BIN" init --project "$REPO" --title "Smoke Test Swarm" --runtime standalone --json > "$TMP_ROOT/init.json"
RUN_ID="$(jq -r '.run_id' "$TMP_ROOT/init.json")"
RUN_DIR="$(jq -r '.run_dir' "$TMP_ROOT/init.json")"
"$BIN" plan get --run "$RUN_ID" --json > "$TMP_ROOT/plan-before.json"
"$BIN" plan set --run "$RUN_ID" --title "Smoke Test Swarm Updated" --status active --json > "$TMP_ROOT/plan-after.json"
jq -e '.goal.title == "Smoke Test Swarm Updated" and .status == "active"' "$TMP_ROOT/plan-after.json" >/dev/null
"$BIN" roster add --run "$RUN_ID" --id @impl-1 --role-group implementer --agent codex --status waiting --json > "$TMP_ROOT/roster-add.json"
"$BIN" roster update --run "$RUN_ID" --id @impl-1 --status working --note "smoke test" --round 2 --json > "$TMP_ROOT/roster-update.json"
"$BIN" roster list --run "$RUN_ID" --role-group implementer --json > "$TMP_ROOT/roster-list.json"
jq -e '.members | length == 1 and .[0].id == "impl-1" and .[0].status == "working" and .[0].round == 2' "$TMP_ROOT/roster-list.json" >/dev/null

echo "[3/7] post, broadcast, read, digest"
"$BIN" post --run "$RUN_ID" --from coordinator --to all --tag note --json -- "--help" > "$TMP_ROOT/post.json"
jq -e '.post.body == "--help" and .post.seq == 2 and .seq == 2' "$TMP_ROOT/post.json" >/dev/null
"$BIN" broadcast --run "$RUN_ID" --from coordinator --to all --no-deliver --json "Pinned smoke broadcast" > "$TMP_ROOT/broadcast.json"
jq -e '.post.tag == "broadcast" and .post.meta.sticky == true and .seq == 3' "$TMP_ROOT/broadcast.json" >/dev/null
"$BIN" read --run "$RUN_ID" --tail 2 --json > "$TMP_ROOT/read.json"
jq -e 'length == 2 and .[-1].body == "Pinned smoke broadcast"' "$TMP_ROOT/read.json" >/dev/null
"$BIN" digest --run "$RUN_ID" --for impl-1 --since 0 --max-chars 6000 --json > "$TMP_ROOT/digest.json"
jq -e '.broadcasts[0].tag == "broadcast" and (.text | index("[broadcast]")) != null and ((.text | index("[broadcast]")) < (.text | index("--help")))' "$TMP_ROOT/digest.json" >/dev/null

echo "[4/7] worktree lifecycle"
"$BIN" worktree create --run "$RUN_ID" --member @impl-1 --json > "$TMP_ROOT/worktree-create.json"
WT="$(jq -r '.worktree_path' "$TMP_ROOT/worktree-create.json")"
"$BIN" worktree list --run "$RUN_ID" --json > "$TMP_ROOT/worktree-list-clean.json"
jq -e 'length == 1 and .[0].dirty == false' "$TMP_ROOT/worktree-list-clean.json" >/dev/null
printf 'dirty\n' >> "$WT/tracked.txt"
printf 'untracked\n' > "$WT/untracked.txt"
if "$BIN" worktree landing-check --run "$RUN_ID" --member @impl-1 --strict --json > "$TMP_ROOT/landing-dirty.json" 2> "$TMP_ROOT/landing-dirty.err"; then
  echo "smoke-test.sh: dirty landing-check unexpectedly succeeded" >&2
  exit 1
else
  status=$?
  if [ "$status" -ne 1 ]; then
    echo "smoke-test.sh: dirty landing-check exited $status, expected 1" >&2
    exit 1
  fi
fi
jq -e '.clean == false and (.items[0].dirty_modified | index("tracked.txt")) != null and (.items[0].untracked | index("untracked.txt")) != null' "$TMP_ROOT/landing-dirty.json" >/dev/null
git -C "$WT" add tracked.txt untracked.txt
git -C "$WT" commit -q -m "smoke changes"
"$BIN" worktree landing-check --run "$RUN_ID" --member @impl-1 --strict --json > "$TMP_ROOT/landing-clean.json"
jq -e '.clean == true and .items[0].commits_ahead == 1' "$TMP_ROOT/landing-clean.json" >/dev/null
"$BIN" worktree remove --run "$RUN_ID" --member @impl-1 --json > "$TMP_ROOT/worktree-remove.json"
[ ! -d "$WT" ]

echo "[5/7] detached server auth and security"
STARTED=1
"$BIN" serve --run "$RUN_ID" --runtime standalone --no-t3-push --detach --json > "$TMP_ROOT/serve.json"
SERVER_JSON="$RUN_DIR/server.json"
[ -f "$SERVER_JSON" ]
PORT="$(jq -r '.port' "$SERVER_JSON")"
TOKEN="$(jq -r '.token' "$SERVER_JSON")"
BASE="http://127.0.0.1:$PORT"
if [ "$(uname -s)" = "Darwin" ]; then
  PERM="$(stat -f '%Lp' "$SERVER_JSON")"
else
  PERM="$(stat -c '%a' "$SERVER_JSON")"
fi
[ "$PERM" = "600" ]

http_code() {
  curl -sS -o /dev/null -w '%{http_code}' "$@"
}

wait_for_text() {
  file="$1"
  needle="$2"
  for _ in $(seq 1 50); do
    if [ -f "$file" ] && grep -F "$needle" "$file" >/dev/null 2>&1; then
      return 0
    fi
    sleep 0.1
  done
  return 1
}

wait_for_absent() {
  path="$1"
  for _ in $(seq 1 50); do
    [ ! -e "$path" ] && return 0
    sleep 0.1
  done
  return 1
}

[ "$(http_code "$BASE/api/state")" = "401" ]
[ "$(http_code -H 'Host: 127.0.0.1.evil.com' "$BASE/api/state")" = "403" ]
[ "$(http_code -H "Origin: http://127.0.0.1.evil.com:$PORT" "$BASE/api/state")" = "403" ]
curl -sS "$BASE/" > "$TMP_ROOT/index-no-token.html"
if grep -F "$TOKEN" "$TMP_ROOT/index-no-token.html" >/dev/null; then
  echo "smoke-test.sh: unauthenticated index leaked server token" >&2
  exit 1
fi
curl -sS "$BASE/?token=$TOKEN" > "$TMP_ROOT/index-token.html"
grep -F "$TOKEN" "$TMP_ROOT/index-token.html" >/dev/null
[ "$(http_code -H "X-Swarm-Token: $TOKEN" "$BASE/api/state")" = "200" ]

BROADCAST_CODE="$(curl -sS -o "$TMP_ROOT/http-broadcast.json" -w '%{http_code}' -X POST -H "X-Swarm-Token: $TOKEN" -H 'Content-Type: application/json' --data '{"from":"human","to":["all"],"body":"HTTP broadcast"}' "$BASE/api/broadcast")"
[ "$BROADCAST_CODE" = "200" ]
jq -e '.post.tag == "broadcast" and .delivery.ok == true and (.delivery | has("mode"))' "$TMP_ROOT/http-broadcast.json" >/dev/null

echo "[6/7] SSE live update and Last-Event-ID replay"
curl -sS -N --max-time 8 -H "X-Swarm-Token: $TOKEN" "$BASE/api/events" > "$TMP_ROOT/events-live.txt" &
SSE_PID=$!
SSE_PIDS="$SSE_PIDS $SSE_PID"
wait_for_text "$TMP_ROOT/events-live.txt" ": connected"
curl -sS -X POST -H "X-Swarm-Token: $TOKEN" -H 'Content-Type: application/json' --data '{"from":"human","to":["all"],"tag":"note","body":"sse-live-marker","no_deliver":true}' "$BASE/api/post" > "$TMP_ROOT/sse-post.json"
found=0
for _ in $(seq 1 50); do
  if grep -F 'sse-live-marker' "$TMP_ROOT/events-live.txt" >/dev/null 2>&1; then
    found=1
    break
  fi
  sleep 0.1
done
[ "$found" -eq 1 ]
LAST_ID="$(grep '^id:' "$TMP_ROOT/events-live.txt" | tail -n 1 | awk '{print $2}')"
[ -n "$LAST_ID" ]
curl -sS -X POST -H "X-Swarm-Token: $TOKEN" -H 'Content-Type: application/json' --data '{"from":"human","to":["all"],"tag":"note","body":"sse-replay-marker","no_deliver":true}' "$BASE/api/post" > "$TMP_ROOT/sse-replay-post.json"
curl -sS -N --max-time 5 -H "X-Swarm-Token: $TOKEN" -H "Last-Event-ID: $LAST_ID" "$BASE/api/events" > "$TMP_ROOT/events-replay.txt" &
SSE_PID=$!
SSE_PIDS="$SSE_PIDS $SSE_PID"
wait_for_text "$TMP_ROOT/events-replay.txt" ": connected"
found=0
for _ in $(seq 1 50); do
  if grep -F 'sse-replay-marker' "$TMP_ROOT/events-replay.txt" >/dev/null 2>&1; then
    found=1
    break
  fi
  sleep 0.1
done
[ "$found" -eq 1 ]
for pid in $SSE_PIDS; do
  kill "$pid" >/dev/null 2>&1 || true
  wait "$pid" >/dev/null 2>&1 || true
done
SSE_PIDS=""

echo "[7/7] clean shutdown"
"$BIN" stop --run "$RUN_ID" --json > "$TMP_ROOT/stop.json"
STARTED=0
jq -e '.ok == true and .server_stopped == true and .status == "completed"' "$TMP_ROOT/stop.json" >/dev/null
wait_for_absent "$SERVER_JSON"
if curl -sS --max-time 1 "$BASE/api/health" >/dev/null 2>&1; then
  echo "smoke-test.sh: daemon still responds after stop" >&2
  exit 1
fi

echo "smoke-test: PASS"
