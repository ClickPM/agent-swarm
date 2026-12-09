package router

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func installInspectTmux(t *testing.T, script string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell test fixture")
	}
	dir := t.TempDir()
	writeExecutable(t, dir, "tmux", script)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func installInspectRex(t *testing.T, script string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell test fixture")
	}
	dir := t.TempDir()
	writeExecutable(t, dir, "rex", script)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestTmuxInspectPaneParsesTabFields(t *testing.T) {
	installInspectTmux(t, `
if [ "$1" = "display-message" ]; then
  printf '%s\t%s\t%s\t%s\t%s\n' "%3" "/wt/member" "/wt" "swarm:run-1:impl-1" "swarm:run-1:impl-1"
fi
`)
	meta, ok := TmuxInspectPane("%3")
	if !ok {
		t.Fatal("inspect failed")
	}
	if meta.PaneID != "%3" || meta.CurrentPath != "/wt/member" || meta.StartPath != "/wt" || meta.Title != "swarm:run-1:impl-1" || meta.SwarmOwner != "swarm:run-1:impl-1" {
		t.Fatalf("meta = %+v", meta)
	}
}

func TestTmuxInspectPaneEmptyTrailingFields(t *testing.T) {
	installInspectTmux(t, `
if [ "$1" = "display-message" ]; then
  printf '%s\t%s\t%s\t%s\t\n' "%3" "/wt" "" ""
fi
`)
	// trailing empty @swarm_owner field must not be trimmed away; parse must still succeed
	meta, ok := TmuxInspectPane("%3")
	if !ok {
		t.Fatal("inspect failed with empty trailing fields")
	}
	if meta.CurrentPath != "/wt" || meta.StartPath != "" || meta.Title != "" {
		t.Fatalf("meta = %+v", meta)
	}
}

func TestTmuxInspectPaneRejectsMismatchedPaneID(t *testing.T) {
	installInspectTmux(t, `
if [ "$1" = "display-message" ]; then
  printf '%s\t%s\n' "%9" "/wt"
fi
`)
	if _, ok := TmuxInspectPane("%3"); ok {
		t.Fatal("mismatched pane id accepted")
	}
	if _, ok := TmuxInspectPane("bad id;rm"); ok {
		t.Fatal("invalid pane id accepted")
	}
	if TmuxPaneAlive("%3") {
		t.Fatal("TmuxPaneAlive accepted mismatched pane id")
	}
}

func TestTmuxPaneAliveExactMatch(t *testing.T) {
	installInspectTmux(t, `
if [ "$1" = "display-message" ]; then
  printf '%s\n' "%3"
fi
`)
	if !TmuxPaneAlive("%3") {
		t.Fatal("exact pane id not alive")
	}
}

func TestRexInspectBlockNestedJSON(t *testing.T) {
	installInspectRex(t, `
case "$2" in
  inspect)
    printf '%s\n' '{"block":{"block_id":"block-9","window_id":"win-2","label":"@impl-1"}}'
    ;;
  call)
    case "$5" in
      process)
        printf '%s\n' '{"foreground":{"cwd":"/wt/member/sub"},"child":{"cwd":"/wt/member"},"ancestors":[{"cwd":"/wt"}]}'
        ;;
      pwd)
        printf '%s\n' '{"pwd":"file:///wt/member"}'
        ;;
      title)
        printf '%s\n' '{"title":"swarm:run-1:impl-1"}'
        ;;
    esac
    ;;
esac
`)
	meta, ok := RexInspectBlock("block-9")
	if !ok {
		t.Fatal("inspect failed")
	}
	if meta.BlockID != "block-9" || meta.WindowID != "win-2" || meta.Label != "@impl-1" {
		t.Fatalf("meta = %+v", meta)
	}
	if meta.Title != "swarm:run-1:impl-1" {
		t.Fatalf("title = %q", meta.Title)
	}
	joined := strings.Join(meta.CWDs, "|")
	for _, want := range []string{"/wt/member/sub", "/wt/member", "/wt"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("cwds %v missing %q", meta.CWDs, want)
		}
	}
}

func TestRexInspectBlockFlatJSONAndWindowsFileURL(t *testing.T) {
	installInspectRex(t, `
case "$2" in
  inspect)
    printf '%s\n' '{"block_id":"block-9","window_id":"win-2","label":"@impl-1"}'
    ;;
  call)
    if [ "$5" = "pwd" ]; then
      printf '%s\n' '{"pwd":"file:///C:/Users/u/project"}'
    fi
    ;;
esac
`)
	meta, ok := RexInspectBlock("block-9")
	if !ok {
		t.Fatal("flat inspect failed")
	}
	if meta.BlockID != "block-9" || meta.WindowID != "win-2" {
		t.Fatalf("meta = %+v", meta)
	}
	found := false
	for _, c := range meta.CWDs {
		if c == "C:/Users/u/project" {
			found = true
		}
	}
	if !found {
		t.Fatalf("windows file url cwd not normalized: %v", meta.CWDs)
	}
}

func TestRexInspectBlockRejectsMismatchedAndInvalid(t *testing.T) {
	installInspectRex(t, `
if [ "$2" = "inspect" ]; then
  printf '%s\n' '{"block":{"block_id":"block-OTHER"}}'
fi
`)
	if _, ok := RexInspectBlock("block-9"); ok {
		t.Fatal("mismatched block id accepted")
	}
	if _, ok := RexInspectBlock("bad;id"); ok {
		t.Fatal("invalid block id accepted")
	}
}

func TestRexInspectBlockFailingCLI(t *testing.T) {
	installInspectRex(t, `exit 1`)
	if _, ok := RexInspectBlock("block-9"); ok {
		t.Fatal("failing rex cli accepted")
	}
	installInspectRex(t, `
if [ "$2" = "inspect" ]; then
  printf '%s\n' 'not json'
fi
`)
	if _, ok := RexInspectBlock("block-9"); ok {
		t.Fatal("invalid json accepted")
	}
}

func TestRexSpawnSetsOwnerEnv(t *testing.T) {
	logPath, _ := installMockRex(t)
	runDir, plan := newRouterRun(t)
	_, err := RexSpawn(RexSpawnOpts{RunDir: runDir, ID: "impl-1", RoleGroup: "implementer", Agent: "codex"})
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	want := "--env SWARM_OWNER=swarm:" + plan.RunID + ":impl-1"
	if !strings.Contains(string(data), want) {
		t.Fatalf("rex spawn missing %q:\n%s", want, data)
	}
	// UI-compat label and rename retained
	if !strings.Contains(string(data), "--label @impl-1") && !strings.Contains(string(data), "rename") {
		t.Fatalf("rex spawn missing label/rename compat:\n%s", data)
	}
	_ = filepath.Dir
}
