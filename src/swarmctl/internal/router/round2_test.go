package router

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"agent-swarm/swarmctl/internal/store"
)

func writeRexStatusJSON(t *testing.T, content string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "program-status.json")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("REX_TEST_STATUS_JSON", path)
}

func setupRexDeliveryRun(t *testing.T) (string, *store.Plan) {
	t.Helper()
	t.Setenv("SWARM_HOME", t.TempDir())
	runDir, plan, err := store.InitRun(store.InitOptions{ProjectDir: t.TempDir(), Title: "rex readiness", Runtime: "rex", T3Mode: "wave"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.UpdateRoster(runDir, func(r *store.Roster) error {
		r.Members = append(r.Members, store.Member{ID: "impl-1", RoleGroup: "implementer", InstanceIndex: 1, RexBlockID: "block-1", Status: "working"})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return runDir, plan
}

func TestRound2RexProgramStatusReadinessMatrix(t *testing.T) {
	installMockRex(t)
	for _, tc := range []struct {
		name   string
		status string
		fail   bool
		want   string
	}{
		{name: "working", status: `{"records":[{"state":"working","app":"codex"}]}`, want: "target readiness unconfirmed (not idle)"},
		{name: "blocked", status: `{"records":[{"state":"blocked","app":"codex"}]}`, want: "state is blocked"},
		{name: "error", status: `{"records":[{"state":"error","app":"codex"}]}`, want: "state is error"},
		{name: "empty records", status: `{"records":[]}`, want: "no program_status records"},
		{name: "non idle root", status: `{"records":[{"id":"","state":"waiting","app":"codex"}]}`, want: "not idle"},
		{name: "command failed", fail: true, want: "program_status failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("REX_TEST_STATUS_FAIL", "")
			writeRexStatusJSON(t, tc.status)
			if tc.fail {
				t.Setenv("REX_TEST_STATUS_FAIL", "1")
			}
			err := rexCheckBlockReady("block-1")
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("readiness error = %v, want substring %q", err, tc.want)
			}

			runDir, plan := setupRexDeliveryRun(t)
			res := New(runDir, plan.Runtime, false, "").Deliver(context.Background(), &store.Post{Seq: 2, From: "human", To: []string{"impl-1"}, Tag: "broadcast", Body: "hello"})
			if res.Mode != "board_only" || res.OK || res.Status != "board_only" || !strings.Contains(res.Error, "target readiness unconfirmed (not idle)") {
				t.Fatalf("delivery = %+v", res)
			}
		})
	}

	t.Setenv("REX_TEST_STATUS_FAIL", "")
	writeRexStatusJSON(t, `{"records":[{"id":"","state":"idle","app":"codex"}]}`)
	if err := rexCheckBlockReady("block-1"); err != nil {
		t.Fatalf("idle root rejected: %v", err)
	}
	writeRexStatusJSON(t, `{"records":[{"id":"child","state":"idle","app":"codex"}]}`)
	if err := rexCheckBlockReady("block-1"); err != nil {
		t.Fatalf("idle non-root record rejected: %v", err)
	}
	// Interactive CLIs like pi and antigravity report OSC 7501 state "done"
	// while waiting at their input prompt after finishing a turn.
	writeRexStatusJSON(t, `{"records":[{"state":"done","app":"pi","effective_app":"pi"}]}`)
	if err := rexCheckBlockReady("block-1"); err != nil {
		t.Fatalf("done root record (pi) rejected: %v", err)
	}
	writeRexStatusJSON(t, `{"records":[{"id":"child","state":"done","app":"antigravity"}]}`)
	if err := rexCheckBlockReady("block-1"); err != nil {
		t.Fatalf("done non-root record (antigravity) rejected: %v", err)
	}
}

func installMockTmux(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell test fixture")
	}
	dir := t.TempDir()
	logPath := filepath.Join(dir, "tmux.log")
	t.Setenv("TMUX_TEST_LOG", logPath)
	writeExecutable(t, dir, "tmux", `
printf '%s\n' "$*" >> "$TMUX_TEST_LOG"
if [ "$1" = "display-message" ]; then
  printf '%s\n' "${TMUX_TEST_COMMAND:-codex}"
fi
`)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return logPath
}

func setupTmuxRun(t *testing.T) string {
	t.Helper()
	t.Setenv("SWARM_HOME", t.TempDir())
	runDir, _, err := store.InitRun(store.InitOptions{ProjectDir: t.TempDir(), Title: "tmux", Runtime: "tmux", T3Mode: "wave"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.UpdateRoster(runDir, func(r *store.Roster) error {
		r.Members = append(r.Members, store.Member{ID: "impl-1", RoleGroup: "implementer", InstanceIndex: 1, TmuxPaneID: "%1", Status: "working"})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return runDir
}

func TestRound2TmuxDefaultBoardOnlyAndExplicitReadinessGate(t *testing.T) {
	logPath := installMockTmux(t)
	runDir := setupTmuxRun(t)
	post := &store.Post{Seq: 2, From: "human", To: []string{"impl-1"}, Tag: "broadcast", Body: "hello"}

	t.Setenv("SWARM_TMUX_ALLOW_SEND", "")
	res := New(runDir, "tmux", false, "").Deliver(context.Background(), post)
	if res.Mode != "board_only" || !res.OK || res.Status != "board_only" || res.Error != "tmux readiness cannot be confirmed; left on board" {
		t.Fatalf("default tmux delivery = %+v", res)
	}
	if data, err := os.ReadFile(logPath); !os.IsNotExist(err) {
		t.Fatalf("tmux was invoked despite default fail-closed gate: %q", data)
	}

	t.Setenv("SWARM_TMUX_ALLOW_SEND", "1")
	t.Setenv("TMUX_TEST_COMMAND", "codex")
	res = New(runDir, "tmux", false, "").Deliver(context.Background(), post)
	if res.Mode != "tmux_send" || !res.OK || res.Status != "delivered" || len(res.Targets) != 1 {
		t.Fatalf("codex tmux delivery = %+v", res)
	}
	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "display-message") || !strings.Contains(string(data), "send-keys") {
		t.Fatalf("tmux readiness/send calls missing:\n%s", data)
	}

	if err := os.Truncate(logPath, 0); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMUX_TEST_COMMAND", "bash")
	res = New(runDir, "tmux", false, "").Deliver(context.Background(), post)
	if res.Mode != "board_only" || res.OK || res.Status != "board_only" || !strings.Contains(res.Error, "refusing terminal injection") {
		t.Fatalf("bash tmux delivery = %+v", res)
	}
	data, err = os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "send-keys") {
		t.Fatalf("bare shell pane received terminal injection:\n%s", data)
	}
}

func TestRound2DeliverViaDaemonOrDirectRexNeverFallsThroughLocally(t *testing.T) {
	logPath, _ := installMockRex(t)
	t.Setenv("SWARM_HOME", t.TempDir())
	runDir, plan, err := store.InitRun(store.InitOptions{ProjectDir: t.TempDir(), Title: "rex daemon", Runtime: "rex", T3Mode: "wave"})
	if err != nil {
		t.Fatal(err)
	}
	post := &store.Post{Seq: 1, From: "human", To: []string{"all"}, Tag: "broadcast", Body: "hello"}

	oldEnsure := EnsureDaemonFunc
	t.Cleanup(func() { EnsureDaemonFunc = oldEnsure })
	EnsureDaemonFunc = func(runDir, runID, runtime, coordThreadID string) (*store.ServerInfo, error) {
		return nil, errors.New("daemon start exploded")
	}
	res := DeliverViaDaemonOrDirect(context.Background(), runDir, post, plan.Runtime, false, "")
	if res.Mode != "board_only" || res.OK || res.Status != "board_only" || !strings.Contains(res.Error, "daemon start exploded") {
		t.Fatalf("daemon-start failure result = %+v", res)
	}
	if data, err := os.ReadFile(logPath); !os.IsNotExist(err) {
		t.Fatalf("rex direct local send occurred after daemon failure: %q", data)
	}

	// A healthy daemon that returns HTTP 500 or an invalid delivery body is also
	// authoritative: rex delivery must not silently retry in-process.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	token := strings.Repeat("a", 64)
	mux := http.NewServeMux()
	mux.HandleFunc("/api/health", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) })
	mux.HandleFunc("/api/internal/deliver", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(500) })
	httpSrv := &http.Server{Handler: mux}
	go func() { _ = httpSrv.Serve(ln) }()
	t.Cleanup(func() { _ = httpSrv.Close() })
	if err := store.SaveServerInfo(runDir, &store.ServerInfo{PID: 12345, RunID: plan.RunID, Host: "127.0.0.1", Port: port, Token: token, Runtime: "rex"}); err != nil {
		t.Fatal(err)
	}
	EnsureDaemonFunc = func(runDir, runID, runtime, coordThreadID string) (*store.ServerInfo, error) {
		t.Fatal("EnsureDaemon called despite healthy daemon")
		return nil, nil
	}
	res = DeliverViaDaemonOrDirect(context.Background(), runDir, post, plan.Runtime, false, "")
	if res.Mode != "board_only" || res.OK || res.Status != "board_only" || !strings.Contains(res.Error, "HTTP 500") {
		t.Fatalf("HTTP 500 daemon result = %+v", res)
	}
	if data, err := os.ReadFile(logPath); !os.IsNotExist(err) {
		t.Fatalf("rex direct local send occurred after daemon HTTP failure: %q", data)
	}
}

