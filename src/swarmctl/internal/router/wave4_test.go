package router

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"agent-swarm/swarmctl/internal/store"
)

func TestWave4WakeLineNeverInjectsBodyOrControlCharacters(t *testing.T) {
	post := &store.Post{
		Seq:  42,
		From: "impl-1\n$(touch pwned)",
		To:   []string{"coordinator\x1b[2J", "impl-2"},
		Tag:  "note",
		Body: "rm -rf /\n\x1b[31mexecuteme\r\n`touch /tmp/pwned`",
	}
	line := WakeLine(post, "run\x1b[2J\nbad")
	if strings.Contains(line, "rm -rf") || strings.Contains(line, "touch") || strings.Contains(line, "\x1b") || strings.ContainsAny(line, "\r\n") {
		t.Fatalf("wake line contains injectable content: %q", line)
	}
	for _, r := range line {
		if r < 0x20 || r > 0x7e {
			t.Fatalf("wake line contains non-printable-ASCII rune %#U: %q", r, line)
		}
	}
	want := "[SWARM run=unknown #42 from=@unknown to=@unknown,@impl-2] Run: swarmctl read --run unknown --since 41"
	if line != want {
		t.Fatalf("WakeLine = %q, want %q", line, want)
	}
	ranged := WakeLineRange("valid-run", 3, 5, "impl-1", []string{"coordinator"})
	if !strings.Contains(ranged, "#3-#5") || !strings.Contains(ranged, "--since 2") {
		t.Fatalf("WakeLineRange = %q", ranged)
	}
}

func writeRexProcessJSON(t *testing.T, content string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "process.json")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("REX_TEST_PROCESS_JSON", path)
}

func TestWave4RexReadinessRejectsExitedAndBareShell(t *testing.T) {
	installMockRex(t)
	writeRexProcessJSON(t, `{"last_exit":0,"foreground":{"pid":100,"name":"codex"}}`)
	if err := rexCheckBlockReady("block-1"); err == nil || !strings.Contains(err.Error(), "exited") {
		t.Fatalf("exited process accepted: %v", err)
	}
	writeRexProcessJSON(t, `{"last_exit":null,"foreground":{"pid":100,"name":"zsh","path":"/bin/zsh","script":""}}`)
	if err := rexCheckBlockReady("block-1"); err == nil || !strings.Contains(err.Error(), "refusing terminal injection") {
		t.Fatalf("bare shell accepted: %v", err)
	}
	writeRexProcessJSON(t, `{"last_exit":null,"foreground":{"pid":100,"name":"codex","script":""}}`)
	if err := rexCheckBlockReady("block-1"); err != nil {
		t.Fatalf("agent process rejected: %v", err)
	}
}

func TestWave4RouterRexUnreadyTargetStaysBoardOnlyFailed(t *testing.T) {
	installMockRex(t)
	writeRexProcessJSON(t, `{"last_exit":null,"foreground":{"pid":100,"name":"bash","script":""}}`)
	t.Setenv("SWARM_HOME", t.TempDir())
	runDir, plan, err := store.InitRun(store.InitOptions{ProjectDir: t.TempDir(), Title: "rex", Runtime: "rex", T3Mode: "wave"})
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
	r := New(runDir, plan.Runtime, false, "")
	res := r.Deliver(context.Background(), &store.Post{Seq: 2, From: "human", To: []string{"impl-1"}, Tag: "broadcast", Body: "hello"})
	if res.Mode != "board_only" || res.OK || res.Queued || res.Status != "board_only" || !strings.Contains(res.Error, "refusing terminal injection") {
		t.Fatalf("delivery = %+v", res)
	}
}

