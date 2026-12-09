package router

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func envEntriesMap(env []string) map[string]string {
	out := map[string]string{}
	for _, entry := range env {
		if ix := strings.IndexByte(entry, '='); ix >= 0 {
			out[entry[:ix]] = entry[ix+1:]
		}
	}
	return out
}

func countEnvKeys(env []string, key string, insensitive bool) int {
	count := 0
	for _, entry := range env {
		k := envKey(entry)
		if (insensitive && strings.EqualFold(k, key)) || (!insensitive && k == key) {
			count++
		}
	}
	return count
}

func TestBuildWorkerEnvUnixPathInjectionAndDedup(t *testing.T) {
	swarm := "/opt/swarm/bin/swarmctl"
	base := []string{"HOME=/home/u", "PATH=/usr/bin:/bin"}
	env := BuildWorkerEnv(base, WorkerEnvOpts{SwarmctlPath: swarm, GOOS: "linux"})
	m := envEntriesMap(env)
	if m["SWARMCTL"] != swarm {
		t.Fatalf("SWARMCTL = %q", m["SWARMCTL"])
	}
	if m["PATH"] != "/opt/swarm/bin:/usr/bin:/bin" {
		t.Fatalf("PATH = %q", m["PATH"])
	}

	base = []string{"PATH=/opt/swarm/bin:/usr/bin"}
	m = envEntriesMap(BuildWorkerEnv(base, WorkerEnvOpts{SwarmctlPath: swarm, GOOS: "linux"}))
	if m["PATH"] != "/opt/swarm/bin:/usr/bin" {
		t.Fatalf("idempotent PATH = %q", m["PATH"])
	}

	base = []string{"PATH=/usr/bin:/opt/swarm/bin:/bin"}
	m = envEntriesMap(BuildWorkerEnv(base, WorkerEnvOpts{SwarmctlPath: swarm, GOOS: "linux"}))
	if m["PATH"] != "/opt/swarm/bin:/usr/bin:/bin" {
		t.Fatalf("deduplicated PATH = %q", m["PATH"])
	}

	m = envEntriesMap(BuildWorkerEnv([]string{"HOME=/home/u"}, WorkerEnvOpts{SwarmctlPath: swarm, GOOS: "linux"}))
	if m["PATH"] != "/opt/swarm/bin" {
		t.Fatalf("PATH absent case = %q", m["PATH"])
	}

	m = envEntriesMap(BuildWorkerEnv([]string{"PATH="}, WorkerEnvOpts{SwarmctlPath: swarm, GOOS: "linux"}))
	if m["PATH"] != "/opt/swarm/bin" {
		t.Fatalf("empty PATH case = %q", m["PATH"])
	}

	m = envEntriesMap(BuildWorkerEnv([]string{"PATH=/usr/bin::/bin:"}, WorkerEnvOpts{SwarmctlPath: swarm, GOOS: "linux"}))
	if m["PATH"] != "/opt/swarm/bin:/usr/bin:/bin" {
		t.Fatalf("empty PATH segments case = %q", m["PATH"])
	}
}

func TestBuildWorkerEnvWindowsPathKeyCollapse(t *testing.T) {
	swarm := `C:\tools\swarmctl.exe`
	base := []string{"Path=C:\\Windows;C:\\Windows\\System32", `PATH=D:\dup`, "HOME=C:\\Users\\u"}
	env := BuildWorkerEnv(base, WorkerEnvOpts{SwarmctlPath: swarm, GOOS: "windows"})
	if got := countEnvKeys(env, "path", true); got != 1 {
		t.Fatalf("windows PATH key count = %d, want 1; env=%v", got, env)
	}
	if got := countEnvKeys(env, "swarmctl", true); got != 1 {
		t.Fatalf("windows SWARMCTL key count = %d, want 1; env=%v", got, env)
	}
	var pathValue, pathKey string
	for _, entry := range env {
		if strings.EqualFold(envKey(entry), "path") {
			pathKey = envKey(entry)
			pathValue = strings.SplitN(entry, "=", 2)[1]
		}
	}
	if pathKey != "Path" {
		t.Fatalf("first PATH key name = %q, want Path", pathKey)
	}
	want := `C:\tools;C:\Windows;C:\Windows\System32;D:\dup`
	if pathValue != want {
		t.Fatalf("windows PATH = %q, want %q", pathValue, want)
	}
	m := envEntriesMap(env)
	if m["SWARMCTL"] != swarm {
		t.Fatalf("windows SWARMCTL = %q", m["SWARMCTL"])
	}
}