func TestRound2RexCoalescerFlushAllDrainsInFlightAndRecordsLastError(t *testing.T) {
	c := NewRexCoalescer()
	c.window = 10 * time.Millisecond
	started := make(chan struct{})
	release := make(chan struct{})
	sendErr := errors.New("slow send failed")
	c.sendFn = func(blockID, line string) error {
		close(started)
		<-release
		return sendErr
	}
	c.onError = func(blockID string, err error) {}
	c.EnqueuePost("block-1", "run-1", &store.Post{Seq: 1, From: "impl-1", To: []string{"coordinator"}})
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("timer flush did not start")
	}
	done := make(chan error, 1)
	go func() { done <- c.FlushAll() }()
	select {
	case err := <-done:
		t.Fatalf("FlushAll returned before in-flight send drained: %v", err)
	case <-time.After(40 * time.Millisecond):
	}
	close(release)
	if err := <-done; !errors.Is(err, sendErr) {
		t.Fatalf("FlushAll error = %v, want joined in-flight send error %v", err, sendErr)
	}
	if got := c.LastError("block-1"); got != sendErr.Error() {
		t.Fatalf("LastError = %q, want %q", got, sendErr)
	}
	if got := c.LastErrors()["block-1"]; got != sendErr.Error() {
		t.Fatalf("LastErrors = %+v", got)
	}
}

