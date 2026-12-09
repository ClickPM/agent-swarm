package tui

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"agent-swarm/swarmctl/internal/store"
)

var ansiRE = regexp.MustCompile(`\x1b\[[0-9;]*m`)

func plain(s string) string { return ansiRE.ReplaceAllString(s, "") }

func TestResponsiveStackedAspectAndWidthRules(t *testing.T) {
	for _, tc := range []struct {
		w, h  int
		want  bool
		label string
	}{
		{88, 50, true, "88x50 stacked"},
		{120, 40, false, "120x40 split"},
		{100, 50, true, "100x50 stacked"},
		{89, 30, true, "89x30 stacked"},
	} {
		m := updateModel(t, model{}, tea.WindowSizeMsg{Width: tc.w, Height: tc.h})
		if got := m.isStacked(); got != tc.want {
			t.Fatalf("%s: isStacked=%v, want %v", tc.label, got, tc.want)
		}
	}
}

func TestResponsiveStackedHysteresisAcrossResize(t *testing.T) {
	m := updateModel(t, model{}, tea.WindowSizeMsg{Width: 88, Height: 50})
	if !m.isStacked() {
		t.Fatal("initial 88x50 did not enter stacked")
	}
	for _, size := range [][2]int{{94, 50}, {98, 50}} {
		m = updateModel(t, m, tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		if !m.isStacked() {
			t.Fatalf("%dx%d exited stacked inside hysteresis dead zone", size[0], size[1])
		}
	}
	m = updateModel(t, m, tea.WindowSizeMsg{Width: 98, Height: 40})
	if m.isStacked() {
		t.Fatal("98x40 did not exit stacked past both strict thresholds")
	}
	m = updateModel(t, m, tea.WindowSizeMsg{Width: 94, Height: 40})
	if m.isStacked() {
		t.Fatal("94x40 re-entered stacked inside hysteresis dead zone")
	}
	m = updateModel(t, m, tea.WindowSizeMsg{Width: 89, Height: 40})
	if !m.isStacked() {
		t.Fatal("89x40 did not re-enter stacked below width threshold")
	}
}

func TestResponsiveLayoutOverrideKeyCycles(t *testing.T) {
	m := updateModel(t, model{}, tea.WindowSizeMsg{Width: 140, Height: 40})
	if m.layoutOverride != "" || m.isStacked() {
		t.Fatalf("initial override=%q stacked=%v", m.layoutOverride, m.isStacked())
	}
	m = updateModel(t, m, keyMsg("L"))
	if m.layoutOverride != "stacked" || !m.isStacked() {
		t.Fatalf("first L override=%q stacked=%v", m.layoutOverride, m.isStacked())
	}
	m = updateModel(t, m, keyMsg("L"))
	if m.layoutOverride != "split" || m.isStacked() {
		t.Fatalf("second L override=%q stacked=%v", m.layoutOverride, m.isStacked())
	}
	m = updateModel(t, m, keyMsg("L"))
	if m.layoutOverride != "" {
		t.Fatalf("third L override=%q, want auto", m.layoutOverride)
	}
}

func TestResponsiveRosterCompactSingleColumn(t *testing.T) {
	m := model{roster: &store.Roster{Members: []store.Member{
		{ID: "coord", RoleGroup: "coordinator", Status: "working", Round: 2, LastSeq: 21},
		{ID: "alpha", RoleGroup: "implementer", Status: "blocked", Round: 1, LastSeq: 16, Branch: "swarm/alpha"},
		{ID: "beta", RoleGroup: "verifier", Status: "waiting", Round: 1, LastSeq: 20},
	}}}
	out := m.rosterCompact(80, 5)
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if len(lines) != 4 {
		t.Fatalf("single-column roster lines=%d, want header+3:\n%s", len(lines), plain(out))
	}
	text := plain(out)
	if !strings.Contains(text, "ROSTER") || !strings.Contains(text, "▌") {
		t.Fatalf("single-column roster missing header or group color bar:\n%s", text)
	}
	for _, group := range []string{"coordinator\n", "implementer\n", "verifier\n"} {
		if strings.Contains(text, group) {
			t.Fatalf("single-column roster emitted group heading %q:\n%s", group, text)
		}
	}
	for _, want := range []string{"@coord", "r2 #21", "working", "@alpha", "r1 #16", "blocked", "⎇ swarm/alpha", "@beta", "r1 #20"} {
		if !strings.Contains(text, want) {
			t.Fatalf("single-column roster missing %q:\n%s", want, text)
		}
	}
}

func TestResponsiveRosterCompactGridPacksBlockedFirst(t *testing.T) {
	members := []store.Member{
		{ID: "bad-blocked", RoleGroup: "implementer", Status: "blocked", Round: 1, LastSeq: 91},
		{ID: "bad-error", RoleGroup: "verifier", Status: "error", Round: 1, LastSeq: 92},
	}
	for i := 1; i <= 11; i++ {
		members = append(members, store.Member{ID: fmt.Sprintf("worker-%02d", i), RoleGroup: "implementer", InstanceIndex: i, Status: "working", Round: 1, LastSeq: int64(i)})
	}
	m := model{roster: &store.Roster{Members: members}}
	out := m.rosterCompact(100, 4) // avail 3 rows, width 100 => 4 columns
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if len(lines) != 4 {
		t.Fatalf("grid roster lines=%d, want header+3 rows:\n%s", len(lines), plain(out))
	}
	first := plain(lines[1])
	if !strings.Contains(first, "@bad-blocked") || !strings.Contains(first, "@bad-error") {
		t.Fatalf("blocked/error members were not packed on first row:\n%s", plain(out))
	}
	if !strings.Contains(plain(lines[1]), "@worker-") {
		t.Fatalf("grid did not pack multiple columns on first row:\n%s", plain(out))
	}
	for i, line := range lines[1:] {
		if w := lipgloss.Width(line); w > 100 {
			t.Fatalf("grid row %d width=%d exceeds 100: %q", i+1, w, line)
		}
	}
	firstRunes := []rune(first)
	for _, boundary := range []int{23, 47, 71} {
		if len(firstRunes) <= boundary || firstRunes[boundary] != ' ' {
			t.Fatalf("grid cells are not whitespace-separated at column %d: %q", boundary, first)
		}
	}
	if strings.Contains(plain(out), "@worker-11") {
		t.Fatalf("over-capacity member should have been truncated:\n%s", plain(out))
	}
}

func TestResponsiveStackedHeaderSingleLineAndFooterRedactedServer(t *testing.T) {
	m := populatedTUIModel(t)
	m.width = 80
	m.height = 30
	m.server = &store.ServerInfo{Host: "127.0.0.1", Port: 43123, URL: "http://127.0.0.1:43123/?run=x&token=secret-token", Token: "secret-token"}
	if m.plan != nil {
		m.plan.Goal.Title = "A very long swarm board title that must be truncated before styling"
	}
	if !m.isStacked() {
		t.Fatal("80x30 unexpectedly not stacked")
	}
	view := m.View()
	header := strings.SplitN(view, "\n", 2)[0]
	if lipgloss.Width(header) > m.width {
		t.Fatalf("stacked header width=%d exceeds %d: %q", lipgloss.Width(header), m.width, header)
	}
	if strings.Contains(header, "http://") {
		t.Fatalf("stacked header still contains server address: %q", plain(header))
	}
	text := plain(view)
	if !strings.Contains(text, "http://127.0.0.1:43123") {
		t.Fatalf("stacked footer missing redacted server address:\n%s", text)
	}
	if strings.Contains(text, "secret-token") || strings.Contains(text, "?token=") {
		t.Fatalf("stacked footer leaked token/URL credential:\n%s", text)
	}
	if !strings.Contains(text, "L layout") {
		t.Fatalf("footer missing layout key hint:\n%s", text)
	}
}

func rosterMemberIDs(members []store.Member) []string {
	ids := make([]string, len(members))
	for i, mem := range members {
		ids[i] = mem.ID
	}
	return ids
}

func assertSameIDs(t *testing.T, got, want []string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("ids=%v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("ids=%v, want %v", got, want)
		}
	}
}