func TestBuildWorkerEnvScrubSecretsAndKeepList(t *testing.T) {
	secrets := []string{
		"OPENAI_API_KEY=one", "GITHUB_TOKEN=two", "AWS_SECRET_ACCESS_KEY=three", "DB_PASSWORD=four", "DB_PASSWD=five",
		"T3_ACP_MCP_AUTHORIZATION=six", "GOOGLE_APPLICATION_CREDENTIALS=seven", "SSH_PRIVATE_KEY=eight", "AWS_ACCESS_KEY_ID=nine",
	}
	preserve := []string{"HOME=/home/u", "PATH=/usr/bin", "SWARM_HOME=/swarm", "USER=u", "TERM=xterm"}
	base := append(append([]string{}, secrets...), preserve...)
	env := BuildWorkerEnv(base, WorkerEnvOpts{SwarmctlPath: "/opt/swarmctl", ScrubEnv: true, GOOS: "linux"})
	m := envEntriesMap(env)
	for _, entry := range secrets {
		key := strings.SplitN(entry, "=", 2)[0]
		if _, ok := m[key]; ok {
			t.Errorf("secret %s survived scrub", key)
		}
	}
	for _, entry := range preserve {
		key, val := strings.SplitN(entry, "=", 2)[0], strings.SplitN(entry, "=", 2)[1]
		if key == "PATH" {
			if !strings.Contains(m[key], val) {
				t.Errorf("PATH content missing after scrub: %q", m[key])
			}
			continue
		}
		if m[key] != val {
			t.Errorf("%s = %q, want %q", key, m[key], val)
		}
	}
	if m["SWARMCTL"] != "/opt/swarmctl" {
		t.Fatalf("SWARMCTL missing after scrub: %q", m["SWARMCTL"])
	}

	env = BuildWorkerEnv(base, WorkerEnvOpts{SwarmctlPath: "/opt/swarmctl", ScrubEnv: true, KeepEnv: []string{"OPENAI_API_KEY,GITHUB_TOKEN"}, GOOS: "linux"})
	m = envEntriesMap(env)
	if m["OPENAI_API_KEY"] != "one" || m["GITHUB_TOKEN"] != "two" {
		t.Fatalf("keep list values missing: %+v", m)
	}
	if _, ok := m["AWS_SECRET_ACCESS_KEY"]; ok {
		t.Fatal("unlisted secret survived with keep list")
	}

	winBase := []string{"OPENAI_API_KEY=one", "AWS_SECRET_ACCESS_KEY=two"}
	env = BuildWorkerEnv(winBase, WorkerEnvOpts{SwarmctlPath: `C:\tools\swarmctl.exe`, ScrubEnv: true, KeepEnv: []string{"openai_api_key"}, GOOS: "windows"})
	for _, entry := range env {
		if strings.HasPrefix(strings.ToUpper(entry), "OPENAI_API_KEY=") {
			return
		}
	}
	t.Fatalf("windows case-insensitive keep did not retain OPENAI_API_KEY: %v", env)
}

func TestBuildWorkerEnvDefaultPreservesEnv(t *testing.T) {
	base := []string{"OPENAI_API_KEY=one", "HOME=/home/u"}
	env := BuildWorkerEnv(base, WorkerEnvOpts{SwarmctlPath: "/opt/swarmctl", GOOS: "linux"})
	m := envEntriesMap(env)
	if m["OPENAI_API_KEY"] != "one" || m["HOME"] != "/home/u" {
		t.Fatalf("default scrubbed or lost env: %+v", m)
	}
}

