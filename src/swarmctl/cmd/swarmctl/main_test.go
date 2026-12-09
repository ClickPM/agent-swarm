package main

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"agent-swarm/swarmctl/internal/server"
	"agent-swarm/swarmctl/internal/store"
)

func TestCLIHelperProcess(t *testing.T) {
	if os.Getenv("SWARMCTL_HELPER_PROCESS") != "1" {
		return
	}
	separator := -1
	for i, arg := range os.Args {
		if arg == "--" {
			separator = i
			break
		}
	}
	if separator < 0 || separator+1 >= len(os.Args) {
		fmt.Fprintln(os.Stderr, "helper process missing command arguments")
		os.Exit(99)
	}
	os.Args = append([]string{"swarmctl"}, os.Args[separator+1:]...)
	main()
	os.Exit(0)
}

type cliResult struct {
	stdout string
	stderr string
	code   int
}

func isolatedCLIEnv(home, mockDir string) []string {
	env := []string{}
	dropExact := func(key string, names ...string) bool {
		for _, n := range names {
			if strings.EqualFold(key, n) {
				return true
			}
		}
		return false
	}
	for _, item := range os.Environ() {
		key := strings.SplitN(item, "=", 2)[0]
		upper := strings.ToUpper(key)
		if strings.HasPrefix(upper, "T3") || strings.HasPrefix(upper, "REX") || strings.HasPrefix(upper, "TMUX") {
			continue
		}
		if dropExact(key, "SWARM_HOME", "SWARMCTL_HELPER_PROCESS", "SWARM_T3_CLI", "HOME", "USERPROFILE", "PATH") {
			continue
		}
		env = append(env, item)
	}
	// Strip host PATH dirs containing a real t3/rex binary so resolution never
	// bypasses the mock dir — unless the dir also provides git (system dirs).
	hostPath := ""
	for _, item := range os.Environ() {
		if strings.EqualFold(strings.SplitN(item, "=", 2)[0], "PATH") {
			hostPath = strings.SplitN(item, "=", 2)[1]
			break
		}
	}
	runtimeBinaries := []string{"t3", "t3.exe", "t3.cmd", "t3.bat", "rex", "rex.exe", "rex.cmd"}
	kept := []string{}
	for _, dir := range filepath.SplitList(hostPath) {
		if dir == "" {
			continue
		}
		hasRuntime := false
		for _, name := range runtimeBinaries {
			if st, err := os.Stat(filepath.Join(dir, name)); err == nil && !st.IsDir() {
				hasRuntime = true
				break
			}
		}
		if hasRuntime {
			hasGit := false
			for _, name := range []string{"git", "git.exe"} {
				if st, err := os.Stat(filepath.Join(dir, name)); err == nil && !st.IsDir() {
					hasGit = true
					break
				}
			}
			if !hasGit {
				continue
			}
		}
		kept = append(kept, dir)
	}
	path := strings.Join(kept, string(os.PathListSeparator))
	if mockDir != "" {
		path = mockDir + string(os.PathListSeparator) + path
	}
	// host home isolation: the child must never discover a real ~/.local/bin/t3
	isolatedHome := filepath.Join(home, "home")
	_ = os.MkdirAll(isolatedHome, 0o755)
	return append(env,
		"SWARM_HOME="+home, "SWARMCTL_HELPER_PROCESS=1", "PATH="+path,
		"HOME="+isolatedHome, "USERPROFILE="+isolatedHome,
	)
}

func runCLI(t *testing.T, home, mockDir, dir string, args ...string) cliResult {
	t.Helper()
	cmdArgs := append([]string{"-test.run=^TestCLIHelperProcess$", "--"}, args...)
	cmd := exec.Command(os.Args[0], cmdArgs...)
	cmd.Dir = dir
	cmd.Env = isolatedCLIEnv(home, mockDir)
	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	result := cliResult{stdout: stdout.String(), stderr: stderr.String()}
	if err == nil {
		result.code = 0
		return result
	}
	if exitErr, ok := err.(*exec.ExitError); ok {
		result.code = exitErr.ExitCode()
		return result
	}
	t.Fatalf("run swarmctl %v: %v", args, err)
	return result
}

