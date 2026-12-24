package rexplugin

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInstallPreservesOtherPluginsAndIsIdempotent(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "init.lua")
	leafBlock := "-- >>> leaf >>>\ndofile(\"/tmp/leaf/init.lua\").setup({ bin = { \"/usr/local/bin/leaf\" } })\n-- <<< leaf <<<\n"
	if err := os.WriteFile(cfgPath, []byte(leafBlock), 0o644); err != nil {
		t.Fatalf("seed init.lua: %v", err)
	}

	origRun := runRexCmd
	defer func() { runRexCmd = origRun }()
	calls := []string{}
	runRexCmd = func(rexBin, cfg string, args ...string) (string, error) {
		calls = append(calls, strings.Join(args, " "))
		return "ok", nil
	}

	res, err := Install(InstallOpts{
		ConfigPath: cfgPath,
		BinPath:    filepath.Join(dir, "swarmctl"),
		SkipCheck:  true,
		NoReload:   true,
	})
	if err != nil {
		t.Fatalf("Install: %v", err)
	}
	if !res.OK || res.PluginHash != PluginHash() {
		t.Fatalf("unexpected install result: %+v", res)
	}

	data1, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("read init.lua: %v", err)
	}
	s1 := string(data1)
	if !strings.Contains(s1, "-- >>> leaf >>>") || !strings.Contains(s1, blockStart) {
		t.Fatalf("expected both leaf and agent-swarm blocks, got:\n%s", s1)
	}

	// Reinstall should be idempotent (single managed block).
	if _, err := Install(InstallOpts{
		ConfigPath: cfgPath,
		BinPath:    filepath.Join(dir, "swarmctl"),
		SkipCheck:  true,
		NoReload:   true,
	}); err != nil {
		t.Fatalf("Install 2: %v", err)
	}
	data2, _ := os.ReadFile(cfgPath)
	if strings.Count(string(data2), blockStart) != 1 {
		t.Fatalf("expected exactly 1 managed block after reinstall, got:\n%s", string(data2))
	}

	st, err := Status(StatusOpts{ConfigPath: cfgPath})
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if !st.Installed || !st.UpToDate {
		t.Fatalf("expected installed & up-to-date, got %+v", st)
	}

	// Uninstall should remove only agent-swarm and leave leaf intact.
	un, err := Uninstall(UninstallOpts{ConfigPath: cfgPath, NoReload: true})
	if err != nil {
		t.Fatalf("Uninstall: %v", err)
	}
	if !un.RemovedBlock || !un.RemovedPlugin {
		t.Fatalf("expected removed block and plugin, got %+v", un)
	}
	data3, _ := os.ReadFile(cfgPath)
	if !strings.Contains(string(data3), "-- >>> leaf >>>") || strings.Contains(string(data3), blockStart) {
		t.Fatalf("unexpected init.lua after uninstall:\n%s", string(data3))
	}
	if _, err := os.Stat(PluginPathForConfig(cfgPath)); !os.IsNotExist(err) {
		t.Fatalf("expected plugin file removed")
	}
}

func TestInstallRollsBackOnConfigCheckFailure(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "init.lua")
	original := "-- user config\n"
	if err := os.WriteFile(cfgPath, []byte(original), 0o644); err != nil {
		t.Fatalf("seed init.lua: %v", err)
	}

	// Ensure FindRexCLI doesn't fail if rex is absent in CI by checking only when rex exists,
	// or simulate check failure directly via fake rex on PATH.
	fakeBinDir := t.TempDir()
	fakeRex := filepath.Join(fakeBinDir, "rex")
	if err := os.WriteFile(fakeRex, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatalf("write fake rex: %v", err)
	}
	t.Setenv("PATH", fakeBinDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	origRun := runRexCmd
	defer func() { runRexCmd = origRun }()
	runRexCmd = func(rexBin, cfg string, args ...string) (string, error) {
		if len(args) >= 2 && args[0] == "config" && args[1] == "check" {
			return "syntax error", errors.New("exit status 1")
		}
		return "", nil
	}

	if _, err := Install(InstallOpts{
		ConfigPath: cfgPath,
		BinPath:    filepath.Join(dir, "swarmctl"),
	}); err == nil {
		t.Fatalf("expected Install to fail when rex config check fails")
	}

	got, _ := os.ReadFile(cfgPath)
	if string(got) != original {
		t.Fatalf("expected init.lua rolled back to %q, got %q", original, string(got))
	}
}

func TestLuaQuoteWindowsPaths(t *testing.T) {
	q := luaQuote(`C:\Users\Click\AppData\Roaming\rex\plugins\agent-swarm\init.lua`)
	want := `"C:\\Users\\Click\\AppData\\Roaming\\rex\\plugins\\agent-swarm\\init.lua"`
	if q != want {
		t.Fatalf("luaQuote = %s, want %s", q, want)
	}
}
