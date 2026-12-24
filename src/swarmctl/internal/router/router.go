package router

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"agent-swarm/swarmctl/internal/store"
)

type DeliveryResult struct {
	Mode    string   `json:"mode"`
	OK      bool     `json:"ok"`
	Targets []string `json:"targets"`
	Error   string   `json:"error"`
	Queued  bool     `json:"queued,omitempty"`
	Status  string   `json:"status,omitempty"`
}

func validWakeID(kind, id string) string {
	id = store.NormalizeID(id)
	if err := store.ValidateID(kind, id); err != nil {
		return "unknown"
	}
	return id
}

func wakeTargets(to []string) string {
	if len(to) == 0 {
		return "@unknown"
	}
	parts := make([]string, 0, len(to))
	for _, t := range to {
		parts = append(parts, "@"+validWakeID("target", t))
	}
	return strings.Join(parts, ",")
}

// WakeLine renders the single-line wake notice. It deliberately never
// interpolates post bodies and validates every structured identifier.
func WakeLine(post *store.Post, runID string) string {
	if post == nil {
		post = &store.Post{}
	}
	return WakeLineRange(runID, post.Seq, post.Seq, post.From, post.To)
}

// WakeLineRange renders a possibly coalesced wake notice in strictly safe ASCII.
func WakeLineRange(runID string, minSeq, maxSeq int64, from string, to []string) string {
	runID = validWakeID("run", runID)
	from = validWakeID("member", from)
	if minSeq > maxSeq {
		minSeq, maxSeq = maxSeq, minSeq
	}
	prev := minSeq - 1
	if prev < 0 {
		prev = 0
	}
	seqPart := fmt.Sprintf("#%d", minSeq)
	if minSeq < maxSeq {
		seqPart = fmt.Sprintf("#%d-#%d", minSeq, maxSeq)
	}
	return fmt.Sprintf("[SWARM run=%s %s from=@%s to=%s] Run: swarmctl read --run %s --since %d",
		runID, seqPart, from, wakeTargets(to), runID, prev)
}

// Router delivers posts to members across runtimes.
type Router struct {
	RunDir        string
	Runtime       string
	T3PushEnabled bool
	CoordThreadID string

	coalescer   *RexCoalescer
	retryOnBusy bool
	mu          sync.Mutex
	wakeHook    func()
}

func New(runDir, runtime string, t3Push bool, coordThreadID string) *Router {
	r := &Router{
		RunDir:        runDir,
		Runtime:       runtime,
		T3PushEnabled: t3Push,
		CoordThreadID: coordThreadID,
		coalescer:     NewRexCoalescer(),
	}
	return r
}

// SetRetryOnBusy enables deferred re-queuing when a target Rex block is
// transiently in OSC 7501 "working" state (used by long-lived board daemons).
func (r *Router) SetRetryOnBusy(enabled bool) {
	r.mu.Lock()
	r.retryOnBusy = enabled
	r.mu.Unlock()
	if r.coalescer != nil {
		r.coalescer.SetRetryOnBusy(enabled)
	}
}

func (r *Router) SetWakeHook(fn func()) { r.wakeHook = fn }

func (r *Router) Flush() error { return r.coalescer.FlushAll() }

func (r *Router) LastDeliveryErrors() map[string]string { return r.coalescer.LastErrors() }

// targetMembers resolves post targets to roster members.
func targetMembers(roster *store.Roster, to []string) []store.Member {
	if roster == nil {
		return nil
	}
	want := map[string]bool{}
	all := false
	for _, t := range to {
		t = store.NormalizeID(t)
		if t == "all" {
			all = true
		} else {
			want[t] = true
		}
	}
	out := []store.Member{}
	for _, m := range roster.Members {
		if m.Status == "killed" {
			continue
		}
		if all || want[m.ID] || want[m.RoleGroup] {
			out = append(out, m)
		}
	}
	return out
}