func directTargetForModel(t *testing.T, m model) string {
	t.Helper()
	next, _ := m.Update(keyMsg("m"))
	withModal, ok := next.(model)
	if !ok {
		t.Fatalf("m action returned %T", next)
	}
	return withModal.modalTo
}

func TestResponsiveCompactRosterSelectionVisibility(t *testing.T) {
	current := model{width: 60, height: 14, roster: &store.Roster{Members: []store.Member{
		{ID: "a", RoleGroup: "implementer", Status: "working"},
		{ID: "b", RoleGroup: "implementer", Status: "working"},
		{ID: "c", RoleGroup: "implementer", Status: "working"},
		{ID: "d", RoleGroup: "implementer", Status: "working"},
		{ID: "e", RoleGroup: "implementer", Status: "working"},
	}}}
	for i := 0; i < 4; i++ {
		current = updateModel(t, current, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("j")})
	}
	roster := current.rosterCompact(60, 3)
	target := directTargetForModel(t, current)
	if target != "e" {
		t.Fatalf("m selected @%s after four j presses, want @e", target)
	}
	if !strings.Contains(roster, "@e ") {
		t.Fatalf("rosterCompact(60,3) does not visibly render @e after four j presses: %q", roster)
	}
	if !strings.Contains(current.View(), "@e ") {
		t.Fatalf("View does not visibly render @e after four j presses: %q", current.View())
	}
	for step := 0; step < 4; step++ {
		current = updateModel(t, current, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("k")})
		target = directTargetForModel(t, current)
		if target == "" {
			t.Fatalf("m produced no target at step %d", step)
		}
		visible := current.rosterCompact(60, 3)
		if !strings.Contains(visible, "@"+target+" ") {
			t.Fatalf("step %d target @%s is not visible in rosterCompact(60,3): %q", step, target, visible)
		}
	}
	if target != "a" {
		t.Fatalf("pressing k back to the top selected @%s, want @a", target)
	}
}