func TestRexSpawnForwardsSwarmctlPathAndScrubFlags(t *testing.T) {
	logPath, _ := installMockRex(t)
	runDir, _ := newRouterRun(t)
	_, err := RexSpawn(RexSpawnOpts{RunDir: runDir, ID: "impl-1", RoleGroup: "implementer", Agent: "codex", ScrubEnv: true, KeepEnv: []string{"A", "B"}})
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	log := string(data)
	for _, want := range []string{"--env SWARMCTL=", "--env PATH=", "--scrub-env", "--keep-env A,B"} {
		if !strings.Contains(log, want) {
			t.Fatalf("rex log missing %q:\n%s", want, log)
		}
	}
}

func TestWorkerWrapScrubEnvInjectsSwarmctlAndKeepsAllowlist(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script fixture")
	}
	t.Setenv("TMUX", "")
	t.Setenv("TMUX_PANE", "")
	runDir, _ := newRouterRun(t)
	dir := t.TempDir()
	agent := writeExecutable(t, dir, "fake-agent", `
printf '%s' "${SWARMCTL-}" > "$WW_OUT_DIR/swarmctl"
printf '%s' "${PATH-}" > "$WW_OUT_DIR/path"
printf '%s' "${KEPT_TOKEN-}" > "$WW_OUT_DIR/kept"
printf '%s' "${DROPPED_API_KEY-}" > "$WW_OUT_DIR/dropped"
`)
	outDir := t.TempDir()
	t.Setenv("WW_OUT_DIR", outDir)
	t.Setenv("KEPT_TOKEN", "keep-me")
	t.Setenv("DROPPED_API_KEY", "drop-me")
	code := WorkerWrap(WorkerWrapOpts{RunDir: runDir, ID: "impl-1", Agent: agent, ScrubEnv: true, KeepEnv: []string{"KEPT_TOKEN"}})
	if code != 0 {
		t.Fatalf("WorkerWrap exit = %d", code)
	}
	read := func(name string) string {
		data, err := os.ReadFile(filepath.Join(outDir, name))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	swarmctl := read("swarmctl")
	if swarmctl == "" {
		t.Fatal("child did not receive SWARMCTL")
	}
	pathValue := read("path")
	wantPrefix := filepath.Dir(swarmctl) + string(os.PathListSeparator)
	if !strings.HasPrefix(pathValue, wantPrefix) {
		t.Fatalf("child PATH = %q, want prefix %q", pathValue, wantPrefix)
	}
	if got := read("kept"); got != "keep-me" {
		t.Fatalf("KEPT_TOKEN = %q", got)
	}
	if got := read("dropped"); got != "" {
		t.Fatalf("DROPPED_API_KEY leaked to child: %q", got)
	}
}

func TestPrependedPathEntryCaseSensitivity(t *testing.T) {
	swarm := "/opt/swarm/bin/swarmctl"
	// Unix: exact PATH key wins even when a differently-cased Path comes first.
	base := []string{"Path=/wrong", "PATH=/usr/bin"}
	entry := prependedPathEntry(base, swarm, "linux")
	if !strings.HasPrefix(entry, "PATH=") {
		t.Fatalf("unix prepended entry = %q, want PATH= key", entry)
	}
	if strings.Contains(entry, "/wrong") {
		t.Fatalf("unix merge included wrongly-cased Path value: %q", entry)
	}
	if !strings.HasPrefix(entry, "PATH=/opt/swarm/bin:/usr/bin") {
		t.Fatalf("unix entry = %q", entry)
	}

	// Windows: Path is matched case-insensitively.
	winSwarm := `C:\tools\swarmctl.exe`
	entry = prependedPathEntry([]string{`Path=C:\Windows`}, winSwarm, "windows")
	if entry == "" || !strings.Contains(strings.ToLower(entry), `c:\windows`) {
		t.Fatalf("windows entry = %q", entry)
	}
	if !strings.HasPrefix(strings.ToLower(entry), "path=") {
		t.Fatalf("windows entry key = %q", entry)
	}

	if got := prependedPathEntry(base, "", "linux"); got != "" {
		t.Fatalf("empty swarmctl path produced %q", got)
	}
}

