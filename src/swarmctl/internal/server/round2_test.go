package server

import (
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"agent-swarm/swarmctl/internal/router"
	"agent-swarm/swarmctl/internal/store"
)

func init() {
	if os.Getenv("SWARMCTL_SERVER_HELPER_PROCESS") == "1" {
		select {}
	}
}

func TestRound2MatchSwarmctlServeTokensStrictRunBinding(t *testing.T) {
	good := []string{`/tmp/swarmctl`, "serve", "--run", "run-1"}
	if !matchSwarmctlServeTokens(good, "run-1") {
		t.Fatal("exact swarmctl serve --run match rejected")
	}
	for name, tc := range map[string]struct {
		tokens []string
		runID  string
	}{
		"empty run":           {good, ""},
		"missing run":         {[]string{"/tmp/swarmctl", "serve"}, "run-1"},
		"mismatched run":      {good, "run-2"},
		"wrong executable":    {[]string{"/tmp/not-swarm", "serve", "--run", "run-1"}, "run-1"},
		"missing serve":       {[]string{"/tmp/swarmctl", "post", "--run", "run-1"}, "run-1"},
		"run flag no value":   {[]string{"/tmp/swarmctl", "serve", "--run"}, "run-1"},
		"windows executable":  {[]string{`C:\\tools\\swarmctl.exe`, "serve", "--run=run-1"}, "run-2"},
		"empty tokenization":  {nil, "run-1"},
		"quoted mismatch":     {[]string{"/tmp/swarmctl", "serve", "--run", "run-1 extra"}, "run-1"},
		"dash run wrong":      {[]string{"/tmp/swarmctl", "serve", "--run=run-2"}, "run-1"},
		"dash run exact":      {[]string{"/tmp/swarmctl", "serve", "--run=run-2"}, "run-1"},
		"exact then mismatch": {[]string{"/tmp/swarmctl", "serve", "--run", "run-1", "--run", "run-2"}, "run-1"},
		"mismatch then exact": {[]string{"/tmp/swarmctl", "serve", "--run", "run-2", "--run", "run-1"}, "run-1"},
		"no swarmctl in path": {[]string{"/tmp/ctl", "serve", "--run", "run-1"}, "run-1"},
	} {
		if matchSwarmctlServeTokens(tc.tokens, tc.runID) {
			t.Errorf("%s unexpectedly matched", name)
		}
	}
	if !matchSwarmctlServeTokens([]string{`C:\\tools\\swarmctl.exe`, "serve", "--run=run-1"}, "run-1") {
		t.Error("windows --run= exact form rejected")
	}
	if got := splitCmdlineTokens(`C:\swarmctl.exe serve --run "run 1" --x 'a b'`); len(got) != 6 || got[3] != "run 1" || got[5] != "a b" {
		t.Fatalf("splitCmdlineTokens = %#v", got)
	}
}

func TestRound2VerifySwarmctlProcessIdentityBinding(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("helper process assertion is POSIX-specific")
	}
	if VerifySwarmctlProcess(12345, "", "") {
		t.Fatal("empty run id accepted")
	}
	if VerifySwarmctlProcess(os.Getpid(), "run-1", "") {
		t.Fatal("self pid accepted")
	}

	src, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	helper := filepath.Join(t.TempDir(), "swarmctl")
	if err := os.WriteFile(helper, data, 0o755); err != nil {
		t.Fatal(err)
	}
	runID := "run-identity-1"
	cmd := exec.Command(helper, "serve", "--run", runID)
	cmd.Env = append(os.Environ(), "SWARMCTL_SERVER_HELPER_PROCESS=1")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	pid := cmd.Process.Pid
	deadline := time.Now().Add(3 * time.Second)
	var start string
	for time.Now().Before(deadline) {
		start = ProcessStartIdentity(pid)
		if start != "" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if start == "" {
		t.Fatal("process start identity unavailable")
	}
	if !VerifySwarmctlProcess(pid, runID, start) {
		t.Fatalf("exact swarmctl serve process rejected (pid %d start %q)", pid, start)
	}
	if VerifySwarmctlProcess(pid, "other-run", start) {
		t.Fatal("mismatched run id accepted")
	}
	if VerifySwarmctlProcess(pid, runID, "mismatched-start") {
		t.Fatal("mismatched process start identity accepted")
	}
}