func TestWave4RexCoalescerGenerationRaceAndErrorReporting(t *testing.T) {
	c := NewRexCoalescer()
	c.window = 25 * time.Millisecond
	var mu sync.Mutex
	sent := []string{}
	c.sendFn = func(blockID, line string) error {
		mu.Lock()
		sent = append(sent, line)
		mu.Unlock()
		return nil
	}
	post1 := &store.Post{Seq: 1, From: "impl-1", To: []string{"coordinator"}}
	post2 := &store.Post{Seq: 2, From: "impl-1", To: []string{"coordinator"}}
	c.EnqueuePost("block-1", "run-1", post1)
	c.EnqueuePost("block-1", "run-1", post2)
	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(sent)
		mu.Unlock()
		if n > 0 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(sent) != 1 {
		t.Fatalf("sent count = %d, want exactly one coalesced send: %q", len(sent), sent)
	}
	if !strings.Contains(sent[0], "#1-#2") || strings.Contains(sent[0], "unknown") {
		t.Fatalf("coalesced line = %q", sent[0])
	}

	c2 := NewRexCoalescer()
	sendErr := errors.New("send exploded")
	c2.sendFn = func(blockID, line string) error { return sendErr }
	var gotErr error
	c2.onError = func(blockID string, err error) { gotErr = err }
	c2.EnqueuePost("block-1", "run-1", post1)
	if err := c2.FlushAll(); !errors.Is(err, sendErr) {
		t.Fatalf("FlushAll error = %v, want %v", err, sendErr)
	}
	if !errors.Is(gotErr, sendErr) {
		t.Fatalf("onError = %v", gotErr)
	}
}