func mustJSON(t *testing.T, result cliResult, v any) {
	t.Helper()
	if result.code != 0 {
		t.Fatalf("command exited %d; stdout=%s stderr=%s", result.code, result.stdout, result.stderr)
	}
	if err := json.Unmarshal([]byte(result.stdout), v); err != nil {
		t.Fatalf("decode JSON: %v\nstdout: %s\nstderr: %s", err, result.stdout, result.stderr)
	}
}

func installForbiddenRuntimeMocks(t *testing.T) (dir, marker string) {
	t.Helper()
	dir = t.TempDir()
	marker = filepath.Join(dir, "invoked")
	names := []string{"rex", "tmux", "acp-mcp-call", "t3"}
	if runtime.GOOS == "windows" {
		for _, name := range names {
			body := fmt.Sprintf("@echo off\r\necho invoked>>\"%s\"\r\nexit /b 99\r\n", marker)
			if err := os.WriteFile(filepath.Join(dir, name+".cmd"), []byte(body), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		return dir, marker
	}
	body := fmt.Sprintf("#!/bin/sh\nprintf 'invoked\\n' >> %q\nexit 99\n", marker)
	for _, name := range names {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return dir, marker
}

func TestParseFlagsInterspersedAndHelpBoundary(t *testing.T) {
	pos, flags, err := parseFlagsInterspersed(
		[]string{"message", "--json", "--tag=note", "--", "--help", "--tail"},
		map[string]bool{"tag": true, "tail": true},
	)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(pos, []string{"message", "--help", "--tail"}) {
		t.Fatalf("positional args = %q", pos)
	}
	if flags["json"] != "true" || flags["tag"] != "note" {
		t.Fatalf("flags = %+v", flags)
	}
	if _, _, err := parseFlagsInterspersed([]string{"--tag"}, map[string]bool{"tag": true}); err == nil {
		t.Fatal("missing flag value was accepted")
	}
	if helpRequested([]string{"--json", "--", "--help"}) {
		t.Fatal("--help after -- was treated as a CLI help flag")
	}
	if !boolFlag(map[string]string{"json": "true"}, "json") || boolFlag(map[string]string{"json": "false"}, "json") {
		t.Fatal("boolFlag parsed boolean values incorrectly")
	}
}

func TestCLIEndToEndBoardCommands(t *testing.T) {
	home := t.TempDir()
	mockDir, marker := installForbiddenRuntimeMocks(t)
	project := t.TempDir()

	init := runCLI(t, home, mockDir, project, "init", "--project", project, "--title", "CLI Test Swarm", "--runtime", "standalone", "--json")
	var initResp struct {
		RunID   string `json:"run_id"`
		RunDir  string `json:"run_dir"`
		Runtime string `json:"runtime"`
	}
	mustJSON(t, init, &initResp)
	if initResp.RunID == "" || initResp.Runtime != "standalone" {
		t.Fatalf("init response = %+v", initResp)
	}
	runID := initResp.RunID

	latestPlan := runCLI(t, home, mockDir, project, "plan", "get", "--json")
	var latestPlanResp struct {
		RunID string `json:"run_id"`
	}
	mustJSON(t, latestPlan, &latestPlanResp)
	if latestPlanResp.RunID != runID {
		t.Fatalf("latest-run resolution = %q, want %q", latestPlanResp.RunID, runID)
	}

	planSet := runCLI(t, home, mockDir, project, "plan", "set", "--run", runID, "--title", "CLI Test Swarm Updated", "--line", "updated line", "--json")
	var plan struct {
		Goal struct {
			Title string `json:"title"`
			Line  string `json:"line"`
		} `json:"goal"`
	}
	mustJSON(t, planSet, &plan)
	if plan.Goal.Title != "CLI Test Swarm Updated" || plan.Goal.Line != "updated line" {
		t.Fatalf("plan = %+v", plan)
	}

	rosterAdd := runCLI(t, home, mockDir, project, "roster", "add", "--run", runID, "--id", "@impl-1", "--role-group", "implementer", "--agent", "codex", "--model", "test-model", "--json")
	var member struct {
		ID            string `json:"id"`
		RoleGroup     string `json:"role_group"`
		InstanceIndex int    `json:"instance_index"`
	}
	mustJSON(t, rosterAdd, &member)
	if member.ID != "impl-1" || member.RoleGroup != "implementer" || member.InstanceIndex != 1 {
		t.Fatalf("member = %+v", member)
	}
	rosterUpdate := runCLI(t, home, mockDir, project, "roster", "update", "--run", runID, "--id", "@impl-1", "--status", "working", "--note", "in progress", "--round", "2", "--json")
	var updateResp struct {
		OK bool   `json:"ok"`
		ID string `json:"id"`
	}
	mustJSON(t, rosterUpdate, &updateResp)
	if !updateResp.OK || updateResp.ID != "impl-1" {
		t.Fatalf("roster update = %+v", updateResp)
	}
	rosterList := runCLI(t, home, mockDir, project, "roster", "list", "--run", runID, "--role-group", "implementer", "--json")
	var roster struct {
		Members []struct {
			ID     string `json:"id"`
			Status string `json:"status"`
			Round  int    `json:"round"`
			Note   string `json:"note"`
		} `json:"members"`
	}
	mustJSON(t, rosterList, &roster)
	if len(roster.Members) != 1 || roster.Members[0].Status != "working" || roster.Members[0].Round != 2 || roster.Members[0].Note != "in progress" {
		t.Fatalf("roster = %+v", roster)
	}

	post := runCLI(t, home, mockDir, project, "post", "--run", runID, "--from", "coordinator", "--to", "all", "--tag", "note", "--json", "--", "--help")
	var postResp struct {
		Seq  int64 `json:"seq"`
		Post struct {
			Seq  int64  `json:"seq"`
			Body string `json:"body"`
			Tag  string `json:"tag"`
		} `json:"post"`
	}
	mustJSON(t, post, &postResp)
	if postResp.Seq != postResp.Post.Seq || postResp.Post.Seq != 2 || postResp.Post.Body != "--help" || postResp.Post.Tag != "note" {
		t.Fatalf("post = %+v", postResp)
	}

	broadcast := runCLI(t, home, mockDir, project, "broadcast", "--run", runID, "--from", "coordinator", "--to", "all", "--no-deliver", "--json", "Pinned CLI broadcast")
	var broadcastResp struct {
		Seq  int64 `json:"seq"`
		Post struct {
			Seq  int64  `json:"seq"`
			Tag  string `json:"tag"`
			Meta struct {
				Sticky bool `json:"sticky"`
			} `json:"meta"`
		} `json:"post"`
	}
	mustJSON(t, broadcast, &broadcastResp)
	if broadcastResp.Seq != broadcastResp.Post.Seq || broadcastResp.Post.Seq != 3 || broadcastResp.Post.Tag != "broadcast" || !broadcastResp.Post.Meta.Sticky {
		t.Fatalf("broadcast = %+v", broadcastResp)
	}

	read := runCLI(t, home, mockDir, project, "read", "--run", runID, "--tail", "3", "--json")
	var posts []struct {
		Seq  int64  `json:"seq"`
		Body string `json:"body"`
	}
	mustJSON(t, read, &posts)
	if len(posts) != 3 || posts[2].Body != "Pinned CLI broadcast" {
		t.Fatalf("read = %+v", posts)
	}

	digest := runCLI(t, home, mockDir, project, "digest", "--run", runID, "--for", "@impl-1", "--since", "0", "--max-chars", "6000", "--json")
	var digestResp struct {
		Text       string `json:"text"`
		Broadcasts []struct {
			Tag string `json:"tag"`
		} `json:"broadcasts"`
	}
	mustJSON(t, digest, &digestResp)
	if len(digestResp.Broadcasts) != 1 || digestResp.Broadcasts[0].Tag != "broadcast" {
		t.Fatalf("digest broadcasts = %+v", digestResp.Broadcasts)
	}
	broadcastAt := strings.Index(digestResp.Text, "[broadcast]")
	helpAt := strings.Index(digestResp.Text, "--help")
	if broadcastAt < 0 || helpAt < 0 || broadcastAt > helpAt {
		t.Fatalf("digest did not pin broadcast first:\n%s", digestResp.Text)
	}

	stop := runCLI(t, home, mockDir, project, "stop", "--run", runID, "--json")
	var stopResp struct {
		OK     bool   `json:"ok"`
		Status string `json:"status"`
	}
	mustJSON(t, stop, &stopResp)
	if !stopResp.OK || stopResp.Status != "completed" {
		t.Fatalf("stop = %+v", stopResp)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("standalone flow invoked a forbidden live runtime mock: %v", err)
	}
}

func TestCLIWorktreeStrictLandingCheck(t *testing.T) {
	home := t.TempDir()
	mockDir, _ := installForbiddenRuntimeMocks(t)
	project := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = project
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q")
	git("config", "user.name", "CLI Test")
	git("config", "user.email", "cli-test@example.invalid")
	if err := os.WriteFile(filepath.Join(project, "tracked.txt"), []byte("initial\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", "tracked.txt")
	git("commit", "-q", "-m", "initial")

	init := runCLI(t, home, mockDir, project, "init", "--project", project, "--title", "CLI Worktree", "--runtime", "standalone", "--json")
	var initResp struct {
		RunID string `json:"run_id"`
	}
	mustJSON(t, init, &initResp)
	runID := initResp.RunID

	create := runCLI(t, home, mockDir, project, "worktree", "create", "--run", runID, "--member", "@impl-1", "--json")
	var created struct {
		WorktreePath string `json:"worktree_path"`
		Branch       string `json:"branch"`
	}
	mustJSON(t, create, &created)
	if created.WorktreePath == "" || created.Branch == "" {
		t.Fatalf("create = %+v", created)
	}
	if err := os.WriteFile(filepath.Join(created.WorktreePath, "tracked.txt"), []byte("dirty\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	dirty := runCLI(t, home, mockDir, project, "worktree", "landing-check", "--run", runID, "--member", "@impl-1", "--strict", "--json")
	if dirty.code != 1 {
		t.Fatalf("dirty strict landing-check code = %d, want 1; stdout=%s stderr=%s", dirty.code, dirty.stdout, dirty.stderr)
	}
	var dirtyReport struct {
		Clean bool `json:"clean"`
	}
	if err := json.Unmarshal([]byte(dirty.stdout), &dirtyReport); err != nil {
		t.Fatalf("decode dirty report: %v\n%s", err, dirty.stdout)
	}
	if dirtyReport.Clean {
		t.Fatal("dirty report claimed clean")
	}

	cmd := exec.Command("git", "add", "tracked.txt")
	cmd.Dir = created.WorktreePath
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git add: %v\n%s", err, out)
	}
	cmd = exec.Command("git", "commit", "-q", "-m", "worker change")
	cmd.Dir = created.WorktreePath
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git commit: %v\n%s", err, out)
	}
	clean := runCLI(t, home, mockDir, project, "worktree", "landing-check", "--run", runID, "--member", "@impl-1", "--strict", "--json")
	var cleanReport struct {
		Clean bool `json:"clean"`
	}
	mustJSON(t, clean, &cleanReport)
	if !cleanReport.Clean {
		t.Fatalf("clean report = %+v", cleanReport)
	}
	remove := runCLI(t, home, mockDir, project, "worktree", "remove", "--run", runID, "--member", "@impl-1", "--json")
	mustJSON(t, remove, &struct {
		OK bool `json:"ok"`
	}{})
}

func TestCLIHelpVersionAndErrors(t *testing.T) {
	home := t.TempDir()
	mockDir, _ := installForbiddenRuntimeMocks(t)
	project := t.TempDir()

	version := runCLI(t, home, mockDir, project, "version")
	if version.code != 0 || !strings.Contains(version.stdout, "swarmctl ") {
		t.Fatalf("version = %+v", version)
	}
	help := runCLI(t, home, mockDir, project, "post", "--help")
	if help.code != 0 || !strings.Contains(help.stdout, "swarmctl post") {
		t.Fatalf("post help = %+v", help)
	}
	readHelp := runCLI(t, home, mockDir, project, "read", "--help")
	if readHelp.code != 0 || !strings.Contains(readHelp.stdout, "seq > N") {
		t.Fatalf("read help missing exclusive seq semantics: %+v", readHelp)
	}
	digestHelp := runCLI(t, home, mockDir, project, "digest", "--help")
	if digestHelp.code != 0 || !strings.Contains(digestHelp.stdout, "seq > N") {
		t.Fatalf("digest help missing exclusive seq semantics: %+v", digestHelp)
	}
	envJSON := runCLI(t, home, mockDir, project, "env", "--json")
	var envInfo struct {
		SwarmctlPath string `json:"swarmctl_path"`
		T3           struct {
			PushChannel string `json:"push_channel"`
		} `json:"t3"`
	}
	mustJSON(t, envJSON, &envInfo)
	if envInfo.SwarmctlPath == "" || envInfo.T3.PushChannel == "" {
		t.Fatalf("env --json missing swarmctl_path/push_channel: %+v", envInfo)
	}
	unknown := runCLI(t, home, mockDir, project, "does-not-exist")
	if unknown.code != 2 {
		t.Fatalf("unknown command code = %d, want 2", unknown.code)
	}
	invalidEnv := runCLI(t, home, mockDir, project, "env", "--runtime", "invalid", "--json")
	if invalidEnv.code != 1 {
		t.Fatalf("invalid runtime code = %d, want 1", invalidEnv.code)
	}
}

func TestCLIStopDoesNotKillUnrelatedReusedPID(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("test uses a POSIX sleep helper process")
	}
	home := t.TempDir()
	mockDir, _ := installForbiddenRuntimeMocks(t)
	project := t.TempDir()

	init := runCLI(t, home, mockDir, project, "init", "--project", project, "--title", "PID Reuse Stop", "--runtime", "standalone", "--json")
	var initResp struct {
		RunID  string `json:"run_id"`
		RunDir string `json:"run_dir"`
	}
	mustJSON(t, init, &initResp)

	sleepCmd := exec.Command("sleep", "30")
	if err := sleepCmd.Start(); err != nil {
		t.Fatalf("start sleep helper: %v", err)
	}
	sleepPID := sleepCmd.Process.Pid
	t.Cleanup(func() {
		_ = sleepCmd.Process.Kill()
		_ = sleepCmd.Wait()
	})

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closedPort := ln.Addr().(*net.TCPAddr).Port
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveServerInfo(initResp.RunDir, &store.ServerInfo{
		PID: sleepPID, RunID: initResp.RunID, Host: "127.0.0.1", Port: closedPort,
		Token: strings.Repeat("a", 64), URL: fmt.Sprintf("http://127.0.0.1:%d/?run=%s&token=%s", closedPort, initResp.RunID, strings.Repeat("a", 64)),
		Runtime: "standalone", StartedAt: store.NowUTC(),
	}); err != nil {
		t.Fatal(err)
	}

	stop := runCLI(t, home, mockDir, project, "stop", "--run", initResp.RunID, "--json")
	var stopResp struct {
		OK            bool   `json:"ok"`
		ServerStopped bool   `json:"server_stopped"`
		Status        string `json:"status"`
	}
	mustJSON(t, stop, &stopResp)
	if !stopResp.OK || stopResp.ServerStopped || stopResp.Status != "completed" {
		t.Fatalf("stop response = %+v, want ok with server_stopped=false and completed status", stopResp)
	}
	if !server.PidAlive(sleepPID) {
		t.Fatalf("unrelated sleep process pid %d was killed by stop", sleepPID)
	}
	if server.VerifySwarmctlProcess(sleepPID, initResp.RunID, "") {
		t.Fatalf("sleep process unexpectedly verified as swarmctl serve")
	}
}

func runCLIEnv(t *testing.T, home, mockDir, dir string, extraEnv []string, args ...string) cliResult {
	t.Helper()
	cmdArgs := append([]string{"-test.run=^TestCLIHelperProcess$", "--"}, args...)
	cmd := exec.Command(os.Args[0], cmdArgs...)
	cmd.Dir = dir
	cmd.Env = append(isolatedCLIEnv(home, mockDir), extraEnv...)
	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	result := cliResult{stdout: stdout.String(), stderr: stderr.String()}
	if err == nil {
		result.code = 0
		return result
	}
	if exitErr, ok := err.(*exec.ExitError); ok {
		result.code = exitErr.ExitCode()
		return result
	}
	t.Fatalf("run swarmctl %v: %v", args, err)
	return result
}

func TestCLIDirectT3PushUsesEnvThreadFallback(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell test fixture")
	}
	home := t.TempDir()
	project := t.TempDir()
	mockDir := t.TempDir()
	mockT3 := `#!/bin/sh
cat > /dev/null
printf '%s' '{"ok":true}'
`
	if err := os.WriteFile(filepath.Join(mockDir, "t3"), []byte(mockT3), 0o755); err != nil {
		t.Fatal(err)
	}

	// init WITHOUT T3CODE_THREAD_ID so plan.CoordThreadID stays empty and the
	// env-fallback path is genuinely exercised at post time.
	init := runCLI(t, home, mockDir, project, "init", "--project", project, "--title", "T3 CLI Test", "--runtime", "t3", "--json")
	var initResp struct {
		RunID  string `json:"run_id"`
		RunDir string `json:"run_dir"`
	}
	mustJSON(t, init, &initResp)

	planPath := filepath.Join(initResp.RunDir, "plan.json")
	readPlanCoord := func() string {
		t.Helper()
		data, err := os.ReadFile(planPath)
		if err != nil {
			t.Fatal(err)
		}
		var plan struct {
			CoordThreadID string `json:"coord_thread_id"`
		}
		if err := json.Unmarshal(data, &plan); err != nil {
			t.Fatal(err)
		}
		return plan.CoordThreadID
	}
	if got := readPlanCoord(); got != "" {
		t.Fatalf("plan.CoordThreadID = %q, want empty after envless init", got)
	}
	writePlanCoord := func(coord string) {
		t.Helper()
		data, err := os.ReadFile(planPath)
		if err != nil {
			t.Fatal(err)
		}
		var plan map[string]any
		if err := json.Unmarshal(data, &plan); err != nil {
			t.Fatal(err)
		}
		plan["coord_thread_id"] = coord
		out, err := json.Marshal(plan)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(planPath, append(out, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	broadcast := func() cliResult {
		t.Helper()
		return runCLIEnv(t, home, mockDir, project, []string{"T3CODE_THREAD_ID=thread-env-1"},
			"broadcast", "--run", initResp.RunID, "--json", "direction from human")
	}
	parseDelivery := func(res cliResult) (mode, status string, targets []string) {
		t.Helper()
		if res.code != 0 {
			t.Fatalf("broadcast exited %d: %s %s", res.code, res.stdout, res.stderr)
		}
		var resp struct {
			Delivery struct {
				Mode    string   `json:"mode"`
				Status  string   `json:"status"`
				Targets []string `json:"targets"`
			} `json:"delivery"`
		}
		mustJSON(t, res, &resp)
		return resp.Delivery.Mode, resp.Delivery.Status, resp.Delivery.Targets
	}

	t.Run("env fallback when plan coord empty", func(t *testing.T) {
		writePlanCoord("")
		mode, status, targets := parseDelivery(broadcast())
		if mode != "t3_push" {
			t.Fatalf("delivery mode = %q, want t3_push", mode)
		}
		if status != "delivered" {
			t.Fatalf("delivery status = %q, want delivered", status)
		}
		if len(targets) != 1 || targets[0] != "thread-env-1" {
			t.Fatalf("delivery targets = %v, want [thread-env-1]", targets)
		}
	})

	t.Run("plan coord overrides env", func(t *testing.T) {
		writePlanCoord("thread-plan-1")
		mode, status, targets := parseDelivery(broadcast())
		if mode != "t3_push" || status != "delivered" {
			t.Fatalf("delivery = %q/%q, want t3_push/delivered", mode, status)
		}
		if len(targets) != 1 || targets[0] != "thread-plan-1" {
			t.Fatalf("delivery targets = %v, want [thread-plan-1]", targets)
		}
	})

	t.Run("invalid plan coord does not fall back to env", func(t *testing.T) {
		writePlanCoord("-bad-flag")
		mode, _, targets := parseDelivery(broadcast())
		if mode != "board_only" {
			t.Fatalf("delivery mode = %q, want board_only (no env fallback for invalid plan coord)", mode)
		}
		if len(targets) != 0 {
			t.Fatalf("targets = %v, want none", targets)
		}
	})
}

func TestCLIPostRejectsInvalidToTargets(t *testing.T) {
	home := t.TempDir()
	mockDir, _ := installForbiddenRuntimeMocks(t)
	project := t.TempDir()

	init := runCLI(t, home, mockDir, project, "init", "--project", project, "--title", "CLI To Test", "--runtime", "standalone", "--json")
	var initResp struct {
		RunID string `json:"run_id"`
	}
	mustJSON(t, init, &initResp)

	for _, bad := range []string{"@", "@@coordinator", "impl-1,", "   "} {
		res := runCLI(t, home, mockDir, project, "post", "--run", initResp.RunID, "--to", bad, "--json", "hello")
		if res.code == 0 {
			t.Fatalf("post --to %q exited zero; stdout=%s", bad, res.stdout)
		}
	}
	// valid target still works and proves the run is functional
	res := runCLI(t, home, mockDir, project, "post", "--run", initResp.RunID, "--to", "@coordinator", "--json", "hello")
	if res.code != 0 {
		t.Fatalf("valid post failed: %d %s %s", res.code, res.stdout, res.stderr)
	}
}