func TestRound2EnsureDaemonNeverDeletesServerJSONWhileServerLockHeld(t *testing.T) {
	t.Setenv("SWARM_HOME", t.TempDir())
	runDir, plan, err := store.InitRun(store.InitOptions{ProjectDir: t.TempDir(), Title: "daemon lock", Runtime: "standalone", T3Mode: "wave"})
	if err != nil {
		t.Fatal(err)
	}
	info := &store.ServerInfo{PID: 424242, RunID: plan.RunID, Host: "127.0.0.1", Port: 1, Token: strings.Repeat("a", 64), Runtime: "standalone", StartedAt: store.NowUTC()}
	if err := store.SaveServerInfo(runDir, info); err != nil {
		t.Fatal(err)
	}
	serverJSON, err := os.ReadFile(filepath.Join(runDir, "server.json"))
	if err != nil {
		t.Fatal(err)
	}
	lock, err := store.TryLockFile(filepath.Join(runDir, "server.lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.UnlockAndClose(lock)

	started := time.Now()
	_, err = EnsureDaemon(DaemonOpts{RunDir: runDir, RunID: plan.RunID, Runtime: "standalone", IdleTimeout: time.Hour})
	if err == nil || !strings.Contains(err.Error(), "server.lock") {
		t.Fatalf("EnsureDaemon error = %v, want server.lock holder error", err)
	}
	if time.Since(started) > 5*time.Second {
		t.Fatalf("server.lock polling did not bounded-wait: %s", time.Since(started))
	}
	after, readErr := os.ReadFile(filepath.Join(runDir, "server.json"))
	if readErr != nil {
		t.Fatalf("server.json was deleted while server.lock held: %v", readErr)
	}
	if string(after) != string(serverJSON) {
		t.Fatal("server.json changed while server.lock held")
	}
}

func TestRound2CheckDaemonCompatRejectsCoordAndIdleMismatch(t *testing.T) {
	si := &store.ServerInfo{Port: 43123, Runtime: "t3", CoordThreadID: "thread-a", IdleTimeoutSec: 3600}
	if err := checkDaemonCompat(si, DaemonOpts{Runtime: "t3", CoordThreadID: "thread-b", IdleTimeout: time.Hour}); err == nil || !strings.Contains(err.Error(), "coord_thread_id") {
		t.Fatalf("coord mismatch accepted: %v", err)
	}
	if err := checkDaemonCompat(si, DaemonOpts{Runtime: "t3", CoordThreadID: "thread-a", IdleTimeout: 30 * time.Minute}); err == nil || !strings.Contains(err.Error(), "idle_timeout") {
		t.Fatalf("idle mismatch accepted: %v", err)
	}
	if got := idleTimeoutSec(0); got != 7200 {
		t.Fatalf("idleTimeoutSec default = %d, want 7200", got)
	}
	if got := idleTimeoutSec(100 * time.Millisecond); got != 1 {
		t.Fatalf("idleTimeoutSec subsecond = %d, want 1", got)
	}
}

func TestRound2InternalDeliverSequenceOnlyHandlesLargePost(t *testing.T) {
	srv, runDir := newTestServer(t, "standalone")
	post, err := store.AppendPost(runDir, store.PostInput{From: "coordinator", To: []string{"all"}, Tag: "note", Body: strings.Repeat("x", 1536*1024)})
	if err != nil {
		t.Fatal(err)
	}
	body := `{"seq":` + jsonNumber(post.Seq) + `}`
	rec := doRequest(srv, http.MethodPost, "/api/internal/deliver", srv.Token(), "127.0.0.1:43123", "", body)
	if rec.Code != 200 {
		t.Fatalf("large seq delivery status = %d: %.300s", rec.Code, rec.Body.String())
	}
	var res router.DeliveryResult
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if res.Mode != "board_only" || !res.OK {
		t.Fatalf("large seq delivery result = %+v", res)
	}
	for _, bad := range []string{`{}`, `{"seq":0}`, `{"seq":-1}`, `not-json`} {
		rec := doRequest(srv, http.MethodPost, "/api/internal/deliver", srv.Token(), "127.0.0.1:43123", "", bad)
		if rec.Code != 400 {
			t.Fatalf("bad internal deliver body %q status = %d, want 400", bad, rec.Code)
		}
	}
	rec = doRequest(srv, http.MethodPost, "/api/internal/deliver", srv.Token(), "127.0.0.1:43123", "", `{"seq":99999}`)
	if rec.Code != 404 {
		t.Fatalf("missing seq status = %d, want 404", rec.Code)
	}
}

func jsonNumber(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}

func TestRound2StrictOriginAndHostEffectivePortMatrix(t *testing.T) {
	srv, _ := newTestServer(t, "standalone") // helper pins s.port to 43123
	for _, tc := range []struct {
		name   string
		host   string
		origin string
		want   int
	}{
		{"portless host no origin", "127.0.0.1", "", 403},
		{"portless host portless origin", "127.0.0.1", "http://127.0.0.1", 403},
		{"portless host explicit origin", "127.0.0.1", "http://127.0.0.1:43123", 403},
		{"explicit exact", "127.0.0.1:43123", "http://127.0.0.1:43123", 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := doRequest(srv, http.MethodGet, "/api/state", srv.Token(), tc.host, tc.origin, "")
			if rec.Code != tc.want {
				t.Fatalf("status = %d, want %d: %s", rec.Code, tc.want, rec.Body.String())
			}
		})
	}

	srv.port = 80
	rec := doRequest(srv, http.MethodGet, "/api/state", srv.Token(), "127.0.0.1", "http://127.0.0.1", "")
	if rec.Code != 200 {
		t.Fatalf("portless default port 80 status = %d, want 200: %s", rec.Code, rec.Body.String())
	}

	srv.port = 0
	rec = doRequest(srv, http.MethodGet, "/api/state", srv.Token(), "127.0.0.1", "http://127.0.0.1:43123", "")
	if rec.Code != 403 {
		t.Fatalf("mismatched effective origin port with unspecified server port = %d, want 403", rec.Code)
	}
}
