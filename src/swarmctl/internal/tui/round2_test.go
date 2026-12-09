package tui

import (
	"strings"
	"testing"

	"agent-swarm/swarmctl/internal/router"
)

func TestRound2DeliveryDoneQueuedIsHonest(t *testing.T) {
	m := model{}
	for _, delivery := range []router.DeliveryResult{
		{Mode: "rex_send", OK: true, Queued: true, Status: "queued"},
		{Mode: "rex_send", OK: true, Status: "queued"},
	} {
		next, _ := m.Update(deliveryDoneMsg{seq: 7, target: "impl-1", delivery: delivery})
		got := next.(model).statusMsg
		if !strings.HasPrefix(got, "queued #7 → impl-1 (rex_send)") {
			t.Fatalf("queued delivery displayed as %q, want queued not sent", got)
		}
		if strings.Contains(got, "sent") {
			t.Fatalf("queued delivery misleadingly says sent: %q", got)
		}
	}
	next, _ := m.Update(deliveryDoneMsg{seq: 8, target: "impl-1", delivery: router.DeliveryResult{Mode: "tmux_send", OK: true, Status: "delivered"}})
	if got := next.(model).statusMsg; !strings.HasPrefix(got, "sent #8") {
		t.Fatalf("synchronous delivery displayed as %q, want sent", got)
	}
}
