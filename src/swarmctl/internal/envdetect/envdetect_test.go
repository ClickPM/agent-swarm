package envdetect

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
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

func clearRuntimeEnv(t *testing.T) {
	t.Helper()
	hideT3CLI(t)
	for _, key := range []string{
		"T3CODE_THREAD_ID", "T3_ACP_MCP_NODE", "T3_ACP_MCP_CALL", "T3_ACP_MCP_ENTRYPOINT", "T3_ACP_MCP_ENDPOINT", "T3_ACP_MCP_AUTHORIZATION", "DSH_HOME", "SWARM_DSH_PROFILE",
		"REX_BLOCK", "REX_SESSION", "TMUX", "TMUX_PANE",
	} {
		t.Setenv(key, "")
	}
}

func TestDetectStrictPriority(t *testing.T) {
	tests := []struct {
		name string
		env  map[string]string
		want string
	}{
		{name: "standalone fallback", want: "standalone"},
		{name: "tmux", env: map[string]string{"TMUX": "/tmp/tmux", "TMUX_PANE": "%1"}, want: "tmux"},
		{name: "rex beats tmux", env: map[string]string{"REX_BLOCK": "block-1", "REX_SESSION": "session-1", "TMUX": "/tmp/tmux"}, want: "rex"},
		{name: "t3 thread beats rex and tmux", env: map[string]string{"T3CODE_THREAD_ID": "thread-1", "REX_BLOCK": "block-1", "TMUX": "/tmp/tmux"}, want: "t3"},
		{name: "t3 acp node alone", env: map[string]string{"T3_ACP_MCP_NODE": "/path/to/node"}, want: "t3"},
		{name: "t3 acp call alone", env: map[string]string{"T3_ACP_MCP_CALL": "/path/to/call"}, want: "t3"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			clearRuntimeEnv(t)
			for key, value := range tc.env {
				t.Setenv(key, value)
			}
			info, err := Detect("")
			if err != nil {
				t.Fatalf("Detect: %v", err)
			}
			if info.Runtime != tc.want {
				t.Fatalf("runtime = %q, want %q", info.Runtime, tc.want)
			}
			if info.OS != runtime.GOOS || info.Arch != runtime.GOARCH {
				t.Fatalf("platform = %s/%s, want %s/%s", info.OS, info.Arch, runtime.GOOS, runtime.GOARCH)
			}
		})
	}
}

func TestDetectRuntimeOverrideAndInvalidValue(t *testing.T) {
	clearRuntimeEnv(t)
	t.Setenv("T3CODE_THREAD_ID", "thread-1")
	t.Setenv("REX_BLOCK", "block-1")
	t.Setenv("TMUX", "/tmp/tmux")

	for _, force := range []string{"standalone", "rex", "tmux", "t3"} {
		info, err := Detect(force)
		if err != nil {
			t.Fatalf("Detect(%q): %v", force, err)
		}
		if info.Runtime != force {
			t.Fatalf("Detect(%q).Runtime = %q", force, info.Runtime)
		}
	}
	if _, err := Detect("bogus"); err == nil {
		t.Fatal("invalid runtime override was accepted")
	}
}

func TestDetectReportsT3PushCapability(t *testing.T) {
	clearRuntimeEnv(t)
	t.Setenv("T3CODE_THREAD_ID", "thread-1")
	t.Setenv("T3_ACP_MCP_NODE", "/path/to/node")
	t.Setenv("T3_ACP_MCP_ENTRYPOINT", "/path/to/entry.js")
	t.Setenv("T3_ACP_MCP_ENDPOINT", "https://mcp.example.invalid")
	t.Setenv("T3_ACP_MCP_AUTHORIZATION", "Bearer test")
	info, err := Detect("")
	if err != nil {
		t.Fatal(err)
	}
	if !info.T3.Detected || !info.T3.CanPush {
		t.Fatalf("T3 info = %+v, want detected and push-capable", info.T3)
	}
	if info.T3.ThreadID != "thread-1" || info.T3.AcpNode != "/path/to/node" || info.T3.AcpEntrypoint != "/path/to/entry.js" {
		t.Fatalf("T3 details = %+v", info.T3)
	}
	if info.RecommendedTemplate != "references/runtime-t3.md" {
		t.Fatalf("template = %q", info.RecommendedTemplate)
	}

	for _, missing := range []string{"T3_ACP_MCP_ENDPOINT", "T3_ACP_MCP_AUTHORIZATION"} {
		t.Run("missing "+missing, func(t *testing.T) {
			clearRuntimeEnv(t)
			t.Setenv("T3CODE_THREAD_ID", "thread-1")
			t.Setenv("T3_ACP_MCP_NODE", "/path/to/node")
			if missing != "T3_ACP_MCP_ENDPOINT" {
				t.Setenv("T3_ACP_MCP_ENDPOINT", "https://mcp.example.invalid")
			}
			if missing != "T3_ACP_MCP_AUTHORIZATION" {
				t.Setenv("T3_ACP_MCP_AUTHORIZATION", "Bearer test")
			}
			info, err := Detect("")
			if err != nil {
				t.Fatal(err)
			}
			if info.T3.CanPush {
				t.Fatalf("CanPush true without %s: %+v", missing, info.T3)
			}
		})
	}
}

