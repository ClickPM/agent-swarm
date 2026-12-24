package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"agent-swarm/swarmctl/internal/store"
)

func populatedTUIModel(t *testing.T) model {
	t.Helper()
	t.Setenv("SWARM_HOME", t.TempDir())
	runDir, _, err := store.InitRun(store.InitOptions{
		ProjectDir: t.TempDir(), Title: "TUI Test Swarm", Runtime: "standalone", T3Mode: "wave",
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.UpdateRoster(runDir, func(roster *store.Roster) error {
		roster.Members = append(roster.Members,
			store.Member{ID: "impl-1", RoleGroup: "implementer", InstanceIndex: 1, Agent: "codex", Status: "working", Round: 1},
			store.Member{ID: "impl-2", RoleGroup: "implementer", InstanceIndex: 2, Agent: "pi", Status: "done", Round: 1},
			store.Member{ID: "verifier-1", RoleGroup: "verifier", InstanceIndex: 1, Agent: "claude", Status: "blocked", Round: 1},
		)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, post := range []store.PostInput{
		{From: "coordinator", To: []string{"all"}, Tag: "broadcast", Body: "Sticky TUI broadcast marker"},
		{From: "impl-1", To: []string{"coordinator"}, Tag: "result", Body: "TUI result marker"},
	} {
		if _, err := store.AppendPost(runDir, post); err != nil {
			t.Fatal(err)
		}
	}
	m := initialModel(runDir)
	m.reload()
	return m
}

func keyMsg(key string) tea.KeyMsg {
	switch key {
	case "tab":
		return tea.KeyMsg{Type: tea.KeyTab}
	case "esc":
		return tea.KeyMsg{Type: tea.KeyEsc}
	case "enter":
		return tea.KeyMsg{Type: tea.KeyEnter}
	default:
		return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(key)}
	}
}

func updateModel(t *testing.T, m model, msg tea.Msg) model {
	t.Helper()
	next, _ := m.Update(msg)
	model, ok := next.(model)
	if !ok {
		t.Fatalf("Update returned %T, want tui.model", next)
	}
	return model
}

func TestTUIViewNarrowAndWide(t *testing.T) {
	for _, tc := range []struct {
		name   string
		width  int
		height int
	}{
		{name: "narrow", width: 68, height: 24},
		{name: "wide", width: 140, height: 40},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := updateModel(t, populatedTUIModel(t), tea.WindowSizeMsg{Width: tc.width, Height: tc.height})
			view := m.View()
			if strings.TrimSpace(view) == "" {
				t.Fatal("View rendered empty output")
			}
			for _, want := range []string{"TUI Test Swarm", "Sticky TUI broadcast marker", "ROSTER", "POSTS"} {
				if !strings.Contains(view, want) {
					t.Fatalf("View missing %q:\n%s", want, view)
				}
			}
			if tc.name == "wide" {
				for _, group := range []string{"coordinator", "implementer", "verifier"} {
					if !strings.Contains(view, group) {
						t.Fatalf("wide View missing role group %q:\n%s", group, view)
					}
				}
			}
		})
	}
}

func TestTUIKeyNavigationFiltersGraphAndModals(t *testing.T) {
	m := updateModel(t, populatedTUIModel(t), tea.WindowSizeMsg{Width: 120, Height: 36})
	if m.pane != 0 || !m.follow {
		t.Fatalf("unexpected initial state: pane=%d follow=%v", m.pane, m.follow)
	}

	m = updateModel(t, m, keyMsg("tab"))
	if m.pane != 1 {
		t.Fatalf("Tab pane = %d, want 1", m.pane)
	}
	m = updateModel(t, m, keyMsg("j"))
	if m.postIdx != 1 || m.follow {
		t.Fatalf("j state: postIdx=%d follow=%v", m.postIdx, m.follow)
	}
	m = updateModel(t, m, keyMsg("k"))
	if m.postIdx != 0 {
		t.Fatalf("k postIdx = %d, want 0", m.postIdx)
	}
	m = updateModel(t, m, keyMsg("f"))
	if !m.follow {
		t.Fatal("f did not enable follow")
	}
	m = updateModel(t, m, keyMsg("p"))
	if m.filter != "coordinator" {
		t.Fatalf("p filter = %q, want coordinator", m.filter)
	}
	m = updateModel(t, m, keyMsg("esc"))
	if m.filter != "" || m.graphView {
		t.Fatalf("Esc state: filter=%q graph=%v", m.filter, m.graphView)
	}
	m = updateModel(t, m, keyMsg("g"))
	if !m.graphView || !strings.Contains(m.View(), "GRAPH") {
		t.Fatal("g did not open graph view")
	}
	m = updateModel(t, m, keyMsg("esc"))
	if m.graphView {
		t.Fatal("Esc did not close graph view")
	}
	m = updateModel(t, m, keyMsg("b"))
	if m.modal != "broadcast" || !strings.Contains(m.View(), "[broadcast") {
		t.Fatalf("b modal = %q", m.modal)
	}
	m = updateModel(t, m, keyMsg("esc"))
	if m.modal != "" {
		t.Fatal("Esc did not close broadcast modal")
	}
	m = updateModel(t, m, keyMsg("m"))
	if m.modal != "direct" || m.modalTo != "coordinator" {
		t.Fatalf("m modal = %q target=%q", m.modal, m.modalTo)
	}
	m = updateModel(t, m, keyMsg("esc"))
	if m.modal != "" {
		t.Fatal("Esc did not close direct-message modal")
	}
}

func TestTUIMouseWheelAndClickNavigation(t *testing.T) {
	// Wide split layout: x < 31 is ROSTER, x >= 31 is POSTS.
	m := updateModel(t, populatedTUIModel(t), tea.WindowSizeMsg{Width: 140, Height: 40})
	if m.isStacked() {
		t.Fatal("expected wide split layout at 140x40")
	}

	// Wheel down over POSTS pane switches focus to posts, disables follow, and scrolls down.
	m = updateModel(t, m, tea.MouseMsg{X: 60, Y: 6, Button: tea.MouseButtonWheelDown, Action: tea.MouseActionPress})
	if m.pane != 1 || m.follow || m.postIdx != 1 {
		t.Fatalf("wheel down over posts: pane=%d follow=%v postIdx=%d, want 1/false/1", m.pane, m.follow, m.postIdx)
	}

	// Excess wheel downs clamp at the last post instead of overflowing.
	for i := 0; i < 10; i++ {
		m = updateModel(t, m, tea.MouseMsg{X: 60, Y: 6, Button: tea.MouseButtonWheelDown, Action: tea.MouseActionPress})
	}
	wantMax := len(m.visiblePosts()) - 1
	if m.postIdx != wantMax {
		t.Fatalf("clamped postIdx = %d, want %d", m.postIdx, wantMax)
	}

	// Single wheel up immediately moves back up by 1 (no stuck debt).
	m = updateModel(t, m, tea.MouseMsg{X: 60, Y: 6, Button: tea.MouseButtonWheelUp, Action: tea.MouseActionPress})
	if m.postIdx != wantMax-1 {
		t.Fatalf("wheel up after clamp: postIdx = %d, want %d", m.postIdx, wantMax-1)
	}

	// Wheel down over ROSTER pane switches focus to roster and moves cursor.
	m = updateModel(t, m, tea.MouseMsg{X: 10, Y: 6, Button: tea.MouseButtonWheelDown, Action: tea.MouseActionPress})
	if m.pane != 0 || m.cursor != 1 {
		t.Fatalf("wheel down over roster: pane=%d cursor=%d, want 0/1", m.pane, m.cursor)
	}

	// Left click on a post row selects it, clicking again expands it.
	m.postIdx = 0
	// header (1) + sticky broadcast (1) + "POSTS" (1) = row 3 is first post, row 5 is second post.
	m = updateModel(t, m, tea.MouseMsg{X: 50, Y: 5, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	if m.pane != 1 || m.postIdx != 1 {
		t.Fatalf("click second post: pane=%d postIdx=%d, want 1/1", m.pane, m.postIdx)
	}
	// Clicking the now-selected top post (row 3) toggles expand on it.
	m = updateModel(t, m, tea.MouseMsg{X: 50, Y: 3, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	posts := m.visiblePosts()
	seq := posts[len(posts)-1-m.postIdx].Seq
	if !m.expanded[seq] {
		t.Fatalf("expected second click to expand post #%d", seq)
	}

	// Narrow stacked layout routes upper clicks/wheels to ROSTER and lower to POSTS.
	narrow := updateModel(t, populatedTUIModel(t), tea.WindowSizeMsg{Width: 72, Height: 30})
	if !narrow.isStacked() {
		t.Fatal("expected stacked layout at 72x30")
	}
	narrow = updateModel(t, narrow, tea.MouseMsg{X: 20, Y: 20, Button: tea.MouseButtonWheelDown, Action: tea.MouseActionPress})
	if narrow.pane != 1 || narrow.postIdx != 1 {
		t.Fatalf("stacked wheel down over posts: pane=%d postIdx=%d, want 1/1", narrow.pane, narrow.postIdx)
	}
	narrow = updateModel(t, narrow, tea.MouseMsg{X: 20, Y: 3, Button: tea.MouseButtonWheelDown, Action: tea.MouseActionPress})
	if narrow.pane != 0 || narrow.cursor != 1 {
		t.Fatalf("stacked wheel down over roster: pane=%d cursor=%d, want 0/1", narrow.pane, narrow.cursor)
	}
}
