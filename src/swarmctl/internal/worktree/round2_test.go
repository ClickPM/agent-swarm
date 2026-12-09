package worktree

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agent-swarm/swarmctl/internal/store"
)

func TestRound2LandingCheckFailsClosedOnMalformedRoster(t *testing.T) {
	runDir, _, _ := newWorktreeRun(t)
	if err := os.WriteFile(filepath.Join(runDir, "roster.json"), []byte("{bad json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LandingCheck(runDir, "", ""); err == nil || !strings.Contains(err.Error(), "load roster") {
		t.Fatalf("malformed roster error = %v, want fail-closed load roster error", err)
	}
	if _, err := List(runDir); err == nil || !strings.Contains(err.Error(), "load roster") {
		t.Fatalf("List malformed roster error = %v", err)
	}
}

func TestRound2ScanTargetsPropagatesGitWorktreeListFailure(t *testing.T) {
	t.Setenv("SWARM_HOME", t.TempDir())
	project := t.TempDir() // deliberately not a git repository
	runDir, plan, err := store.InitRun(store.InitOptions{ProjectDir: project, Title: "not git", Runtime: "standalone", T3Mode: "wave"})
	if err != nil {
		t.Fatal(err)
	}
	_ = runDir
	if _, _, err := scanTargets(plan, nil); err == nil || !strings.Contains(err.Error(), "git worktree list") {
		t.Fatalf("scanTargets non-git error = %v, want git worktree list failure", err)
	}
}

func TestRound2LandingCheckRejectsEnclosingWorktreeSubdir(t *testing.T) {
	runDir, project, _ := newWorktreeRun(t)
	enclosed := filepath.Join(project, "nested-candidate")
	if err := os.Mkdir(enclosed, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := store.UpdateRoster(runDir, func(r *store.Roster) error {
		r.Members = append(r.Members, store.Member{ID: "impl-1", RoleGroup: "implementer", InstanceIndex: 1, WorktreePath: enclosed, Branch: "swarm/test/impl-1"})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	report, err := LandingCheck(runDir, "impl-1", "")
	if err != nil {
		t.Fatal(err)
	}
	if report.Clean || len(report.Items) != 1 {
		t.Fatalf("enclosing worktree report = %+v", report)
	}
	joined := strings.Join(report.Items[0].Errors, "\n")
	if !strings.Contains(joined, "inside enclosing worktree") {
		t.Fatalf("missing enclosing worktree error: %+v", report.Items[0].Errors)
	}
	if report.Items[0].MergeClean || report.Items[0].HeadSHA != "" {
		t.Fatalf("git audit ran on enclosing directory: %+v", report.Items[0])
	}
}

func TestRound2LandingCheckRejectsUnregisteredStandaloneGitRepo(t *testing.T) {
	runDir, _, plan := newWorktreeRun(t)
	orphan := store.WorktreePath(plan.ProjectSlug, plan.RunID, "impl-1")
	if err := os.MkdirAll(orphan, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(t, orphan, "init", "-q")
	runGit(t, orphan, "config", "user.name", "Swarm Test")
	runGit(t, orphan, "config", "user.email", "swarm-test@example.invalid")
	if err := os.WriteFile(filepath.Join(orphan, "standalone.txt"), []byte("standalone\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, orphan, "add", "standalone.txt")
	runGit(t, orphan, "commit", "-q", "-m", "standalone")

	report, err := LandingCheck(runDir, "impl-1", "")
	if err != nil {
		t.Fatal(err)
	}
	if report.Clean || len(report.Items) != 1 {
		t.Fatalf("standalone repo report = %+v", report)
	}
	joined := strings.Join(report.Items[0].Errors, "\n")
	if !strings.Contains(joined, "not a registered git worktree") {
		t.Fatalf("missing unregistered worktree error: %+v", report.Items[0].Errors)
	}
	if report.Items[0].MergeClean || report.Items[0].HeadSHA != "" {
		t.Fatalf("git audit ran on unregistered repository: %+v", report.Items[0])
	}
}
