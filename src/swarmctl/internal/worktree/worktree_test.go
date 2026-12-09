package worktree

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"agent-swarm/swarmctl/internal/store"
)

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func newGitProject(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	runGit(t, dir, "init", "-q")
	runGit(t, dir, "config", "user.name", "Swarm Test")
	runGit(t, dir, "config", "user.email", "swarm-test@example.invalid")
	if err := os.WriteFile(filepath.Join(dir, "tracked.txt"), []byte("initial\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "add", "tracked.txt")
	runGit(t, dir, "commit", "-q", "-m", "initial")
	return dir
}

func newWorktreeRun(t *testing.T) (string, string, *store.Plan) {
	t.Helper()
	t.Setenv("SWARM_HOME", t.TempDir())
	project := newGitProject(t)
	runDir, plan, err := store.InitRun(store.InitOptions{
		ProjectDir: project, Title: "worktree test", Runtime: "standalone", T3Mode: "wave",
	})
	if err != nil {
		t.Fatalf("InitRun: %v", err)
	}
	return runDir, project, plan
}

func TestWorktreeLifecycleAndLandingCheck(t *testing.T) {
	runDir, _, plan := newWorktreeRun(t)
	created, err := Create(CreateOpts{RunDir: runDir, MemberID: "@impl-1"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if created.Branch != BranchName(plan.RunID, "impl-1") || created.Isolation != "worktree" {
		t.Fatalf("Create result = %+v", created)
	}
	if st, err := os.Stat(created.WorktreePath); err != nil || !st.IsDir() {
		t.Fatalf("worktree path not created: %v", err)
	}

	list, err := List(runDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Dirty || list[0].MemberID != "impl-1" {
		t.Fatalf("clean List = %+v", list)
	}

	if err := os.WriteFile(filepath.Join(created.WorktreePath, "tracked.txt"), []byte("modified\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	raw, err := gitRaw(created.WorktreePath, "status", "--porcelain")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(raw, " M tracked.txt") {
		t.Fatalf("porcelain lost leading-space status: %q", raw)
	}
	if err := os.WriteFile(filepath.Join(created.WorktreePath, "untracked.txt"), []byte("new\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	list, err = List(runDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || !list[0].Dirty {
		t.Fatalf("dirty List = %+v", list)
	}

	dirty, err := LandingCheck(runDir, "@impl-1", "")
	if err != nil {
		t.Fatal(err)
	}
	if dirty.Clean || len(dirty.Items) != 1 {
		t.Fatalf("dirty LandingCheck = %+v", dirty)
	}
	item := dirty.Items[0]
	if len(item.DirtyModified) != 1 || item.DirtyModified[0] != "tracked.txt" {
		t.Fatalf("dirty modified = %v", item.DirtyModified)
	}
	if len(item.Untracked) != 1 || item.Untracked[0] != "untracked.txt" {
		t.Fatalf("untracked = %v", item.Untracked)
	}

	runGit(t, created.WorktreePath, "add", "tracked.txt", "untracked.txt")
	runGit(t, created.WorktreePath, "commit", "-q", "-m", "worker changes")
	clean, err := LandingCheck(runDir, "impl-1", "")
	if err != nil {
		t.Fatal(err)
	}
	if !clean.Clean || !clean.Items[0].MergeClean || clean.Items[0].CommitsAhead != 1 {
		t.Fatalf("clean LandingCheck = %+v", clean)
	}

	if err := os.WriteFile(filepath.Join(created.WorktreePath, "tracked.txt"), []byte("dirty again\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Remove(runDir, "impl-1", false); err == nil {
		t.Fatal("dirty worktree removal succeeded without --force")
	}
	if _, err := os.Stat(created.WorktreePath); err != nil {
		t.Fatalf("worktree disappeared after refused removal: %v", err)
	}
	if err := Remove(runDir, "impl-1", true); err != nil {
		t.Fatalf("forced Remove: %v", err)
	}
	if _, err := os.Stat(created.WorktreePath); !os.IsNotExist(err) {
		t.Fatalf("worktree still exists after forced removal: %v", err)
	}
	list, err = List(runDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 0 {
		t.Fatalf("List after removal = %+v, want empty", list)
	}
}

func TestWorktreeRejectsMemberPathTraversal(t *testing.T) {
	runDir, _, _ := newWorktreeRun(t)
	for _, bad := range []string{"../escape", "nested/member", "..\\escape"} {
		if _, err := Create(CreateOpts{RunDir: runDir, MemberID: bad}); err == nil {
			t.Errorf("Create accepted member %q", bad)
		}
	}
}
