package worktree

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"agent-swarm/swarmctl/internal/router"
	"agent-swarm/swarmctl/internal/store"
)

func setupRemoveRunRuntime(t *testing.T, runtime, rexBlockID, tmuxPaneID string) (string, string) {
	t.Helper()
	t.Setenv("SWARM_HOME", t.TempDir())
	runDir, plan, err := store.InitRun(store.InitOptions{ProjectDir: t.TempDir(), Title: "remove", Runtime: runtime, T3Mode: "wave"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.UpdatePlan(runDir, func(p *store.Plan) error {
		p.CoordBlockID = "coord-block"
		p.BoardBlockID = "board-block"
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	wtPath := plan.ProjectDir + "/wt"
	if err := os.MkdirAll(wtPath, 0o755); err != nil {
		t.Fatal(err)
	}
	_, err = store.UpdateRoster(runDir, func(r *store.Roster) error {
		r.Members = append(r.Members, store.Member{
			ID: "impl-1", RoleGroup: "implementer", InstanceIndex: 1, WorktreePath: wtPath,
			RexBlockID: rexBlockID, TmuxPaneID: tmuxPaneID, Status: "working",
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return runDir, wtPath
}

func setupRemoveRun(t *testing.T, rexBlockID, tmuxPaneID string) string {
	runDir, _ := setupRemoveRunRuntime(t, "rex", rexBlockID, tmuxPaneID)
	return runDir
}

// testDeps neutralizes all external effectors: no real rex/tmux/env access.
func testDeps() removeDeps {
	deps := defaultRemoveDeps()
	deps.envGet = func(string) string { return "" }
	deps.warn = nil
	deps.rexInspect = func(string) (router.RexBlockMeta, bool) { return router.RexBlockMeta{}, false }
	deps.tmuxInspect = func(string) (router.TmuxPaneMeta, bool) { return router.TmuxPaneMeta{}, false }
	deps.rexClose = func([]string) error { return nil }
	deps.tmuxClose = func(string) error { return nil }
	deps.sleep = func(time.Duration) {}
	return deps
}

func TestRemoveRetriesLockAndSucceedsOnThirdAttempt(t *testing.T) {
	runDir := setupRemoveRun(t, "", "")
	calls := 0
	sleeps := []time.Duration{}
	deps := testDeps()
	deps.gitRun = func(dir string, args ...string) (string, error) {
		calls++
		if calls < 3 {
			return "fatal: unable to remove: being used by another process", errors.New("exit status 128")
		}
		return "", nil
	}
	deps.sleep = func(d time.Duration) { sleeps = append(sleeps, d) }
	if err := removeWithDeps(RemoveOpts{RunDir: runDir, MemberID: "impl-1", Force: true}, deps); err != nil {
		t.Fatal(err)
	}
	if calls != 3 {
		t.Fatalf("git remove calls = %d, want 3", calls)
	}
	wantSleeps := []time.Duration{300 * time.Millisecond, 600 * time.Millisecond}
	if len(sleeps) != len(wantSleeps) {
		t.Fatalf("sleeps = %v", sleeps)
	}
	for i := range wantSleeps {
		if sleeps[i] != wantSleeps[i] {
			t.Fatalf("sleeps = %v, want %v", sleeps, wantSleeps)
		}
	}
	roster, err := store.LoadRoster(runDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range roster.Members {
		if m.ID == "impl-1" {
			if m.WorktreePath != "" || m.Branch != "" || m.Isolation != "shared" {
				t.Fatalf("roster worktree fields not cleared: %+v", m)
			}
		}
	}
}

func TestRemoveLockNeedlesRetry(t *testing.T) {
	for _, out := range []string{
		"fatal: being used by another process",
		"error: device or resource busy",
		"fatal: sharing violation",
		"rm: resource busy",
		"text file busy",
	} {
		t.Run(out, func(t *testing.T) {
			runDir := setupRemoveRun(t, "", "")
			calls := 0
			deps := testDeps()
			deps.gitRun = func(dir string, args ...string) (string, error) {
				calls++
				if calls == 1 {
					return out, errors.New("exit status 1")
				}
				return "", nil
			}
			if err := removeWithDeps(RemoveOpts{RunDir: runDir, MemberID: "impl-1", Force: true}, deps); err != nil {
				t.Fatalf("%q not retried: %v", out, err)
			}
			if calls != 2 {
				t.Fatalf("%q calls = %d, want 2", out, calls)
			}
		})
	}
}

func TestRemoveWindowsAccessDeniedRetryRequiresWorktreePath(t *testing.T) {
	runDir, wtPath := setupRemoveRunRuntime(t, "rex", "", "")
	slashWT := strings.ReplaceAll(wtPath, "\\", "/")
	calls := 0
	deps := testDeps()
	deps.gitRun = func(dir string, args ...string) (string, error) {
		calls++
		if calls == 1 {
			return "warning: unable to unlink '" + slashWT + "/file': Access is denied", errors.New("exit status 1")
		}
		return "", nil
	}
	if err := removeWithDeps(RemoveOpts{RunDir: runDir, MemberID: "impl-1", Force: true}, deps); err != nil {
		t.Fatalf("windows unlink-in-worktree access denied not retried: %v", err)
	}
	if calls != 2 {
		t.Fatalf("calls = %d, want 2", calls)
	}
}

func TestRemoveExhaustsFiveLockAttemptsWithGuidance(t *testing.T) {
	runDir := setupRemoveRun(t, "", "")
	calls := 0
	sleeps := []time.Duration{}
	deps := testDeps()
	deps.gitRun = func(dir string, args ...string) (string, error) {
		calls++
		return "resource busy", errors.New("exit status 1")
	}
	deps.sleep = func(d time.Duration) { sleeps = append(sleeps, d) }
	err := removeWithDeps(RemoveOpts{RunDir: runDir, MemberID: "impl-1", Force: true}, deps)
	if err == nil {
		t.Fatal("lock error unexpectedly succeeded")
	}
	if calls != 5 {
		t.Fatalf("git remove calls = %d, want 5", calls)
	}
	want := []time.Duration{300 * time.Millisecond, 600 * time.Millisecond, 1200 * time.Millisecond, 2400 * time.Millisecond}
	if len(sleeps) != len(want) {
		t.Fatalf("sleeps = %v", sleeps)
	}
	for i := range want {
		if sleeps[i] != want[i] {
			t.Fatalf("sleeps = %v, want %v", sleeps, want)
		}
	}
	lower := strings.ToLower(err.Error())
	if !strings.Contains(lower, "close any terminal") || !strings.Contains(lower, "pane") || !strings.Contains(err.Error(), "swarmctl stop --run") {
		t.Fatalf("error missing close-pane guidance: %v", err)
	}
}

func TestRemoveNonLockErrorsFailImmediately(t *testing.T) {
	_, wtPath := setupRemoveRunRuntime(t, "rex", "", "")
	slashWT := strings.ReplaceAll(wtPath, "\\", "/")
	cases := map[string]string{
		"plain permission denied":       "fatal: Permission denied",
		"unix unlink permission denied": "warning: unable to unlink '" + slashWT + "/file': Permission denied",
		"bare access denied":            "fatal: Access is denied",
		"access denied unrelated path":  "warning: unable to unlink '/etc/passwd': Access is denied",
		"directory not empty":           "fatal: directory not empty",
		"uncommitted changes":           "fatal: contains modified or untracked files",
		"not a working tree":            "fatal: is not a working tree",
	}
	for name, out := range cases {
		t.Run(name, func(t *testing.T) {
			runDir := setupRemoveRun(t, "", "")
			calls := 0
			slept := false
			deps := testDeps()
			deps.gitRun = func(dir string, args ...string) (string, error) {
				calls++
				return out, errors.New("exit status 128")
			}
			deps.sleep = func(time.Duration) { slept = true }
			err := removeWithDeps(RemoveOpts{RunDir: runDir, MemberID: "impl-1", Force: true}, deps)
			if err == nil {
				t.Fatal("non-lock error unexpectedly succeeded")
			}
			if !strings.Contains(err.Error(), "exit status 128") {
				t.Fatalf("original error not preserved: %v", err)
			}
			if calls != 1 || slept {
				t.Fatalf("calls=%d slept=%v, want one attempt no sleeps", calls, slept)
			}
		})
	}
}

// ---------- pane ownership proof matrix ----------

type paneResult struct {
	events   []string
	warnings []string
	err      error
}

func runRemovePaneCase(t *testing.T, runDir string, mutate func(*removeDeps)) paneResult {
	t.Helper()
	res := paneResult{}
	deps := testDeps()
	deps.warn = func(msg string) { res.warnings = append(res.warnings, msg) }
	deps.rexClose = func(ids []string) error {
		res.events = append(res.events, "rex:"+strings.Join(ids, ","))
		return nil
	}
	deps.tmuxClose = func(paneID string) error {
		res.events = append(res.events, "tmux:"+paneID)
		return nil
	}
	if mutate != nil {
		mutate(&deps)
	}
	gitDeps := deps.gitRun
	_ = gitDeps
	deps.gitRun = func(dir string, args ...string) (string, error) {
		res.events = append(res.events, "git")
		return "", nil
	}
	res.err = removeWithDeps(RemoveOpts{RunDir: runDir, MemberID: "impl-1", Force: true}, deps)
	return res
}

func hasEvent(res paneResult, prefix string) bool {
	for _, e := range res.events {
		if strings.HasPrefix(e, prefix) {
			return true
		}
	}
	return false
}

func TestRemovePaneKeepPaneTrue(t *testing.T) {
	runDir := setupRemoveRun(t, "worker-block", "%7")
	res := runRemovePaneCase(t, runDir, nil)
	deps := testDeps()
	_ = deps
	// KeepPane variant
	res2 := paneResult{}
	d := testDeps()
	d.warn = func(msg string) { res2.warnings = append(res2.warnings, msg) }
	d.rexClose = func(ids []string) error { res2.events = append(res2.events, "rex"); return nil }
	d.tmuxClose = func(string) error { res2.events = append(res2.events, "tmux"); return nil }
	d.gitRun = func(string, ...string) (string, error) { return "", nil }
	res2.err = removeWithDeps(RemoveOpts{RunDir: runDir, MemberID: "impl-1", Force: true, KeepPane: true}, d)
	if len(res2.events) != 0 {
		t.Fatalf("KeepPane still closed panes: %v", res2.events)
	}
	if res.err != nil {
		t.Fatal(res.err)
	}
}

func TestRemovePaneRuntimeIsolation(t *testing.T) {
	// rex runtime ignores TmuxPaneID
	runDir, _ := setupRemoveRunRuntime(t, "rex", "worker-block", "%7")
	plan, err := store.LoadPlan(runDir)
	if err != nil {
		t.Fatal(err)
	}
	res := runRemovePaneCase(t, runDir, func(deps *removeDeps) {
		deps.rexInspect = func(string) (router.RexBlockMeta, bool) {
			return router.RexBlockMeta{BlockID: "worker-block", Title: "swarm:" + plan.RunID + ":impl-1"}, true
		}
	})
	if res.err != nil {
		t.Fatal(res.err)
	}
	if hasEvent(res, "tmux:") {
		t.Fatalf("rex runtime must never close tmux panes: %v", res.events)
	}
	if !hasEvent(res, "rex:worker-block") {
		t.Fatalf("proven rex block not closed: %v (warnings %v)", res.events, res.warnings)
	}

	// tmux runtime ignores RexBlockID
	runDir2, _ := setupRemoveRunRuntime(t, "tmux", "worker-block", "%7")
	plan2, _ := store.LoadPlan(runDir2)
	res2 := runRemovePaneCase(t, runDir2, func(deps *removeDeps) {
		deps.tmuxInspect = func(string) (router.TmuxPaneMeta, bool) {
			return router.TmuxPaneMeta{PaneID: "%7", SwarmOwner: "swarm:" + plan2.RunID + ":impl-1"}, true
		}
	})
	if res2.err != nil {
		t.Fatal(res2.err)
	}
	if hasEvent(res2, "rex:") {
		t.Fatalf("tmux runtime must never close rex blocks: %v", res2.events)
	}
	if !hasEvent(res2, "tmux:%7") {
		t.Fatalf("proven tmux pane not closed: %v (warnings %v)", res2.events, res2.warnings)
	}

	// standalone/t3 close neither
	for _, rt := range []string{"standalone", "t3"} {
		runDir3, _ := setupRemoveRunRuntime(t, rt, "worker-block", "%7")
		res3 := runRemovePaneCase(t, runDir3, nil)
		if res3.err != nil {
			t.Fatal(res3.err)
		}
		if hasEvent(res3, "rex:") || hasEvent(res3, "tmux:") {
			t.Fatalf("%s runtime closed a pane: %v", rt, res3.events)
		}
	}
}

func TestRemovePaneProtectedIDs(t *testing.T) {
	for _, protected := range []string{"coord-block", "board-block"} {
		t.Run(protected, func(t *testing.T) {
			runDir := setupRemoveRun(t, protected, "")
			res := runRemovePaneCase(t, runDir, func(deps *removeDeps) {
				deps.rexInspect = func(string) (router.RexBlockMeta, bool) {
					return router.RexBlockMeta{BlockID: protected}, true
				}
			})
			if res.err != nil {
				t.Fatal(res.err)
			}
			if hasEvent(res, "rex:") {
				t.Fatalf("protected %s closed", protected)
			}
			if len(res.warnings) == 0 {
				t.Fatal("expected warning for protected block")
			}
		})
	}

	t.Run("caller REX_BLOCK", func(t *testing.T) {
		runDir := setupRemoveRun(t, "caller-block", "")
		res := runRemovePaneCase(t, runDir, func(deps *removeDeps) {
			deps.envGet = func(k string) string {
				if k == "REX_BLOCK" {
					return "caller-block"
				}
				return ""
			}
		})
		if hasEvent(res, "rex:") {
			t.Fatal("caller rex block closed")
		}
		if len(res.warnings) == 0 {
			t.Fatal("expected warning")
		}
	})

	t.Run("caller TMUX_PANE", func(t *testing.T) {
		runDir, _ := setupRemoveRunRuntime(t, "tmux", "", "%7")
		res := runRemovePaneCase(t, runDir, func(deps *removeDeps) {
			deps.envGet = func(k string) string {
				if k == "TMUX_PANE" {
					return "%7"
				}
				return ""
			}
		})
		if hasEvent(res, "tmux:") {
			t.Fatal("caller tmux pane closed")
		}
		if len(res.warnings) == 0 {
			t.Fatal("expected warning")
		}
	})

	t.Run("coordinator member", func(t *testing.T) {
		t.Setenv("SWARM_HOME", t.TempDir())
		runDir, _, err := store.InitRun(store.InitOptions{ProjectDir: t.TempDir(), Title: "x", Runtime: "rex", T3Mode: "wave"})
		if err != nil {
			t.Fatal(err)
		}
		_, err = store.UpdateRoster(runDir, func(r *store.Roster) error {
			found := false
			for i := range r.Members {
				if r.Members[i].ID == "coordinator" {
					r.Members[i].RexBlockID = "worker-block"
					found = true
				}
			}
			if !found {
				r.Members = append(r.Members, store.Member{ID: "coordinator", RoleGroup: "coordinator", InstanceIndex: 1, RexBlockID: "worker-block", Status: "working"})
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		res := paneResult{}
		deps := testDeps()
		deps.warn = func(msg string) { res.warnings = append(res.warnings, msg) }
		deps.rexClose = func(ids []string) error { res.events = append(res.events, "rex"); return nil }
		deps.gitRun = func(string, ...string) (string, error) { return "", nil }
		res.err = removeWithDeps(RemoveOpts{RunDir: runDir, MemberID: "coordinator", Force: true}, deps)
		if len(res.events) != 0 {
			t.Fatalf("coordinator pane closed: %v", res.events)
		}
		if len(res.warnings) == 0 {
			t.Fatal("expected warning for coordinator member")
		}
	})
}

func TestRemovePaneSharedIDAcrossRoster(t *testing.T) {
	for _, rt := range []string{"rex", "tmux"} {
		t.Run(rt, func(t *testing.T) {
			runDir, _ := setupRemoveRunRuntime(t, rt, "worker-block", "%7")
			_, err := store.UpdateRoster(runDir, func(r *store.Roster) error {
				r.Members = append(r.Members, store.Member{ID: "impl-2", RoleGroup: "implementer", InstanceIndex: 2, RexBlockID: "worker-block", TmuxPaneID: "%7", Status: "working"})
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			res := runRemovePaneCase(t, runDir, nil)
			if res.err != nil {
				t.Fatal(res.err)
			}
			if hasEvent(res, "rex:") || hasEvent(res, "tmux:") {
				t.Fatalf("shared pane id closed: %v", res.events)
			}
			if len(res.warnings) == 0 {
				t.Fatal("expected shared-id warning")
			}
		})
	}
}

func TestRemovePaneCorruptRosterKeepsPaneAndWarns(t *testing.T) {
	runDir := setupRemoveRun(t, "worker-block", "")
	if err := store.AtomicWriteFile(runDir+"/roster.json", []byte("{corrupt"), 0o644); err != nil {
		t.Fatal(err)
	}
	res := runRemovePaneCase(t, runDir, nil)
	// note: the trailing roster update may fail on the corrupt roster; what
	// matters is the pane is preserved and a warning was emitted.
	if hasEvent(res, "rex:") {
		t.Fatal("pane closed despite corrupt roster")
	}
	if len(res.warnings) == 0 {
		t.Fatal("expected corrupt-roster warning")
	}
}

func TestRemovePaneRexRejectionPaths(t *testing.T) {
	setup := func() (string, string) {
		runDir := setupRemoveRun(t, "worker-block", "")
		plan, _ := store.LoadPlan(runDir)
		return runDir, plan.RunID
	}

	t.Run("inspect unavailable", func(t *testing.T) {
		runDir, _ := setup()
		res := runRemovePaneCase(t, runDir, func(deps *removeDeps) {
			deps.rexInspect = func(string) (router.RexBlockMeta, bool) { return router.RexBlockMeta{}, false }
		})
		if hasEvent(res, "rex:") {
			t.Fatal("closed despite inspect failure")
		}
		if len(res.warnings) == 0 || !strings.Contains(res.warnings[0], "unable to verify") {
			t.Fatalf("warnings: %v", res.warnings)
		}
	})

	t.Run("mismatched block id", func(t *testing.T) {
		runDir, runID := setup()
		res := runRemovePaneCase(t, runDir, func(deps *removeDeps) {
			deps.rexInspect = func(string) (router.RexBlockMeta, bool) {
				return router.RexBlockMeta{BlockID: "other-block", Title: "swarm:" + runID + ":impl-1"}, true
			}
		})
		if hasEvent(res, "rex:") {
			t.Fatal("closed despite mismatched block id")
		}
		if len(res.warnings) == 0 {
			t.Fatal("expected warning")
		}
	})

	t.Run("unrelated cwd generic label", func(t *testing.T) {
		runDir, _ := setup()
		res := runRemovePaneCase(t, runDir, func(deps *removeDeps) {
			deps.rexInspect = func(string) (router.RexBlockMeta, bool) {
				return router.RexBlockMeta{BlockID: "worker-block", Label: "@impl-1", CWDs: []string{"/usr/local/bin"}}, true
			}
		})
		if hasEvent(res, "rex:") {
			t.Fatal("closed despite unrelated cwd")
		}
		if len(res.warnings) == 0 {
			t.Fatal("expected warning")
		}
	})

	t.Run("foreign swarm marker", func(t *testing.T) {
		runDir, _ := setup()
		res := runRemovePaneCase(t, runDir, func(deps *removeDeps) {
			deps.rexInspect = func(string) (router.RexBlockMeta, bool) {
				return router.RexBlockMeta{BlockID: "worker-block", Title: "swarm:other-run:other-member"}, true
			}
		})
		if hasEvent(res, "rex:") {
			t.Fatal("closed despite foreign swarm marker")
		}
		if len(res.warnings) == 0 {
			t.Fatal("expected warning")
		}
	})

	t.Run("foreign swarm marker with cwd inside worktree", func(t *testing.T) {
		runDir := setupRemoveRun(t, "worker-block", "")
		plan, _ := store.LoadPlan(runDir)
		wtPath := plan.ProjectDir + "/wt"
		res := runRemovePaneCase(t, runDir, func(deps *removeDeps) {
			deps.rexInspect = func(string) (router.RexBlockMeta, bool) {
				return router.RexBlockMeta{BlockID: "worker-block", Title: "swarm:other-run:impl-1", CWDs: []string{wtPath}}, true
			}
		})
		if hasEvent(res, "rex:") {
			t.Fatal("closed despite foreign swarm marker with matching cwd")
		}
		if len(res.warnings) == 0 {
			t.Fatal("expected warning")
		}
	})
}

func TestRemovePaneRexProvenClose(t *testing.T) {
	freshRun := func(t *testing.T) (string, string, string) {
		runDir, wtPath := setupRemoveRunRuntime(t, "rex", "worker-block", "")
		plan, _ := store.LoadPlan(runDir)
		return runDir, wtPath, plan.RunID
	}

	t.Run("worktree cwd proof", func(t *testing.T) {
		runDir, wtPath, _ := freshRun(t)
		res := runRemovePaneCase(t, runDir, func(deps *removeDeps) {
			if err := os.MkdirAll(wtPath+"/subdir", 0o755); err != nil {
				t.Fatal(err)
			}
			deps.rexInspect = func(string) (router.RexBlockMeta, bool) {
				return router.RexBlockMeta{BlockID: "worker-block", Label: "@impl-1", CWDs: []string{wtPath + "/subdir"}}, true
			}
		})
		if res.err != nil {
			t.Fatal(res.err)
		}
		if !hasEvent(res, "rex:worker-block") {
			t.Fatalf("cwd-proven block not closed: %v warnings %v", res.events, res.warnings)
		}
		if idx := strings.Join(res.events, "|"); !strings.HasPrefix(idx, "rex:worker-block|git") {
			t.Fatalf("pane close must precede git remove: %v", res.events)
		}
	})

	t.Run("owner tag title proof", func(t *testing.T) {
		runDir, _, runID := freshRun(t)
		res := runRemovePaneCase(t, runDir, func(deps *removeDeps) {
			deps.rexInspect = func(string) (router.RexBlockMeta, bool) {
				return router.RexBlockMeta{BlockID: "worker-block", Title: "swarm:" + runID + ":impl-1"}, true
			}
		})
		if !hasEvent(res, "rex:worker-block") {
			t.Fatalf("tag-proven block not closed: %v warnings %v", res.events, res.warnings)
		}
	})

	t.Run("owner tag label proof", func(t *testing.T) {
		runDir, _, runID := freshRun(t)
		res := runRemovePaneCase(t, runDir, func(deps *removeDeps) {
			deps.rexInspect = func(string) (router.RexBlockMeta, bool) {
				return router.RexBlockMeta{BlockID: "worker-block", Label: "swarm:" + runID + ":impl-1"}, true
			}
		})
		if !hasEvent(res, "rex:worker-block") {
			t.Fatalf("label-proven block not closed: %v warnings %v", res.events, res.warnings)
		}
	})
}

func TestRemovePaneTmuxRejectionPaths(t *testing.T) {
	setup := func() (string, string) {
		runDir, _ := setupRemoveRunRuntime(t, "tmux", "", "%7")
		plan, _ := store.LoadPlan(runDir)
		return runDir, plan.RunID
	}

	t.Run("inspect unavailable", func(t *testing.T) {
		runDir, _ := setup()
		res := runRemovePaneCase(t, runDir, nil)
		if hasEvent(res, "tmux:") {
			t.Fatal("closed despite inspect failure")
		}
		if len(res.warnings) == 0 {
			t.Fatal("expected warning")
		}
	})

	t.Run("mismatched pane id", func(t *testing.T) {
		runDir, runID := setup()
		res := runRemovePaneCase(t, runDir, func(deps *removeDeps) {
			deps.tmuxInspect = func(string) (router.TmuxPaneMeta, bool) {
				return router.TmuxPaneMeta{PaneID: "%99", SwarmOwner: "swarm:" + runID + ":impl-1"}, true
			}
		})
		if hasEvent(res, "tmux:") {
			t.Fatal("closed despite mismatched pane id")
		}
	})

	t.Run("paths outside worktree", func(t *testing.T) {
		runDir, _ := setup()
		res := runRemovePaneCase(t, runDir, func(deps *removeDeps) {
			deps.tmuxInspect = func(string) (router.TmuxPaneMeta, bool) {
				return router.TmuxPaneMeta{PaneID: "%7", CurrentPath: "/usr/local", StartPath: "/opt"}, true
			}
		})
		if hasEvent(res, "tmux:") {
			t.Fatal("closed despite paths outside worktree")
		}
		if len(res.warnings) == 0 {
			t.Fatal("expected warning")
		}
	})

	t.Run("foreign swarm owner", func(t *testing.T) {
		runDir, _ := setup()
		res := runRemovePaneCase(t, runDir, func(deps *removeDeps) {
			deps.tmuxInspect = func(string) (router.TmuxPaneMeta, bool) {
				return router.TmuxPaneMeta{PaneID: "%7", SwarmOwner: "swarm:other-run:impl-1"}, true
			}
		})
		if hasEvent(res, "tmux:") {
			t.Fatal("closed despite foreign swarm owner")
		}
	})

	t.Run("foreign swarm owner with path inside worktree", func(t *testing.T) {
		runDir, wtPath := setupRemoveRunRuntime(t, "tmux", "", "%7")
		res := runRemovePaneCase(t, runDir, func(deps *removeDeps) {
			deps.tmuxInspect = func(string) (router.TmuxPaneMeta, bool) {
				return router.TmuxPaneMeta{PaneID: "%7", SwarmOwner: "swarm:other-run:impl-1", CurrentPath: wtPath}, true
			}
		})
		if hasEvent(res, "tmux:") {
			t.Fatal("closed despite foreign swarm owner with matching cwd")
		}
		if len(res.warnings) == 0 {
			t.Fatal("expected warning")
		}
	})

	t.Run("non-isolated worktree", func(t *testing.T) {
		runDir2, _ := setupRemoveRunRuntime(t, "tmux", "", "%7")
		plan2, _ := store.LoadPlan(runDir2)
		// member worktree == project dir: not isolated, cwd proof impossible
		_, err := store.UpdateRoster(runDir2, func(r *store.Roster) error {
			for i := range r.Members {
				if r.Members[i].ID == "impl-1" {
					r.Members[i].WorktreePath = plan2.ProjectDir
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		res := runRemovePaneCase(t, runDir2, func(deps *removeDeps) {
			deps.tmuxInspect = func(string) (router.TmuxPaneMeta, bool) {
				return router.TmuxPaneMeta{PaneID: "%7", CurrentPath: plan2.ProjectDir}, true
			}
		})
		if hasEvent(res, "tmux:") {
			t.Fatal("closed in non-isolated worktree via cwd-only proof")
		}
	})
}

func TestRemovePaneTmuxProvenClose(t *testing.T) {
	cases := []struct {
		name  string
		metaF func(wtPath, runID string) router.TmuxPaneMeta
	}{
		{"current path under worktree", func(wtPath, runID string) router.TmuxPaneMeta {
			return router.TmuxPaneMeta{PaneID: "%7", CurrentPath: wtPath + "/deep"}
		}},
		{"start path under worktree", func(wtPath, runID string) router.TmuxPaneMeta {
			return router.TmuxPaneMeta{PaneID: "%7", StartPath: wtPath}
		}},
		{"swarm owner tag", func(wtPath, runID string) router.TmuxPaneMeta {
			return router.TmuxPaneMeta{PaneID: "%7", SwarmOwner: "swarm:" + runID + ":impl-1"}
		}},
		{"title owner tag", func(wtPath, runID string) router.TmuxPaneMeta {
			return router.TmuxPaneMeta{PaneID: "%7", Title: "swarm:" + runID + ":impl-1"}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			runDir, wtPath := setupRemoveRunRuntime(t, "tmux", "", "%7")
			plan, _ := store.LoadPlan(runDir)
			if err := os.MkdirAll(wtPath+"/deep", 0o755); err != nil {
				t.Fatal(err)
			}
			meta := tc.metaF(wtPath, plan.RunID)
			res := runRemovePaneCase(t, runDir, func(deps *removeDeps) {
				deps.tmuxInspect = func(string) (router.TmuxPaneMeta, bool) { return meta, true }
			})
			if res.err != nil {
				t.Fatal(res.err)
			}
			if !hasEvent(res, "tmux:%7") {
				t.Fatalf("proven pane not closed: %v warnings %v", res.events, res.warnings)
			}
			if joined := strings.Join(res.events, "|"); !strings.HasPrefix(joined, "tmux:%7|git") {
				t.Fatalf("pane close must precede git remove: %v", res.events)
			}
		})
	}
}