func TestResponsiveCompactRosterOrderMatchesNavigationAndActions(t *testing.T) {
	newModel := func() model {
		return model{width: 60, height: 14, roster: &store.Roster{Members: []store.Member{
			{ID: "coordinator", RoleGroup: "coordinator", Status: "working", LastSeq: 1},
			{ID: "impl-1", RoleGroup: "implementer", InstanceIndex: 1, Status: "working", LastSeq: 2},
			{ID: "impl-2", RoleGroup: "implementer", InstanceIndex: 2, Status: "working", LastSeq: 3},
			{ID: "verif-1", RoleGroup: "verifier", InstanceIndex: 1, Status: "blocked", LastSeq: 4},
			{ID: "test-1", RoleGroup: "tester", InstanceIndex: 1, Status: "error", LastSeq: 5},
		}}}
	}
	want := []string{"verif-1", "test-1", "coordinator", "impl-1", "impl-2"}

	for _, tc := range []struct {
		name       string
		rosterW    int
		rosterH    int
		gridBranch bool
	}{
		{name: "single-column", rosterW: 60, rosterH: 6},
		{name: "grid", rosterW: 60, rosterH: 3, gridBranch: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := newModel()
			assertSameIDs(t, rosterMemberIDs(m.rosterMembers()), want)
			if !m.isStacked() {
				t.Fatal("60x14 model unexpectedly not stacked")
			}
			if tc.gridBranch && len(m.rosterMembers()) <= tc.rosterH-1 {
				t.Fatal("test does not exercise the grid branch")
			}
			if !tc.gridBranch && len(m.rosterMembers()) > tc.rosterH-1 {
				t.Fatal("test does not exercise the single-column branch")
			}

			for pos, wantID := range want {
				members := m.rosterMembers()
				if m.cursor != pos || members[m.cursor].ID != wantID {
					t.Fatalf("position %d cursor=%d id=%s, want %s (order %v)", pos, m.cursor, members[m.cursor].ID, wantID, rosterMemberIDs(members))
				}
				visible := m.rosterCompact(tc.rosterW, tc.rosterH)
				if !strings.Contains(visible, "@"+wantID) {
					t.Fatalf("position %d @%s not visible in rosterCompact(%d,%d): %q", pos, wantID, tc.rosterW, tc.rosterH, visible)
				}

				probe := m
				if got := directTargetForModel(t, probe); got != wantID {
					t.Fatalf("m target at position %d = @%s, want @%s", pos, got, wantID)
				}
				probe = updateModel(t, probe, keyMsg("p"))
				if probe.filter != wantID {
					t.Fatalf("p filter at position %d = @%s, want @%s", pos, probe.filter, wantID)
				}
				probe = m
				probe = updateModel(t, probe, keyMsg("enter"))
				if probe.filter != wantID {
					t.Fatalf("enter filter at position %d = @%s, want @%s", pos, probe.filter, wantID)
				}
				if pos < len(want)-1 {
					m = updateModel(t, m, keyMsg("j"))
				}
			}
			for pos := len(want) - 1; pos >= 0; pos-- {
				if got := m.rosterMembers()[m.cursor].ID; got != want[pos] {
					t.Fatalf("k traversal position %d id=%s, want %s", pos, got, want[pos])
				}
				if pos > 0 {
					m = updateModel(t, m, keyMsg("k"))
				}
			}
		})
	}

	full := newModel().rosterCompact(60, 6)
	text := plain(full)
	last := -1
	for _, id := range want {
		at := strings.Index(text, "@"+id)
		if at < 0 || at < last {
			t.Fatalf("single-column roster order mismatch for @%s in %q", id, text)
		}
		last = at
	}
}

