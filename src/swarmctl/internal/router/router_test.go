package router

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"agent-swarm/swarmctl/internal/store"
)

func hideT3CLI(t *testing.T) {
	t.Helper()
	t.Setenv("SWARM_T3_CLI", "")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", t.TempDir())
	parts := filepath.SplitList(os.Getenv("PATH"))
	kept := make([]string, 0, len(parts))
	for _, dir := range parts {
		hasT3 := false
		for _, name := range []string{"t3", "t3.exe", "t3.cmd", "t3.bat"} {
			if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
				hasT3 = true
				break
			}
		}
		if !hasT3 {
			kept = append(kept, dir)
		}
	}
	t.Setenv("PATH", strings.Join(kept, string(os.PathListSeparator)))
}

func newRouterRun(t *testing.T) (string, *store.Plan) {
	t.Helper()
	t.Setenv("SWARM_HOME", t.TempDir())
	runDir, plan, err := store.InitRun(store.InitOptions{
		ProjectDir: t.TempDir(),
		Title:      "router test",
		Runtime:    "standalone",
		T3Mode:     "wave",
	})
	if err != nil {
		t.Fatalf("InitRun: %v", err)
	}
	return runDir, plan
}

func writeExecutable(t *testing.T, dir, name, body string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell test fixture")
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("#!/bin/sh\nset -eu\n"+body), 0o755); err != nil {
		t.Fatalf("write executable %s: %v", name, err)
	}
	return path
}

func installMockRex(t *testing.T) (logPath, counterPath string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell test fixture")
	}
	dir := t.TempDir()
	logPath = filepath.Join(dir, "rex.log")
	counterPath = filepath.Join(dir, "counter")
	t.Setenv("REX_TEST_LOG", logPath)
	t.Setenv("REX_TEST_COUNTER", counterPath)
	writeExecutable(t, dir, "rex", `
printf '%s\n' "$*" >> "$REX_TEST_LOG"
if [ -n "${REX_TEST_DELAY-}" ]; then sleep "$REX_TEST_DELAY"; fi
case "$1" in
  window)
    n=0
    [ ! -f "$REX_TEST_COUNTER" ] || n=$(cat "$REX_TEST_COUNTER")
    n=$((n + 1))
    printf '%s\n' "$n" > "$REX_TEST_COUNTER"
    printf '{"window_id":"win-%s","block_id":"block-%s","block_ids":["block-%s"]}\n' "$n" "$n" "$n"
    ;;
  split)
    n=0
    [ ! -f "$REX_TEST_COUNTER" ] || n=$(cat "$REX_TEST_COUNTER")
    n=$((n + 1))
    printf '%s\n' "$n" > "$REX_TEST_COUNTER"
    printf '{"block_id":"block-%s","block_ids":["block-%s"]}\n' "$n" "$n"
    ;;
  block)
    if [ "${2-}" = "inspect" ]; then
      if [ -n "${REX_TEST_INSPECT_FAIL-}" ] && [ -f "$REX_TEST_INSPECT_FAIL" ]; then exit 1; fi
      printf '{"block_id":"%s"}\n' "${3-}"
    elif [ "${2-}" = "call" ]; then
      if [ "${5-}" = "program_status" ]; then
        if [ -n "${REX_TEST_STATUS_FAIL-}" ]; then exit 1; fi
        if [ -n "${REX_TEST_STATUS_JSON-}" ] && [ -f "$REX_TEST_STATUS_JSON" ]; then
          cat "$REX_TEST_STATUS_JSON"
        else
          printf '%s\n' '{"records":[{"state":"idle","app":"codex","updated_at":"2026-12-08T00:00:00Z"}]}'
        fi
      elif [ -n "${REX_TEST_PROCESS_JSON-}" ] && [ -f "$REX_TEST_PROCESS_JSON" ]; then
        cat "$REX_TEST_PROCESS_JSON"
      else
        printf '%s\n' '{"last_exit":null,"foreground":{"pid":100,"name":"codex","path":"","argv0":"","script":""},"child":{"pid":0,"name":"","path":"","argv0":"","script":""}}'
      fi
    fi
    ;;
esac
`)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return logPath, counterPath
}

