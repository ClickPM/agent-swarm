package store

import (
	"testing"
	"time"
)

func TestListRunsFilteringAndOrder(t *testing.T) {
	home := t.TempDir()
	t.Setenv("SWARM_HOME", home)

	// Empty home returns empty slice without error.
	empty, err := ListRuns("", 0)
	if err != nil {
		t.Fatalf("ListRuns empty: %v", err)
	}
	if len(empty) != 0 {
		t.Fatalf("expected 0 runs, got %d", len(empty))
	}

	dir1, plan1, err := InitRun(InitOptions{
		ProjectDir: "/tmp/alpha", Title: "First run", Runtime: "rex",
	})
	if err != nil {
		t.Fatalf("InitRun 1: %v", err)
	}
	// Mark first run older and completed.
	if _, err := UpdatePlan(dir1, func(p *Plan) error {
		p.Status = "completed"
		p.CreatedAt = time.Now().UTC().Add(-2 * time.Hour).Format(time.RFC3339)
		return nil
	}); err != nil {
		t.Fatalf("UpdatePlan 1: %v", err)
	}

	dir2, plan2, err := InitRun(InitOptions{
		ProjectDir: "/tmp/beta", Title: "Second run", Runtime: "rex", CoordBlockID: "block:coord",
	})
	if err != nil {
		t.Fatalf("InitRun 2: %v", err)
	}
	if _, err := UpdateRoster(dir2, func(r *Roster) error {
		r.Members = append(r.Members, Member{
			ID: "impl-1", RoleGroup: "implementer", Status: "done",
		}, Member{
			ID: "ver-1", RoleGroup: "verifier", Status: "error",
		})
		return nil
	}); err != nil {
		t.Fatalf("UpdateRoster 2: %v", err)
	}

	all, err := ListRuns("all", 0)
	if err != nil {
		t.Fatalf("ListRuns all: %v", err)
	}
	if len(all) != 2 {
		t.Fatalf("expected 2 runs, got %d", len(all))
	}
	if all[0].RunID != plan2.RunID || !all[0].Latest {
		t.Fatalf("expected newest/latest %s first, got %+v", plan2.RunID, all[0])
	}
	if all[0].MemberCount != 3 || all[0].WorkingCount != 1 || all[0].DoneCount != 1 || all[0].ErrorCount != 1 {
		t.Fatalf("unexpected member counts: %+v", all[0])
	}
	if all[1].RunID != plan1.RunID || all[1].Latest {
		t.Fatalf("expected older %s second, got %+v", plan1.RunID, all[1])
	}

	active, err := ListRuns("active", 0)
	if err != nil {
		t.Fatalf("ListRuns active: %v", err)
	}
	if len(active) != 1 || active[0].RunID != plan2.RunID {
		t.Fatalf("expected only active run %s, got %+v", plan2.RunID, active)
	}

	limited, err := ListRuns("all", 1)
	if err != nil {
		t.Fatalf("ListRuns limit: %v", err)
	}
	if len(limited) != 1 || limited[0].RunID != plan2.RunID {
		t.Fatalf("expected limit 1 to return %s, got %+v", plan2.RunID, limited)
	}
}