func TestResponsiveCompactRosterNarrowSingleColScroll(t *testing.T) {
	m := model{width: 30, height: 14, roster: &store.Roster{Members: []store.Member{
		{ID: "a", RoleGroup: "implementer", Status: "working"},
		{ID: "b", RoleGroup: "implementer", Status: "working"},
		{ID: "c", RoleGroup: "implementer", Status: "working"},
		{ID: "d", RoleGroup: "implementer", Status: "working"},
		{ID: "e", RoleGroup: "implementer", Status: "working"},
	}}}
	for pos, want := range []string{"a", "b", "c", "d", "e"} {
		if got := m.rosterMembers()[m.cursor].ID; got != want {
			t.Fatalf("position %d id=%s, want %s", pos, got, want)
		}
		visible := m.rosterCompact(30, 3)
		if !strings.Contains(visible, "@"+want) {
			t.Fatalf("position %d @%s not visible in narrow one-column roster: %q", pos, want, visible)
		}
		if pos < 4 {
			m = updateModel(t, m, keyMsg("j"))
		}
	}
}

func TestResponsiveSplitModeOrderUnchangedAndLayoutToggle(t *testing.T) {
	m := model{roster: &store.Roster{Members: []store.Member{
		{ID: "coordinator", RoleGroup: "coordinator", Status: "working", LastSeq: 1},
		{ID: "impl-1", RoleGroup: "implementer", InstanceIndex: 1, Status: "working", LastSeq: 2},
		{ID: "impl-2", RoleGroup: "implementer", InstanceIndex: 2, Status: "working", LastSeq: 3},
		{ID: "verif-1", RoleGroup: "verifier", InstanceIndex: 1, Status: "blocked", LastSeq: 4},
	}}}
	for _, size := range [][2]int{{200, 50}, {120, 36}} {
		m.width, m.height = 0, 0
		m.layoutOverride = ""
		m.stacked = false
		m.cursor = 0
		m = updateModel(t, m, tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		if m.isStacked() {
			t.Fatalf("%dx%d unexpectedly stacked", size[0], size[1])
		}
		assertSameIDs(t, rosterMemberIDs(m.rosterMembers()), []string{"coordinator", "impl-1", "impl-2", "verif-1"})
		if got := directTargetForModel(t, m); got != "coordinator" {
			t.Fatalf("split m target at %dx%d = @%s, want @coordinator", size[0], size[1], got)
		}
		probe := updateModel(t, m, keyMsg("p"))
		if probe.filter != "coordinator" {
			t.Fatalf("split p filter at %dx%d = @%s, want @coordinator", size[0], size[1], probe.filter)
		}
	}

	m = updateModel(t, m, keyMsg("j"))
	m = updateModel(t, m, keyMsg("j"))
	selected := m.rosterMembers()[m.cursor].ID
	if selected != "impl-2" {
		t.Fatalf("test setup selected %q, want impl-2", selected)
	}
	m = updateModel(t, m, keyMsg("L"))
	if !m.isStacked() {
		t.Fatal("first L did not enter stacked override")
	}
	if got := m.rosterMembers()[m.cursor].ID; got != selected {
		t.Fatalf("split→stacked selection changed from %q to %q", selected, got)
	}
	m = updateModel(t, m, keyMsg("L"))
	if m.isStacked() {
		t.Fatal("second L did not enter split override")
	}
	if got := m.rosterMembers()[m.cursor].ID; got != selected {
		t.Fatalf("stacked→split selection changed from %q to %q", selected, got)
	}

	m.cursor = 3
	m.roster = &store.Roster{Members: m.roster.Members[:2]}
	m = updateModel(t, m, tea.WindowSizeMsg{Width: 120, Height: 36})
	if m.cursor != 1 {
		t.Fatalf("cursor after roster shrink = %d, want clamped to 1", m.cursor)
	}
}
