package envdetect

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func clearRuntimeEnv(t *testing.T) {
	t.Helper()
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
	dshPath := filepath.Join(binDir, "dsh")
	if err := os.WriteFile(dshPath, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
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
