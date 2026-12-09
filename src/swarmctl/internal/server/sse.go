package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"agent-swarm/swarmctl/internal/store"
)

// fileSig captures modtime+size so roster/plan edits are detected even
// when no new posts arrive.
func fileSig(path string) string {
	st, err := os.Stat(path)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%d:%d", st.ModTime().UnixNano(), st.Size())
}

func (s *Server) serverPayload() map[string]any {
	return map[string]any{
		"runtime":         s.runtime,
		"t3_push_enabled": s.t3PushEnabled,
		"url":             fmt.Sprintf("http://127.0.0.1:%d", s.port),
	}
}

// handleEvents streams SSE: new posts + roster/plan/graph snapshots,
// heartbeat every 15s, file polling every 250ms, instant wake on in-process
// writes via the subscriber hub.
func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeJSON(w, 500, map[string]any{"error": "streaming unsupported"})
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(200)
	fmt.Fprint(w, ": connected\n\n")
	flusher.Flush()

	planPath := filepath.Join(s.runDir, "plan.json")
	rosterPath := filepath.Join(s.runDir, "roster.json")

	var lastSeq int64
	provided := false
	if leid := r.Header.Get("Last-Event-ID"); leid != "" {
		if n, err := strconv.ParseInt(leid, 10, 64); err == nil && n >= 0 {
			lastSeq = n
			provided = true
		}
	} else if q := r.URL.Query().Get("last_seq"); q != "" {
		if n, err := strconv.ParseInt(q, 10, 64); err == nil && n >= 0 {
			lastSeq = n
			provided = true
		}
	}
	lastPlanSig := fileSig(planPath)
	lastRosterSig := fileSig(rosterPath)
	if !provided {
		// fresh subscriber (e.g. right after GET /api/state): don't replay history
		lastSeq = store.LatestSeq(s.runDir)
	}

	poll := time.NewTicker(250 * time.Millisecond)
	defer poll.Stop()
	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()

	sub := s.subscribe()
	defer s.unsubscribe(sub)

	sendUpdate := func(force bool) {
		posts, err := store.ReadPosts(s.runDir, store.ReadFilter{Since: lastSeq})
		if err != nil {
			return
		}
		planSig := fileSig(planPath)
		rosterSig := fileSig(rosterPath)
		changed := len(posts) > 0 || planSig != lastPlanSig || rosterSig != lastRosterSig
		if !force && !changed {
			return
		}
		if planSig != lastPlanSig || rosterSig != lastRosterSig {
			s.touch()
		}
		lastPlanSig = planSig
		lastRosterSig = rosterSig

		roster, _ := store.LoadRoster(s.runDir)
		if roster == nil {
			roster = &store.Roster{Members: []store.Member{}}
		}
		plan, _ := store.LoadPlan(s.runDir)
		allPosts, _ := store.ReadPosts(s.runDir, store.ReadFilter{})
		graph := store.BuildGraph(roster, allPosts)
		for _, p := range posts {
			if p.Seq > lastSeq {
				lastSeq = p.Seq
			}
		}
		if posts == nil {
			posts = []store.Post{}
		}
		payload := map[string]any{
			"posts":  posts,
			"roster": roster,
			"plan":   plan,
			"graph":  graph,
			"server": s.serverPayload(),
		}
		data, err := json.Marshal(payload)
		if err != nil {
			return
		}
		fmt.Fprintf(w, "id: %d\nevent: update\ndata: %s\n\n", lastSeq, data)
		flusher.Flush()
	}

	// Every connect/reconnect gets a complete initial snapshot. This closes
	// the race between GET /api/state and subscribing, and synchronizes roster
	// changes after reconnect even when there are no new posts.
	sendUpdate(true)

	for {
		select {
		case <-r.Context().Done():
			return
		case <-s.stopCh:
			return
		case <-sub:
			sendUpdate(false)
		case <-poll.C:
			sendUpdate(false)
		case <-heartbeat.C:
			fmt.Fprintf(w, "event: heartbeat\ndata: {\"ts\":%q}\n\n", time.Now().UTC().Format(time.RFC3339))
			flusher.Flush()
		}
	}
}