func TestRexCoalescerCoalescesThreeRapidPostsIntoSingleLine(t *testing.T) {
	logPath, _ := installMockRex(t)

	_, plan := newRouterRun(t)
	coalescer := NewRexCoalescer()
	coalescer.window = 80 * time.Millisecond
	for i := int64(1); i <= 3; i++ {
		post := &store.Post{
			Seq: i, From: "impl-1", To: []string{"coordinator"}, Tag: "note",
			Body: fmt.Sprintf("line %d\nsecond line\rthird line 中文", i),
		}
		coalescer.EnqueuePost("block-coord", plan.RunID, post)
	}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		data, _ := os.ReadFile(logPath)
		if strings.Contains(string(data), "send-key -b block-coord enter") {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	coalescer.FlushAll()
	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("read rex log: %v", err)
	}
	log := string(data)
	if strings.Contains(log, "\r") {
		t.Fatalf("delivery contained carriage return: %q", log)
	}
	sendCount := 0
	for _, line := range strings.Split(strings.TrimSpace(log), "\n") {
		if strings.HasPrefix(line, "send -b block-coord ") {
			sendCount++
		}
	}
	if sendCount != 1 {
		t.Fatalf("rex send calls = %d, want 1; log:\n%s", sendCount, log)
	}
	want := "[SWARM run=" + plan.RunID + " #1-#3 from=@impl-1 to=@coordinator] Run: swarmctl read --run " + plan.RunID + " --since 0"
	if !strings.Contains(log, want) {
		t.Fatalf("coalesced notice missing %q:\n%s", want, log)
	}
	if strings.Contains(log, "line 3") || strings.Contains(log, "second line") {
		t.Fatalf("coalesced notice leaked post body:\n%s", log)
	}
}

func TestRexSpawnGroupsRolesAndSplitsSameRole(t *testing.T) {
	logPath, _ := installMockRex(t)
	runDir, _ := newRouterRun(t)

	spawn := func(id, role string) map[string]any {
		t.Helper()
		res, err := RexSpawn(RexSpawnOpts{
			RunDir: runDir, ID: id, RoleGroup: role, Agent: "codex", Model: "test-model",
		})
		if err != nil {
			t.Fatalf("RexSpawn(%s): %v", id, err)
		}
		return res
	}
	first := spawn("@impl-1", "implementer")
	second := spawn("@impl-2", "implementer")
	third := spawn("@impl-3", "implementer")
	verifier := spawn("@verifier-1", "verifier")

	if first["rex_window_id"] != "win-1" || first["rex_block_id"] != "block-1" {
		t.Fatalf("first spawn = %+v", first)
	}
	if second["rex_window_id"] != first["rex_window_id"] || second["rex_block_id"] != "block-2" {
		t.Fatalf("second spawn = %+v, want same window as first", second)
	}
	if third["rex_window_id"] != first["rex_window_id"] || third["rex_block_id"] != "block-3" {
		t.Fatalf("third spawn = %+v, want same window as first", third)
	}
	if verifier["rex_window_id"] != "win-4" || verifier["rex_block_id"] != "block-4" {
		t.Fatalf("verifier spawn = %+v, want new tab", verifier)
	}

	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	log := string(data)
	checks := []string{
		"window new role:implementer",
		"--focus=false",
		"split -b block-1 --split=right",
		"split -b block-2 --split=below",
		"window new role:verifier",
	}
	for _, want := range checks {
		if !strings.Contains(log, want) {
			t.Fatalf("rex log missing %q:\n%s", want, log)
		}
	}
	if strings.Count(log, "window new role:implementer") != 1 {
		t.Fatalf("implementer role opened more than one tab:\n%s", log)
	}
	if strings.Count(log, "window new role:verifier") != 1 {
		t.Fatalf("verifier role did not open exactly one tab:\n%s", log)
	}
}

func TestRexLayoutUsesRightSplitWithoutStealingFocus(t *testing.T) {
	logPath, _ := installMockRex(t)
	runDir, _ := newRouterRun(t)
	res, err := RexLayout(runDir, "coord-block", "45")
	if err != nil {
		t.Fatalf("RexLayout: %v", err)
	}
	if res["board_block_id"] != "block-1" || res["coord_block_id"] != "coord-block" {
		t.Fatalf("RexLayout result = %+v", res)
	}
	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	log := string(data)
	for _, want := range []string{"split -b coord-block", "--split=right", "--ratio 45", "--focus=false", "Swarm Board"} {
		if !strings.Contains(log, want) {
			t.Fatalf("rex log missing %q:\n%s", want, log)
		}
	}
	plan, err := store.LoadPlan(runDir)
	if err != nil {
		t.Fatal(err)
	}
	if plan.BoardBlockID != "block-1" || plan.CoordBlockID != "coord-block" {
		t.Fatalf("plan was not updated: %+v", plan)
	}
}