func TestDshProfileSelectionAndDetectGating(t *testing.T) {
	clearRuntimeEnv(t)
	dshHome := t.TempDir()
	t.Setenv("DSH_HOME", dshHome)
	if _, err := SelectDshProfile(""); err == nil {
		t.Fatal("SelectDshProfile succeeded with no profiles")
	}
	for _, name := range []string{"acp", "web", "headless"} {
		if err := os.MkdirAll(filepath.Join(dshHome, "profiles", name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := SelectDshProfile(""); err == nil {
		t.Fatal("non-interactive-only profiles were auto-selected")
	}
	for _, name := range []string{"headless", "acp", "web"} {
		if _, err := SelectDshProfile(name); err == nil {
			t.Fatalf("non-interactive profile %q accepted", name)
		}
	}
	if _, err := SelectDshProfile("missing"); err == nil {
		t.Fatal("missing explicit dsh profile was accepted")
	}
	t.Setenv("SWARM_DSH_PROFILE", "missing-env-profile")
	if _, err := SelectDshProfile(""); err == nil {
		t.Fatal("missing SWARM_DSH_PROFILE was accepted")
	}

	binDir := t.TempDir()
	dshName := "dsh"
	dshBody := "#!/bin/sh\nexit 0\n"
	if runtime.GOOS == "windows" {
		dshName = "dsh.bat"
		dshBody = "@echo off\r\nexit /b 0\r\n"
	}
	dshPath := filepath.Join(binDir, dshName)
	if err := os.WriteFile(dshPath, []byte(dshBody), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	info, err := Detect("")
	if err != nil {
		t.Fatal(err)
	}
	for _, cli := range info.AvailableCLIs {
		if cli == "dsh" {
			t.Fatalf("dsh included with only non-interactive profiles: %+v", info.AvailableCLIs)
		}
	}

	if err := os.MkdirAll(filepath.Join(dshHome, "profiles", "tui"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SWARM_DSH_PROFILE", "")
	profile, err := SelectDshProfile("")
	if err != nil || profile != "tui" {
		t.Fatalf("SelectDshProfile = %q, %v; want tui", profile, err)
	}
	info, err = Detect("")
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, cli := range info.AvailableCLIs {
		if cli == "dsh" {
			found = true
		}
	}
	if !found {
		t.Fatalf("dsh missing from AvailableCLIs despite interactive profile: %+v", info.AvailableCLIs)
	}
	if len(info.DshProfiles) != 4 {
		t.Fatalf("DshProfiles = %+v", info.DshProfiles)
	}
}

func writeFakeT3(t *testing.T, dir string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "t3")
	if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestSwarmctlPathDetectedAsAbsolute(t *testing.T) {
	clearRuntimeEnv(t)
	info, err := Detect("")
	if err != nil {
		t.Fatal(err)
	}
	if info.SwarmctlPath == "" || !filepath.IsAbs(info.SwarmctlPath) {
		t.Fatalf("SwarmctlPath = %q, want non-empty absolute path", info.SwarmctlPath)
	}
}

func TestFindT3CLIPrecedence(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script fixture")
	}
	clearRuntimeEnv(t)
	overrideDir := t.TempDir()
	pathDir := t.TempDir()
	home := t.TempDir()
	override := writeFakeT3(t, overrideDir)
	pathCLI := writeFakeT3(t, pathDir)
	homeCLI := writeFakeT3(t, filepath.Join(home, ".local", "bin"))
	t.Setenv("HOME", home)
	t.Setenv("PATH", pathDir)

	t.Setenv("SWARM_T3_CLI", override)
	if got := FindT3CLI(); got != override {
		t.Fatalf("SWARM_T3_CLI precedence: got %q want %q", got, override)
	}
	t.Setenv("SWARM_T3_CLI", "")
	if got := FindT3CLI(); got != pathCLI {
		t.Fatalf("PATH precedence: got %q want %q", got, pathCLI)
	}
	t.Setenv("PATH", t.TempDir())
	if got := FindT3CLI(); got != homeCLI {
		t.Fatalf("home fallback: got %q want %q", got, homeCLI)
	}
	if err := os.Chmod(homeCLI, 0o644); err != nil {
		t.Fatal(err)
	}
	if got := FindT3CLI(); got != "" {
		t.Fatalf("non-executable home fallback accepted: %q", got)
	}
}

func TestT3PushChannelPriorityAndThreadRequirement(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script fixture")
	}
	clearRuntimeEnv(t)
	fake := writeFakeT3(t, t.TempDir())
	t.Setenv("SWARM_T3_CLI", fake)

	if got := T3PushChannel(""); got != "none" {
		t.Fatalf("push channel without thread = %q, want none", got)
	}
	if CanT3Push("") {
		t.Fatal("CanT3Push true without thread id")
	}
	info, err := Detect("")
	if err != nil {
		t.Fatal(err)
	}
	if info.T3.PushChannel != "none" || info.T3.CanPush {
		t.Fatalf("Detect without thread: %+v", info.T3)
	}

	t.Setenv("T3CODE_THREAD_ID", "thread-1")
	if got := T3PushChannel(""); got != "t3-cli" {
		t.Fatalf("cli push channel = %q", got)
	}
	if !CanT3Push("") {
		t.Fatal("CanT3Push false with t3 cli")
	}
	t.Setenv("T3_ACP_MCP_ENDPOINT", "https://mcp.example.invalid")
	t.Setenv("T3_ACP_MCP_AUTHORIZATION", "Bearer test")
	t.Setenv("T3_ACP_MCP_CALL", "/bin/cat")
	if got := T3PushChannel(""); got != "acp-call" {
		t.Fatalf("acp-call priority = %q", got)
	}
	t.Setenv("T3_ACP_MCP_NODE", "/bin/cat")
	if got := T3PushChannel(""); got != "acp-node" {
		t.Fatalf("acp-node priority = %q", got)
	}
	info, err = Detect("")
	if err != nil {
		t.Fatal(err)
	}
	if info.T3.PushChannel != "acp-node" || !info.T3.CanPush || info.T3.T3CLI != fake {
		t.Fatalf("Detect push fields = %+v, cli %q", info.T3, fake)
	}
}

func TestValidateThreadID(t *testing.T) {
	for _, id := range []string{"thread-1", "abc_DEF.01:x%20", strings.Repeat("a", 256)} {
		if err := ValidateThreadID(id); err != nil {
			t.Errorf("ValidateThreadID(%q) = %v, want nil", id, err)
		}
	}
	for _, id := range []string{"", "  ", "-lead", strings.Repeat("a", 257), "a b", "a/b", "héllo", "a\x01b"} {
		if err := ValidateThreadID(id); err == nil {
			t.Errorf("ValidateThreadID(%q) accepted", id)
		}
	}
}

func TestResolveCoordThreadID(t *testing.T) {
	t.Setenv("T3CODE_THREAD_ID", "env-thread")
	if got := ResolveCoordThreadID("explicit"); got != "explicit" {
		t.Fatalf("explicit = %q", got)
	}
	if got := ResolveCoordThreadID(""); got != "env-thread" {
		t.Fatalf("env fallback = %q", got)
	}
}

func TestT3PushChannelForThreadValidation(t *testing.T) {
	clearRuntimeEnv(t)
	t.Setenv("T3_ACP_MCP_ENDPOINT", "https://mcp.example.invalid")
	t.Setenv("T3_ACP_MCP_AUTHORIZATION", "Bearer test")
	t.Setenv("T3_ACP_MCP_CALL", "/bin/echo")
	if got := T3PushChannelForThread("bad id"); got != "none" {
		t.Fatalf("invalid thread channel = %q", got)
	}
	if got := T3PushChannelForThread("-lead"); got != "none" {
		t.Fatalf("leading-dash thread channel = %q", got)
	}
	if got := T3PushChannelForThread(""); got != "none" {
		t.Fatalf("empty thread channel = %q", got)
	}
	if got := T3PushChannelForThread("valid-thread"); got != "acp-call" {
		t.Fatalf("valid thread channel = %q", got)
	}
	// T3PushChannel applies env fallback and rejects invalid ids
	t.Setenv("T3CODE_THREAD_ID", "-bad-env-thread")
	if CanT3Push("") {
		t.Fatal("CanT3Push accepted leading-dash env thread id")
	}
	t.Setenv("T3CODE_THREAD_ID", "good-env-thread")
	if !CanT3Push("") {
		t.Fatal("CanT3Push rejected valid env thread id")
	}
}

func TestFindT3CLIWindowsPrecedence(t *testing.T) {
	isExec := func(string) bool { return true }
	noLookPath := func(string) (string, error) { return "", os.ErrNotExist }

	// native t3.exe on PATH beats everything else
	got := findT3CLI("windows", "", `C:\Users\u`, func(name string) (string, error) {
		if name == "t3.exe" {
			return `C:\bin\t3.exe`, nil
		}
		if name == "t3" {
			return `C:\bin\t3.cmd`, nil
		}
		return "", os.ErrNotExist
	}, isExec)
	if got != `C:\bin\t3.exe` {
		t.Fatalf("windows PATH t3.exe precedence = %q", got)
	}

	// ~/.local/bin/t3.exe beats t3.cmd on PATH
	got = findT3CLI("windows", "", `C:\Users\u`, func(name string) (string, error) {
		if name == "t3" {
			return `C:\bin\t3.cmd`, nil
		}
		return "", os.ErrNotExist
	}, isExec)
	if got != filepath.Join(`C:\Users\u`, ".local", "bin", "t3.exe") {
		t.Fatalf("windows ~/.local/bin t3.exe precedence = %q", got)
	}

	// fall back to t3.cmd on PATH, then ~/.local/bin/t3.cmd
	got = findT3CLI("windows", "", `C:\Users\u`, func(name string) (string, error) {
		if name == "t3" {
			return `C:\bin\t3.cmd`, nil
		}
		return "", os.ErrNotExist
	}, func(path string) bool { return false })
	if got != `C:\bin\t3.cmd` {
		t.Fatalf("windows PATH t3.cmd fallback = %q", got)
	}
	got = findT3CLI("windows", "", `C:\Users\u`, noLookPath, func(path string) bool {
		return strings.HasSuffix(strings.ToLower(path), "t3.cmd")
	})
	if got != filepath.Join(`C:\Users\u`, ".local", "bin", "t3.cmd") {
		t.Fatalf("windows ~/.local/bin t3.cmd fallback = %q", got)
	}

	// bare-name override tries .exe first
	got = findT3CLI("windows", "myt3", "", func(name string) (string, error) {
		if name == "myt3.exe" {
			return `C:\bin\myt3.exe`, nil
		}
		return "", os.ErrNotExist
	}, isExec)
	if got != `C:\bin\myt3.exe` {
		t.Fatalf("windows override .exe probe = %q", got)
	}

	// unix precedence unchanged: PATH then ~/.local/bin/t3
	got = findT3CLI("linux", "", "/home/u", noLookPath, func(path string) bool { return path == "/home/u/.local/bin/t3" })
	if got != "/home/u/.local/bin/t3" {
		t.Fatalf("linux fallback = %q", got)
	}
}

func TestT3PushChannelWindowsBatchMetachars(t *testing.T) {
	// pure logic check: a batch-path cli with cmd-meta thread ids yields none
	if !IsWindowsBatchPath(`C:\bin\t3.CMD`) || !IsWindowsBatchPath("t3.bat") {
		t.Fatal("IsWindowsBatchPath broken")
	}
	if IsWindowsBatchPath(`C:\bin\t3.exe`) {
		t.Fatal("t3.exe misclassified as batch")
	}
	for _, s := range []string{"a%b", "a b", "a&b"} {
		if !HasCmdMeta(s) {
			t.Errorf("HasCmdMeta(%q) = false", s)
		}
	}
	if HasCmdMeta("plain-thread.1") {
		t.Error("HasCmdMeta false positive")
	}
}