func TestRound2RexSpawnRejectsDuplicateActiveMemberAndAllowsDeadRespawn(t *testing.T) {
	installMockRex(t)
	runDir, _ := newRouterRun(t)
	opts := RexSpawnOpts{RunDir: runDir, ID: "impl-1", RoleGroup: "implementer", Agent: "codex"}
	if _, err := RexSpawn(opts); err != nil {
		t.Fatal(err)
	}
	_, err := RexSpawn(opts)
	if err == nil || !strings.Contains(err.Error(), "member @impl-1 is already active in rex block block-1") {
		t.Fatalf("duplicate active spawn error = %v", err)
	}
	failPath := filepath.Join(t.TempDir(), "inspect-fail")
	if err := os.WriteFile(failPath, []byte("1"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("REX_TEST_INSPECT_FAIL", failPath)
	if _, err := RexSpawn(opts); err != nil {
		t.Fatalf("respawn after block death rejected: %v", err)
	}
}

func TestRound2RexPathsAreAbsolutizedBeforeProcessBoundary(t *testing.T) {
	logPath, _ := installMockRex(t)
	base := t.TempDir()
	t.Chdir(base)
	t.Setenv("SWARM_HOME", "relative-home")
	if err := os.WriteFile(filepath.Join(base, "brief.md"), []byte("brief"), 0o644); err != nil {
		t.Fatal(err)
	}
	project := filepath.Join(base, "project")
	if err := os.Mkdir(project, 0o755); err != nil {
		t.Fatal(err)
	}
	runDir, _, err := store.InitRun(store.InitOptions{ProjectDir: project, Title: "absolute", Runtime: "rex", T3Mode: "wave"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := RexLayout(runDir, "coord-block", "45"); err != nil {
		t.Fatal(err)
	}
	if _, err := RexSpawn(RexSpawnOpts{RunDir: runDir, ID: "impl-1", RoleGroup: "implementer", Agent: "codex", BriefFile: "brief.md", Cwd: "project"}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	log := string(data)
	homeAbs, _ := filepath.Abs("relative-home")
	briefAbs, _ := filepath.Abs("brief.md")
	cwdAbs, _ := filepath.Abs("project")
	for _, want := range []string{"--env SWARM_HOME=" + homeAbs, "--brief-file " + briefAbs, "-c " + cwdAbs} {
		if !strings.Contains(log, want) {
			t.Fatalf("rex log missing absolutized %q:\n%s", want, log)
		}
	}
	if strings.Contains(log, "SWARM_HOME=relative-home") || strings.Contains(log, "--brief-file brief.md") {
		t.Fatalf("relative path crossed rex process boundary:\n%s", log)
	}
}

func TestRound2CheckMCPResultStrictShapeMatrix(t *testing.T) {
	rejects := []string{
		"", "   \n", "not json", "null", "[]", "{}", `{"foo":"bar"}`, `{"ok":false}`, `{"isError":true}`, `{"error":"x"}`, `{"result":{"isError":true}}`, `{"status":"failed"}`,
	}
	for _, input := range rejects {
		if err := checkMCPResult([]byte(input)); err == nil {
			t.Errorf("checkMCPResult accepted %q", input)
		}
	}
	accepts := []string{
		`{"result":{"ok":true}}`, `{"content":[{"type":"text","text":"ok"}]}`, `{"structuredContent":{"ok":true}}`, `{"ok":true}`, `{"queued":true}`, `{"threadId":"t1"}`, `{"status":"completed"}`,
	}
	for _, input := range accepts {
		if err := checkMCPResult([]byte(input)); err != nil {
			t.Errorf("checkMCPResult rejected %q: %v", input, err)
		}
	}
}

func TestRound2T3PushRequiresEndpointAuthorizationAndDshRejectsModel(t *testing.T) {
	hideT3CLI(t)
	t.Setenv("T3_ACP_MCP_NODE", "")
	t.Setenv("T3_ACP_MCP_CALL", "/bin/cat")
	t.Setenv("T3_ACP_MCP_ENDPOINT", "")
	t.Setenv("T3_ACP_MCP_AUTHORIZATION", "Bearer test")
	if err := T3Push(context.Background(), "thread-1", "msg"); err == nil || !strings.Contains(err.Error(), "T3_ACP_MCP_ENDPOINT") {
		t.Fatalf("missing endpoint accepted: %v", err)
	}
	t.Setenv("T3_ACP_MCP_ENDPOINT", "https://mcp.example.invalid")
	t.Setenv("T3_ACP_MCP_AUTHORIZATION", "")
	if err := T3Push(context.Background(), "thread-1", "msg"); err == nil || !strings.Contains(err.Error(), "T3_ACP_MCP_AUTHORIZATION") {
		t.Fatalf("missing authorization accepted: %v", err)
	}

	dshHome := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dshHome, "profiles", "tui"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DSH_HOME", dshHome)
	if _, err := BuildAgentCmdWithOpts("dsh", "some-model", "prompt", "", nil); err == nil || !strings.Contains(err.Error(), "does not support --model") {
		t.Fatalf("dsh --model error = %v", err)
	}
}

func TestRound2TmuxSendUsesReadinessInternally(t *testing.T) {
	installMockTmux(t)
	t.Setenv("TMUX_TEST_COMMAND", "vim")
	if err := tmuxSend("%1", "line"); err == nil || !strings.Contains(err.Error(), "refusing terminal injection") {
		t.Fatalf("tmuxSend bypassed readiness: %v", err)
	}
}

func TestRexCoalescerRetriesOnBusyAndCoalesces(t *testing.T) {
	c := NewRexCoalescer()
	c.window = 15 * time.Millisecond
	c.retryWindow = 20 * time.Millisecond
	c.maxRetries = 10
	c.SetRetryOnBusy(true)
	c.onError = nil

	var mu sync.Mutex
	attempts := 0
	var delivered []string
	done := make(chan struct{}, 1)

	c.sendFn = func(blockID, line string) error {
		mu.Lock()
		defer mu.Unlock()
		attempts++
		if attempts <= 2 {
			return fmt.Errorf("%w: target readiness unconfirmed (not idle): rex block %s state is working", ErrRexBlockBusy, blockID)
		}
		delivered = append(delivered, line)
		select {
		case done <- struct{}{}:
		default:
		}
		return nil
	}

	c.EnqueuePost("block-1", "run-1", &store.Post{Seq: 2, From: "impl-1", To: []string{"coordinator"}})
	// Arrive during the retry window and ensure both posts coalesce into #2-#3.
	time.Sleep(25 * time.Millisecond)
	c.EnqueuePost("block-1", "run-1", &store.Post{Seq: 3, From: "impl-2", To: []string{"coordinator"}})

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for busy retry delivery; lastErr=%q", c.LastError("block-1"))
	}

	mu.Lock()
	got := append([]string(nil), delivered...)
	mu.Unlock()
	if len(got) != 1 || !strings.Contains(got[0], "#2-#3") || !strings.Contains(got[0], "--since 1") {
		t.Fatalf("unexpected coalesced retry delivery: %v", got)
	}
	if errMsg := c.LastError("block-1"); errMsg != "" {
		t.Fatalf("expected lastErr cleared after retry success, got %q", errMsg)
	}
	if err := c.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

func TestRexRouterRetryOnBusyOnlyRetriesWorking(t *testing.T) {
	installMockRex(t)
	runDir, plan := setupRexDeliveryRun(t)

	// Working block is queued when RetryOnBusy is enabled.
	writeRexStatusJSON(t, `{"records":[{"state":"working","app":"pi"}]}`)
	r := New(runDir, plan.Runtime, false, "")
	r.SetRetryOnBusy(true)
	r.coalescer.window = 500 * time.Millisecond
	res := r.Deliver(context.Background(), &store.Post{Seq: 2, From: "human", To: []string{"impl-1"}, Tag: "broadcast", Body: "hi"})
	if res.Mode != "rex_send" || !res.OK || !res.Queued || res.Status != "queued" {
		t.Fatalf("working delivery with retryOnBusy = %+v, want queued rex_send", res)
	}
	// Closing must stop pending timers cleanly without hanging.
	_ = r.Close()

	// Blocked/error states must still be rejected immediately even with RetryOnBusy enabled.
	writeRexStatusJSON(t, `{"records":[{"state":"blocked","app":"pi"}]}`)
	r2 := New(runDir, plan.Runtime, false, "")
	r2.SetRetryOnBusy(true)
	res2 := r2.Deliver(context.Background(), &store.Post{Seq: 3, From: "human", To: []string{"impl-1"}, Tag: "broadcast", Body: "hi"})
	if res2.Mode != "board_only" || res2.OK || res2.Queued {
		t.Fatalf("blocked delivery with retryOnBusy = %+v, want rejected board_only", res2)
	}
	_ = r2.Close()
}
