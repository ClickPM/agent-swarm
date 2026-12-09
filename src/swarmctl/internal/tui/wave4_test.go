package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"agent-swarm/swarmctl/internal/store"
)

func TestWave4TUIHeaderRedactsTokenAndSanitizesRenderedData(t *testing.T) {
	m := populatedTUIModel(t)
	m.width = 120
	m.height = 36
	m.server = &store.ServerInfo{Host: "127.0.0.1", Port: 43123, URL: "http://127.0.0.1:43123/?run=x&token=secret-token", Token: "secret-token"}
	if m.plan != nil {
		m.plan.Goal.Title = "Safe\x1b[31mTitle\x00"
	}
	m.err = "bad\x1b[32merror\x00"
	m.statusMsg = "status\x1b[0mok"
	view := m.View()
	if strings.Contains(view, "secret-token") || strings.Contains(view, "?token=") {
		t.Fatalf("TUI leaked server token/URL credential:\n%s", view)
	}
	if !strings.Contains(view, "http://127.0.0.1:43123") {
		t.Fatalf("TUI missing redacted host/port header:\n%s", view)
	}
	if strings.Contains(view, "\x00") {
		t.Fatal("TUI rendered NUL control character")
	}
	// The raw escape introducer from model data must not survive as part of the payload.
	if strings.Contains(view, "[31mTitle") || strings.Contains(view, "[32merror") {
		t.Fatalf("terminal escape payload survived rendering:\n%q", view)
	}
}

func TestWave4TUIModalEnterIsNonBlockingAndReportsDeliveryDone(t *testing.T) {
	m := populatedTUIModel(t)
	before := len(m.posts)
	m.width = 120
	m.height = 36
	m.modal = "broadcast"
	m.modalTo = "all"
	m.modalText = "wave4 async test"
	next, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	updated := next.(model)
	if cmd == nil {
		t.Fatal("modal Enter did not return an async tea.Cmd")
	}
	if updated.modal != "" || updated.statusMsg != "sending…" {
		t.Fatalf("modal did not close into sending state: modal=%q status=%q", updated.modal, updated.statusMsg)
	}
	msg := cmd()
	done, ok := msg.(deliveryDoneMsg)
	if !ok {
		t.Fatalf("async command returned %T, want deliveryDoneMsg", msg)
	}
	if done.err != nil {
		t.Fatalf("delivery command error: %v", done.err)
	}
	next, _ = updated.Update(done)
	updated = next.(model)
	if updated.err != "" || !strings.Contains(updated.statusMsg, "posted") {
		t.Fatalf("delivery completion state err=%q status=%q", updated.err, updated.statusMsg)
	}
	updated.reload()
	if len(updated.posts) != before+1 {
		t.Fatalf("posts before=%d after=%d, want one appended", before, len(updated.posts))
	}
}