func TestOSC7501StripsControlsAndUsesValidBase64(t *testing.T) {
	if got := stripControl("a\nb\rc\x1bd\x7fe\u0085f"); got != "abcdef" {
		t.Fatalf("stripControl = %q, want abcdef", got)
	}
	f, err := os.CreateTemp(t.TempDir(), "osc-*")
	if err != nil {
		t.Fatal(err)
	}
	EmitOSC7501(f, "working", "impl-1", "完成\nnext")
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(f.Name())
	if err != nil {
		t.Fatal(err)
	}
	seq := string(data)
	if !strings.HasPrefix(seq, "\x1b]7501;state=working:app=swarm:title=") || !strings.HasSuffix(seq, "\x1b\\") {
		t.Fatalf("unexpected OSC sequence: %q", seq)
	}
	titleEncoded := strings.Split(strings.Split(seq, "title=")[1], ":msg=")[0]
	title, err := base64.StdEncoding.DecodeString(titleEncoded)
	if err != nil {
		t.Fatalf("title is not valid base64 %q: %v", titleEncoded, err)
	}
	if string(title) != "@impl-1" {
		t.Fatalf("title = %q", title)
	}
	msgEncoded := strings.Split(strings.Split(seq, ":msg=")[1], "\x1b\\")[0]
	msg, err := base64.StdEncoding.DecodeString(msgEncoded)
	if err != nil {
		t.Fatalf("message is not valid base64 %q: %v", msgEncoded, err)
	}
	if string(msg) != "完成next" {
		t.Fatalf("message = %q, want control chars stripped", msg)
	}
	if strings.Contains(seq, "完成") || strings.Contains(titleEncoded, "\n") {
		t.Fatal("OSC payload leaked raw text/control characters")
	}
}

func TestBuildAgentCmdAllSupportedCLIs(t *testing.T) {
	dshHome := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dshHome, "profiles", "tui"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DSH_HOME", dshHome)
	t.Setenv("SWARM_DSH_PROFILE", "")
	tests := []struct {
		agent string
		model string
		want  []string
	}{
		{agent: "claude", model: "model-x", want: []string{"claude", "--model", "model-x", "--", "prompt text"}},
		{agent: "codex", model: "model-x", want: []string{"codex", "-m", "model-x", "--", "prompt text"}},
		{agent: "agy", model: "model-x", want: []string{"agy", "--model", "model-x", "--prompt-interactive=prompt text"}},
		{agent: "grok", model: "model-x", want: []string{"grok", "-m", "model-x", "--", "prompt text"}},
		{agent: "pi", model: "model-x", want: []string{"pi", "--model", "model-x", "--", "prompt text"}},
		{agent: "dsh", model: "", want: []string{"dsh", "--profile", "tui", "--", "prompt text"}},
	}
	for _, tc := range tests {
		t.Run(tc.agent, func(t *testing.T) {
			got, err := BuildAgentCmd(tc.agent, tc.model, "prompt text")
			if err != nil {
				t.Fatalf("BuildAgentCmd: %v", err)
			}
			if strings.Join(got, "\x00") != strings.Join(tc.want, "\x00") {
				t.Fatalf("argv = %q, want %q", got, tc.want)
			}
		})
	}
	if _, err := BuildAgentCmd("unknown", "", ""); err == nil {
		t.Fatal("unknown agent was accepted")
	}
}