// Deliver routes a post: rex coalesced sends, tmux, T3 push. Returns merged result.
func (r *Router) Deliver(ctx context.Context, post *store.Post) DeliveryResult {
	res := DeliveryResult{Mode: "board_only", OK: true, Targets: []string{}, Status: "board_only"}
	if r.wakeHook != nil {
		r.wakeHook()
	}
	roster, err := store.LoadRoster(r.RunDir)
	if err != nil {
		roster = &store.Roster{Members: []store.Member{}}
	}
	members := targetMembers(roster, post.To)
	line := WakeLine(post, runIDFromDir(r))

	var errs []string
	targetSet := map[string]bool{}
	mode := ""

	if r.Runtime == "rex" {
		// dedupe rex block ids, never wake sender's own block
		senderBlock := ""
		senderID := store.NormalizeID(post.From)
		for _, m := range roster.Members {
			if m.ID == senderID {
				senderBlock = m.RexBlockID
			}
		}
		seen := map[string]bool{}
		enqueue := func(blockID string) {
			if blockID == "" || blockID == senderBlock || seen[blockID] {
				return
			}
			seen[blockID] = true
			if err := rexCheckBlockReady(blockID); err != nil {
				r.mu.Lock()
				retryBusy := r.retryOnBusy
				r.mu.Unlock()
				if !(retryBusy && errors.Is(err, ErrRexBlockBusy)) {
					errs = append(errs, err.Error())
					return
				}
			}
			targetSet[blockID] = true
			r.coalescer.EnqueuePost(blockID, runIDFromDir(r), post)
		}
		for _, m := range members {
			enqueue(m.RexBlockID)
		}
		// also wake the coordinator block when targeted, even if the roster
		// coordinator entry has no rex_block_id recorded
		toCoord := false
		for _, t := range post.To {
			nt := store.NormalizeID(t)
			if nt == "all" || nt == "coordinator" {
				toCoord = true
			}
		}
		if toCoord && store.NormalizeID(post.From) != "coordinator" {
			if plan, err := store.LoadPlan(r.RunDir); err == nil && plan.CoordBlockID != "" {
				enqueue(plan.CoordBlockID)
			}
		}
		if len(targetSet) > 0 {
			mode = "rex_send"
			res.Queued = true
			res.Status = "queued"
		}
	}

	if r.Runtime == "tmux" {
		seenPanes := map[string]bool{}
		panes := []string{}
		for _, m := range members {
			if m.TmuxPaneID == "" || m.ID == store.NormalizeID(post.From) || seenPanes[m.TmuxPaneID] {
				continue
			}
			seenPanes[m.TmuxPaneID] = true
			panes = append(panes, m.TmuxPaneID)
		}
		if len(panes) > 0 {
			if os.Getenv("SWARM_TMUX_ALLOW_SEND") != "1" {
				res.Mode = "board_only"
				res.OK = true
				res.Status = "board_only"
				res.Error = "tmux readiness cannot be confirmed; left on board"
			} else {
				for _, pane := range panes {
					if err := tmuxCheckPaneReady(pane); err != nil {
						errs = append(errs, err.Error())
						continue
					}
					targetSet[pane] = true
					mode = "tmux_send"
					if err := tmuxSend(pane, line); err != nil {
						errs = append(errs, err.Error())
					}
				}
			}
		}
	}

	if r.Runtime == "t3" && r.T3PushEnabled && r.CoordThreadID != "" {
		toCoord := false
		for _, t := range post.To {
			nt := store.NormalizeID(t)
			if nt == "coordinator" || nt == "all" {
				toCoord = true
			}
		}
		if toCoord && store.NormalizeID(post.From) == "human" && post.Tag == "broadcast" {
			targets := make([]string, len(post.To))
			for i, t := range post.To {
				targets[i] = "@" + store.NormalizeID(t)
			}
			msg := fmt.Sprintf("[Swarm Broadcast #%d from @%s -> %s]\n%s\n\nRun: swarmctl read --run %s --since %d",
				post.Seq, post.From, strings.Join(targets, ","), post.Body, runIDFromDir(r), post.Seq-1)
			// report t3_push mode/targets even when the push itself fails
			targetSet[r.CoordThreadID] = true
			mode = "t3_push"
			if err := T3Push(ctx, r.CoordThreadID, msg); err != nil {
				errs = append(errs, "t3_push: "+err.Error())
			}
		}
	}

	targets := []string{}
	for t := range targetSet {
		targets = append(targets, t)
	}
	res.Targets = targets
	if mode != "" {
		res.Mode = mode
	}
	if len(errs) > 0 {
		res.OK = false
		res.Error = strings.Join(errs, "; ")
		if len(targetSet) == 0 {
			res.Mode = "board_only"
			res.Queued = false
			res.Status = "board_only"
		} else {
			res.Status = "failed"
		}
	} else if res.Mode != "board_only" && !res.Queued {
		res.Status = "delivered"
	} else if res.Mode == "board_only" {
		res.Status = "board_only"
	}
	return res
}

func runIDFromDir(r *Router) string {
	if p, err := store.LoadPlan(r.RunDir); err == nil {
		return p.RunID
	}
	return ""
}

// DeliverSync flushes coalescer after delivery (used by one-shot CLI posts).
func (r *Router) Close() error {
	if r.coalescer == nil {
		return nil
	}
	return r.coalescer.Close()
}

func (r *Router) DeliverSync(ctx context.Context, post *store.Post) DeliveryResult {
	res := r.Deliver(ctx, post)
	flushErr := r.Flush()
	res.Queued = false
	if flushErr != nil {
		res.OK = false
		res.Status = "failed"
		if res.Error == "" {
			res.Error = flushErr.Error()
		} else {
			res.Error += "; " + flushErr.Error()
		}
	} else if res.OK && res.Mode != "board_only" {
		res.Status = "delivered"
	}
	return res
}

// sleepHelper small testable delay
func sleep(d time.Duration) { time.Sleep(d) }
