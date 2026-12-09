package worktree

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agent-swarm/swarmctl/internal/store"
)

func TestWave4LandingCheckDetachedHeadUsesLiveOID(t *testing.T) {
	runDir, project, _ := newWorktreeRun(t)
	created, err := Create(CreateOpts{RunDir: runDir, MemberID: "impl-1"})
	if err != nil {
		t.Fatal(err)
	}
	runGit(t, created.WorktreePath, "checkout", "--detach", "-q")
	// Move the base forward after the worker branch was created.
	if err := os.WriteFile(filepath.Join(project, "base-forward.txt"), []byte("base\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, project, "add", "base-forward.txt")
	runGit(t, project, "commit", "-q", "-m", "base forward")

	report, err := LandingCheck(runDir, "impl-1", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Items) != 1 {
		t.Fatalf("items = %+v", report.Items)
	}
	item := report.Items[0]
	head := runGit(t, created.WorktreePath, "rev-parse", "HEAD")
	if item.Branch != "(detached)" || item.HeadSHA != head {
		t.Fatalf("detached audit branch=%q head=%q, want detached/%s: %+v", item.Branch, item.HeadSHA, head, item)
	}
	if len(item.Errors) != 0 {
		t.Fatalf("unexpected errors: %+v", item.Errors)
	}
}

func TestWave4LandingCheckRenamePorcelainZParsing(t *testing.T) {
	runDir, _, _ := newWorktreeRun(t)
	created, err := Create(CreateOpts{RunDir: runDir, MemberID: "impl-1"})
	if err != nil {
		t.Fatal(err)
	}
	runGit(t, created.WorktreePath, "mv", "tracked.txt", "renamed.txt")
	report, err := LandingCheck(runDir, "impl-1", "")
	if err != nil {
		t.Fatal(err)
	}
	item := report.Items[0]
	if len(item.DirtyModified) != 1 || item.DirtyModified[0] != "tracked.txt -> renamed.txt" {
		t.Fatalf("rename dirty entries = %#v, item %+v", item.DirtyModified, item)
	}
	if len(item.Untracked) != 0 {
		t.Fatalf("rename leaked untracked entries: %#v", item.Untracked)
	}
}

func TestWave4LandingCheckFailClosedMissingAndMergeConflict(t *testing.T) {
	runDir, project, _ := newWorktreeRun(t)
	created, err := Create(CreateOpts{RunDir: runDir, MemberID: "impl-1"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(created.WorktreePath); err != nil {
		t.Fatal(err)
	}
	report, err := LandingCheck(runDir, "impl-1", "")
	if err != nil {
		t.Fatal(err)
	}
	item := report.Items[0]
	if !item.WorktreeMissing || item.Clean || item.MergeClean || len(item.Errors) == 0 {
		t.Fatalf("missing worktree was not fail-closed: %+v", item)
	}

	// Recreate and make divergent conflicting commits.
	if err := os.RemoveAll(created.WorktreePath); err != nil {
		t.Fatal(err)
	}
	runGit(t, project, "worktree", "prune")
	created, err = Create(CreateOpts{RunDir: runDir, MemberID: "impl-1", Branch: "swarm/conflict-test"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, "tracked.txt"), []byte("base version\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, project, "add", "tracked.txt")
	runGit(t, project, "commit", "-q", "-m", "base conflict")
	if err := os.WriteFile(filepath.Join(created.WorktreePath, "tracked.txt"), []byte("worker version\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, created.WorktreePath, "add", "tracked.txt")
	runGit(t, created.WorktreePath, "commit", "-q", "-m", "worker conflict")
	report, err = LandingCheck(runDir, "impl-1", "")
	if err != nil {
		t.Fatal(err)
	}
	item = report.Items[0]
	if item.MergeClean || item.Clean {
		t.Fatalf("conflicting merge reported clean: %+v", item)
	}
	if len(item.MergeConflicts) == 0 && len(item.Errors) == 0 {
		t.Fatalf("conflict failure was not surfaced: %+v", item)
	}
}

func TestWave4LeadingDashRefsRejected(t *testing.T) {
	runDir, _, _ := newWorktreeRun(t)
	if _, err := Create(CreateOpts{RunDir: runDir, MemberID: "impl-1", BaseRef: "--help"}); err == nil {
		t.Fatal("leading-dash create base accepted")
	}
	if _, err := LandingCheck(runDir, "", "--help"); err == nil {
		t.Fatal("leading-dash landing base accepted")
	}
}

func TestWave4RemoveFailClosedOnStatusError(t *testing.T) {
	runDir, _, _ := newWorktreeRun(t)
	created, err := Create(CreateOpts{RunDir: runDir, MemberID: "impl-1"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(created.WorktreePath, ".git")); err != nil {
		t.Fatal(err)
	}
	if err := Remove(runDir, "impl-1", false); err == nil || !strings.Contains(err.Error(), "cannot verify") {
		t.Fatalf("Remove with broken git status = %v, want fail-closed error", err)
	}
}

func TestWave4ScanTargetsMergesOrphanIntoRosterMember(t *testing.T) {
	runDir, _, plan := newWorktreeRun(t)
	if _, err := store.UpdateRoster(runDir, func(r *store.Roster) error {
		r.Members = append(r.Members, store.Member{ID: "orphan-1", RoleGroup: "orphan-1", InstanceIndex: 1})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	orphan := store.WorktreePath(plan.ProjectSlug, plan.RunID, "orphan-1")
	if err := os.MkdirAll(orphan, 0o755); err != nil {
		t.Fatal(err)
	}
	roster, err := store.LoadRoster(runDir)
	if err != nil {
		t.Fatal(err)
	}
	targets, _, err := scanTargets(plan, roster)
	if err != nil {
		t.Fatal(err)
	}
	if len(targets) != 1 {
		t.Fatalf("scan targets = %+v, want one merged target", targets)
	}
	if targets[0].WorktreePath != orphan || targets[0].Branch == "" {
		t.Fatalf("orphan was not merged into roster target: %+v", targets[0])
	}
}