func TestT3PushNodeCommandAndWindowsStdinEscaping(t *testing.T) {
	t.Run("node channel", func(t *testing.T) {
		dir := t.TempDir()
		argsPath := filepath.Join(dir, "args")
		stdinPath := filepath.Join(dir, "stdin")
		envPath := filepath.Join(dir, "env")
		node := writeExecutable(t, dir, "mock-node", `
printf '%s\n' "$@" > "$T3_TEST_ARGS"
cat > "$T3_TEST_STDIN"
printf '%s' "${ELECTRON_RUN_AS_NODE-}" > "$T3_TEST_ENV"
printf '%s' '{"result":{"ok":true}}'
`)
		t.Setenv("T3_ACP_MCP_NODE", node)
		t.Setenv("T3_ACP_MCP_CALL", "")
		t.Setenv("T3_ACP_MCP_ENTRYPOINT", "/mock/entry.js")
		t.Setenv("T3_ACP_MCP_ENDPOINT", "https://mcp.example.invalid")
		t.Setenv("T3_ACP_MCP_AUTHORIZATION", "Bearer test")
		t.Setenv("T3_TEST_ARGS", argsPath)
		t.Setenv("T3_TEST_STDIN", stdinPath)
		t.Setenv("T3_TEST_ENV", envPath)
		if err := T3Push(context.Background(), "thread-1", "你好\nqueue"); err != nil {
			t.Fatalf("T3Push: %v", err)
		}
		data, err := os.ReadFile(argsPath)
		if err != nil {
			t.Fatal(err)
		}
		args := strings.Split(strings.TrimSpace(string(data)), "\n")
		if len(args) != 4 || args[0] != "/mock/entry.js" || args[1] != "acp-mcp-call" || args[2] != "t3_thread_send" {
			t.Fatalf("node argv = %q", args)
		}
		if args[3] != "-" {
			t.Fatalf("node stdin placeholder = %q, want -", args[3])
		}
		stdinData, err := os.ReadFile(stdinPath)
		if err != nil {
			t.Fatal(err)
		}
		var payload map[string]string
		if err := json.Unmarshal(stdinData, &payload); err != nil {
			t.Fatalf("payload JSON: %v", err)
		}
		if payload["threadId"] != "thread-1" || payload["message"] != "你好\nqueue" || payload["mode"] != "queue" {
			t.Fatalf("payload = %+v", payload)
		}
		envData, _ := os.ReadFile(envPath)
		if string(envData) != "1" {
			t.Fatalf("ELECTRON_RUN_AS_NODE = %q, want 1", envData)
		}
	})

	t.Run("windows call channel", func(t *testing.T) {
		dir := t.TempDir()
		argsPath := filepath.Join(dir, "args")
		stdinPath := filepath.Join(dir, "stdin")
		call := writeExecutable(t, dir, "mock-call", `
printf '%s\n' "$@" > "$T3_TEST_ARGS"
cat > "$T3_TEST_STDIN"
printf '%s' '{"result":{"ok":true}}'
`)
		t.Setenv("T3_ACP_MCP_NODE", "")
		t.Setenv("T3_ACP_MCP_CALL", call)
		t.Setenv("T3_ACP_MCP_ENDPOINT", "https://mcp.example.invalid")
		t.Setenv("T3_ACP_MCP_AUTHORIZATION", "Bearer test")
		t.Setenv("T3_TEST_ARGS", argsPath)
		t.Setenv("T3_TEST_STDIN", stdinPath)
		if err := T3Push(context.Background(), "thread-2", "你好😀"); err != nil {
			t.Fatalf("T3Push: %v", err)
		}
		argsData, _ := os.ReadFile(argsPath)
		if got := strings.Join(strings.Split(strings.TrimSpace(string(argsData)), "\n"), " "); got != "t3_thread_send -" {
			t.Fatalf("call argv = %q", got)
		}
		stdin, err := os.ReadFile(stdinPath)
		if err != nil {
			t.Fatal(err)
		}
		for _, b := range stdin {
			if b >= 0x80 {
				t.Fatalf("stdin contains non-ASCII byte %#x: %q", b, stdin)
			}
		}
		if !strings.Contains(string(stdin), `\u4f60`) || !strings.Contains(string(stdin), `\ud83d\ude00`) {
			t.Fatalf("stdin missing Unicode escapes: %s", stdin)
		}
		var payload map[string]string
		if err := json.Unmarshal(stdin, &payload); err != nil {
			t.Fatalf("escaped stdin is invalid JSON: %v", err)
		}
		if payload["message"] != "你好😀" {
			t.Fatalf("round-tripped message = %q", payload["message"])
		}
	})
}

func TestASCIEEscapeHandlesSurrogatePairs(t *testing.T) {
	if got, want := asciiEscape("A你😀"), `A\u4f60\ud83d\ude00`; got != want {
		t.Fatalf("asciiEscape = %q, want %q", got, want)
	}
}