func TestWave4RexSpawnSerializationDeadAnchorAndKeepOpen(t *testing.T) {
	logPath, _ := installMockRex(t)
	runDir, _ := newRouterRun(t)
	const n = 4
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		i := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := RexSpawn(RexSpawnOpts{RunDir: runDir, ID: fmt.Sprintf("impl-%d", i+1), RoleGroup: "implementer", Agent: "codex"})
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent spawn: %v", err)
		}
	}
	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	log := string(data)
	if strings.Count(log, "window new role:implementer") != 1 {
		t.Fatalf("spawn lock failed to serialize role tab creation:\n%s", log)
	}
	if !strings.Contains(log, "--keep-open") {
		t.Fatalf("spawn command missing --keep-open:\n%s", log)
	}

	// When every recorded anchor is dead, spawning falls back to a new tab.
	failPath := filepath.Join(t.TempDir(), "inspect-fail")
	if err := os.WriteFile(failPath, []byte("1"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("REX_TEST_INSPECT_FAIL", failPath)
	dshHome := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dshHome, "profiles", "tui"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DSH_HOME", dshHome)
	if _, err := RexSpawn(RexSpawnOpts{RunDir: runDir, ID: "impl-5", RoleGroup: "implementer", Agent: "dsh", DshProfile: "tui"}); err != nil {
		t.Fatal(err)
	}
	data, _ = os.ReadFile(logPath)
	if got := strings.Count(string(data), "window new role:implementer"); got != 2 {
		t.Fatalf("dead anchor did not fall back to a new tab (count %d):\n%s", got, data)
	}
	if !strings.Contains(string(data), "--dsh-profile tui") {
		t.Fatalf("spawn did not forward --dsh-profile:\n%s", data)
	}
}

func TestWave4RexSpawnPreservesFastTerminalStatus(t *testing.T) {
	_, _ = installMockRex(t)
	t.Setenv("REX_TEST_DELAY", "0.2")
	runDir, _ := newRouterRun(t)
	marked := make(chan error, 1)
	go func() {
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			roster, err := store.LoadRoster(runDir)
			if err == nil {
				for _, m := range roster.Members {
					if m.ID == "fast-1" && m.Status == "working" {
						_, err := store.UpdateRoster(runDir, func(r *store.Roster) error {
							for i := range r.Members {
								if r.Members[i].ID == "fast-1" {
									r.Members[i].Status = "done"
									r.Members[i].UpdatedAt = store.NowUTC()
								}
							}
							return nil
						})
						marked <- err
						return
					}
				}
			}
			time.Sleep(10 * time.Millisecond)
		}
		marked <- fmt.Errorf("reserved member never appeared")
	}()
	res, err := RexSpawn(RexSpawnOpts{RunDir: runDir, ID: "fast-1", RoleGroup: "implementer", Agent: "codex"})
	if err != nil {
		t.Fatal(err)
	}
	if err := <-marked; err != nil {
		t.Fatal(err)
	}
	if res["status"] != "done" {
		t.Fatalf("spawn result status = %v, want done preserved: %+v", res["status"], res)
	}
	roster, err := store.LoadRoster(runDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range roster.Members {
		if m.ID == "fast-1" && m.Status != "done" {
			t.Fatalf("terminal status was clobbered to %q", m.Status)
		}
	}
}

func TestWave4T3HelpersMCPResultsAndHumanBroadcastOnlyAutoPush(t *testing.T) {
	exe, args, cmdLine, err := t3CallCommandArgs("windows", `C:\tools\mcp.CMD`)
	if err != nil {
		t.Fatal(err)
	}
	if exe != "cmd.exe" || len(args) != 4 || args[3] != `"C:\tools\mcp.CMD" t3_thread_send -` {
		t.Fatalf("windows cmd dispatch = %q %#v", exe, args)
	}
	if cmdLine == "" {
		t.Fatal("windows cmd dispatch missing cmdLine")
	}
	exe, args, cmdLine, err = t3CallCommandArgs("linux", "/opt/mcp-call")
	if err != nil {
		t.Fatal(err)
	}
	if exe != "/opt/mcp-call" || strings.Join(args, "|") != "t3_thread_send|-" || cmdLine != "" {
		t.Fatalf("unix call dispatch = %q %#v", exe, args)
	}
	if err := checkMCPResult([]byte(`{"isError":true}`)); err == nil {
		t.Fatal("top-level isError was not detected")
	}
	if err := checkMCPResult([]byte(`{"error":"boom"}`)); err == nil {
		t.Fatal("error field was not detected")
	}
	if err := checkMCPResult([]byte(`{"result":{"isError":true}}`)); err == nil {
		t.Fatal("nested result.isError was not detected")
	}
	if err := checkMCPResult([]byte(`{"result":{"ok":true}}`)); err != nil {
		t.Fatalf("successful MCP envelope rejected: %v", err)
	}

	if runtime.GOOS == "windows" {
		return
	}
	t.Run("posix mock", func(t *testing.T) {
		dir := t.TempDir()
		logPath := filepath.Join(dir, "t3.log")
		call := writeExecutable(t, dir, "mock-t3-call", `
printf 'called\n' > "$T3_TEST_LOG"
cat >/dev/null
printf '%s' '{"result":{"ok":true}}'
`)
		// An incomplete node channel must not mask a usable call channel.
		t.Setenv("T3_ACP_MCP_NODE", "")
		t.Setenv("T3_ACP_MCP_ENDPOINT", "https://mcp.example.invalid")
		t.Setenv("T3_ACP_MCP_AUTHORIZATION", "Bearer test")
		t.Setenv("T3_ACP_MCP_CALL", call)
		t.Setenv("T3_TEST_LOG", logPath)

		t.Setenv("SWARM_HOME", t.TempDir())
		runDir, plan, err := store.InitRun(store.InitOptions{ProjectDir: t.TempDir(), Title: "t3", Runtime: "t3", T3Mode: "wave"})
		if err != nil {
			t.Fatal(err)
		}
		r := New(runDir, plan.Runtime, true, "thread-1")
		worker := r.DeliverSync(context.Background(), &store.Post{Seq: 2, From: "impl-1", To: []string{"coordinator"}, Tag: "result", Body: "ordinary result"})
		if worker.Mode != "board_only" {
			t.Fatalf("worker result triggered delivery mode %q", worker.Mode)
		}
		if _, err := os.Stat(logPath); !os.IsNotExist(err) {
			t.Fatalf("worker result invoked T3 push; stat err=%v", err)
		}
		human := r.DeliverSync(context.Background(), &store.Post{Seq: 3, From: "human", To: []string{"coordinator"}, Tag: "broadcast", Body: "direction"})
		if human.Mode != "t3_push" {
			t.Fatalf("human broadcast delivery = %+v, want t3_push", human)
		}
		if data, err := os.ReadFile(logPath); err != nil || !strings.Contains(string(data), "called") {
			t.Fatalf("human broadcast did not invoke T3 push: %q, %v", data, err)
		}
	})
}

func TestWave4WorkerWrapMissingBriefFailsBeforeLaunch(t *testing.T) {
	t.Setenv("SWARM_HOME", t.TempDir())
	runDir, _, err := store.InitRun(store.InitOptions{ProjectDir: t.TempDir(), Title: "worker", Runtime: "standalone", T3Mode: "wave"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.UpdateRoster(runDir, func(r *store.Roster) error {
		r.Members = append(r.Members, store.Member{ID: "impl-1", RoleGroup: "implementer", InstanceIndex: 1, Status: "waiting"})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	code := WorkerWrap(WorkerWrapOpts{RunDir: runDir, ID: "impl-1", Agent: "claude", BriefFile: filepath.Join(t.TempDir(), "missing-brief.md")})
	if code != 1 {
		t.Fatalf("WorkerWrap exit = %d, want 1", code)
	}
	roster, err := store.LoadRoster(runDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range roster.Members {
		if m.ID == "impl-1" && m.Status != "error" {
			t.Fatalf("member status = %q, want error", m.Status)
		}
	}
}

func TestWave4RexFocusAllowsEitherWindowOrBlockAndRejectsDash(t *testing.T) {
	logPath, _ := installMockRex(t)
	if err := RexFocus("", "block-1"); err != nil {
		t.Fatalf("block-only focus rejected: %v", err)
	}
	if err := RexFocus("win-1", ""); err != nil {
		t.Fatalf("window-only focus rejected: %v", err)
	}
	if err := RexFocus("-bad", ""); err == nil {
		t.Fatal("leading-dash window id accepted")
	}
	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	log := string(data)
	if !strings.Contains(log, "focus block-1") || !strings.Contains(log, "focus win-1") {
		t.Fatalf("expected block-only and window-only focus calls:\n%s", log)
	}
	if strings.Contains(log, "focus -bad") {
		t.Fatalf("invalid window id reached rex:\n%s", log)
	}
}

func TestWave4RexCoalescerStaleTimerCannotFlushReplacementQueue(t *testing.T) {
	c := NewRexCoalescer()
	c.window = 20 * time.Millisecond
	var mu sync.Mutex
	sent := []string{}
	c.sendFn = func(blockID, line string) error {
		mu.Lock()
		sent = append(sent, line)
		mu.Unlock()
		return nil
	}
	post1 := &store.Post{Seq: 1, From: "impl-1", To: []string{"coordinator"}}
	post2 := &store.Post{Seq: 2, From: "impl-1", To: []string{"coordinator"}}

	c.EnqueuePost("block-1", "run-1", post1)
	c.mu.Lock()
	staleGen := c.queues["block-1"].gen
	c.mu.Unlock()
	if err := c.FlushAll(); err != nil {
		t.Fatalf("first FlushAll: %v", err)
	}
	mu.Lock()
	if len(sent) != 1 || !strings.Contains(sent[0], "#1 ") {
		mu.Unlock()
		t.Fatalf("first flush sent %q, want seq #1 only", sent)
	}
	mu.Unlock()

	// Replacement notices use a longer window. Even after the original short
	// window has elapsed, the replacement must remain pending; a stale timer
	// carrying the old generation must not flush it early.
	c.window = 300 * time.Millisecond
	c.EnqueuePost("block-1", "run-1", post2)
	time.Sleep(60 * time.Millisecond)
	if err := c.flushGen("block-1", staleGen); err != nil {
		t.Fatalf("stale generation flush returned error: %v", err)
	}
	mu.Lock()
	if len(sent) != 1 {
		mu.Unlock()
		t.Fatalf("replacement queue was flushed early by stale timer: %q", sent)
	}
	mu.Unlock()

	if err := c.FlushAll(); err != nil {
		t.Fatalf("second FlushAll: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(sent) != 2 || !strings.Contains(sent[1], "#2 ") || strings.Contains(sent[1], "#1-#2") {
		t.Fatalf("replacement flush sent %q, want seq #2 as its own generation", sent)
	}
}