func TestKeepEnvCaseSensitivityByPlatform(t *testing.T) {
	base := []string{"OPENAI_API_KEY=secret-one", "HOME=/home/u"}
	// Unix: --keep-env is case-sensitive; lowercase entry does not keep.
	env := BuildWorkerEnv(base, WorkerEnvOpts{SwarmctlPath: "/opt/swarmctl", ScrubEnv: true, KeepEnv: []string{"openai_api_key"}, GOOS: "linux"})
	if countEnvKeys(env, "OPENAI_API_KEY", false) != 0 {
		t.Fatal("unix lowercase keep-env unexpectedly retained secret")
	}
	env = BuildWorkerEnv(base, WorkerEnvOpts{SwarmctlPath: "/opt/swarmctl", ScrubEnv: true, KeepEnv: []string{"OPENAI_API_KEY"}, GOOS: "linux"})
	if countEnvKeys(env, "OPENAI_API_KEY", false) != 1 {
		t.Fatal("unix exact-case keep-env did not retain secret")
	}
	// Windows: --keep-env is case-insensitive.
	env = BuildWorkerEnv(base, WorkerEnvOpts{SwarmctlPath: `C:\tools\swarmctl.exe`, ScrubEnv: true, KeepEnv: []string{"openai_api_key"}, GOOS: "windows"})
	if countEnvKeys(env, "OPENAI_API_KEY", true) != 1 {
		t.Fatal("windows case-insensitive keep-env did not retain secret")
	}
}

func TestScrubEnvDoesNotScrubNonSecretNames(t *testing.T) {
	base := []string{
		"OPENAI_MAX_TOKENS=4096", "ANTHROPIC_MAX_TOKENS=4096", "LLM_TOKENS_LIMIT=8192",
		"MAX_TOKENS=1024", "TOKENIZER_MODEL=gpt", "BYPASS_CACHE=1", "SSH_AUTH_SOCK=/tmp/sock",
		"OPENAI_API_KEY=secret",
	}
	env := BuildWorkerEnv(base, WorkerEnvOpts{SwarmctlPath: "/opt/swarmctl", ScrubEnv: true, GOOS: "linux"})
	m := envEntriesMap(env)
	for _, entry := range base[:7] {
		key := strings.SplitN(entry, "=", 2)[0]
		if _, ok := m[key]; !ok {
			t.Errorf("non-secret %s wrongly scrubbed", key)
		}
	}
	if _, ok := m["OPENAI_API_KEY"]; ok {
		t.Error("secret OPENAI_API_KEY survived scrub")
	}
}

func TestWorkerWrapTagsTmuxPaneOwner(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell test fixture")
	}
	logPath := installMockTmux(t)
	runDir, plan := newRouterRun(t)
	dir := t.TempDir()
	agent := writeExecutable(t, dir, "fake-agent", `exit 0`)
	t.Setenv("TMUX", "/tmp/tmux-test-sock")
	t.Setenv("TMUX_PANE", "%5")
	code := WorkerWrap(WorkerWrapOpts{RunDir: runDir, ID: "impl-1", Agent: agent})
	if code != 0 {
		t.Fatalf("WorkerWrap exit = %d", code)
	}
	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	want := "set-option -p -t %5 @swarm_owner swarm:" + plan.RunID + ":impl-1"
	if !strings.Contains(string(data), want) {
		t.Fatalf("tmux log missing %q:\n%s", want, data)
	}
}

func TestWorkerWrapNoTmuxSkipsOwnerTagging(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell test fixture")
	}
	logPath := installMockTmux(t)
	runDir, _ := newRouterRun(t)
	dir := t.TempDir()
	agent := writeExecutable(t, dir, "fake-agent", `exit 0`)
	t.Setenv("TMUX", "")
	t.Setenv("TMUX_PANE", "")
	code := WorkerWrap(WorkerWrapOpts{RunDir: runDir, ID: "impl-1", Agent: agent})
	if code != 0 {
		t.Fatalf("WorkerWrap exit = %d", code)
	}
	data, err := os.ReadFile(logPath)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "set-option") {
		t.Fatalf("tmux set-option ran without TMUX env:\n%s", data)
	}
}
