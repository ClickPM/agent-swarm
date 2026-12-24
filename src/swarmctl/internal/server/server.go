package server

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"agent-swarm/swarmctl/internal/router"
	"agent-swarm/swarmctl/internal/store"
	"agent-swarm/swarmctl/internal/web"
)

type Server struct {
	runDir        string
	runID         string
	runtime       string
	t3PushEnabled bool
	coordThreadID string
	token         string
	port          int
	router        *router.Router

	mu           sync.Mutex
	lastActivity time.Time
	subs         map[chan struct{}]struct{}
	stopCh       chan struct{}
	stopOnce     sync.Once
	httpServer   *http.Server
	onReady      func(*store.ServerInfo)
}

func New(runDir, runtime string, t3PushEnabled bool, coordThreadID string) (*Server, error) {
	plan, err := store.LoadPlan(runDir)
	if err != nil {
		return nil, err
	}
	tok, err := genToken()
	if err != nil {
		return nil, err
	}
	s := &Server{
		runDir:        runDir,
		runID:         plan.RunID,
		runtime:       runtime,
		t3PushEnabled: t3PushEnabled,
		coordThreadID: coordThreadID,
		token:         tok,
		lastActivity:  time.Now(),
		subs:          make(map[chan struct{}]struct{}),
		stopCh:        make(chan struct{}),
	}
	s.router = router.New(runDir, runtime, t3PushEnabled, coordThreadID)
	s.router.SetRetryOnBusy(true)
	s.router.SetWakeHook(s.wake)
	return s, nil
}

func genToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func (s *Server) touch() {
	s.mu.Lock()
	s.lastActivity = time.Now()
	s.mu.Unlock()
}

// wake notifies ALL subscribed SSE clients (broadcast hub, no stolen signals).
func (s *Server) wake() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for ch := range s.subs {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

func (s *Server) subscribe() chan struct{} {
	ch := make(chan struct{}, 8)
	s.mu.Lock()
	s.subs[ch] = struct{}{}
	s.mu.Unlock()
	return ch
}

func (s *Server) unsubscribe(ch chan struct{}) {
	s.mu.Lock()
	delete(s.subs, ch)
	s.mu.Unlock()
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}

func (s *Server) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /", s.handleIndex)
	mux.HandleFunc("GET /api/health", s.withHeaderAuth(s.handleHealth))
	mux.HandleFunc("GET /api/state", s.withHeaderAuth(s.handleState))
	mux.HandleFunc("GET /api/events", s.withSSEAuth(s.handleEvents))
	mux.HandleFunc("POST /api/post", s.withHeaderAuth(s.handlePost))
	mux.HandleFunc("POST /api/broadcast", s.withHeaderAuth(s.handleBroadcast))
	mux.HandleFunc("POST /api/roster", s.withHeaderAuth(s.handleRoster))
	mux.HandleFunc("POST /api/rex/focus", s.withHeaderAuth(s.handleRexFocus))
	mux.HandleFunc("POST /api/internal/deliver", s.withHeaderAuth(s.handleInternalDeliver))
	mux.HandleFunc("POST /api/internal/shutdown", s.withHeaderAuth(s.handleShutdown))
	return s.securityMiddleware(mux)
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	body := map[string]any{
		"ok": true, "run_id": s.runID, "runtime": s.runtime, "t3_push_enabled": s.t3PushEnabled,
	}
	if errs := s.router.LastDeliveryErrors(); len(errs) > 0 {
		body["delivery_errors"] = errs
	}
	writeJSON(w, 200, body)
}

func (s *Server) buildState() (map[string]any, error) {
	plan, err := store.LoadPlan(s.runDir)
	if err != nil {
		return nil, err
	}
	roster, err := store.LoadRoster(s.runDir)
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	if roster == nil {
		roster = &store.Roster{Members: []store.Member{}}
	}
	posts, err := store.ReadPosts(s.runDir, store.ReadFilter{})
	if err != nil {
		return nil, err
	}
	graph := store.BuildGraph(roster, posts)
	return map[string]any{
		"plan":   plan,
		"roster": roster,
		"posts":  posts,
		"graph":  graph,
		"server": map[string]any{
			"runtime": s.runtime, "t3_push_enabled": s.t3PushEnabled,
			"url": fmt.Sprintf("http://127.0.0.1:%d", s.port),
		},
	}, nil
}

func (s *Server) handleState(w http.ResponseWriter, r *http.Request) {
	state, err := s.buildState()
	if err != nil {
		writeJSON(w, 500, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, 200, state)
}

type targetList []string

func (t *targetList) UnmarshalJSON(data []byte) error {
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" || trimmed == "null" {
		*t = nil
		return nil
	}
	if strings.HasPrefix(trimmed, `"`) {
		var raw string
		if err := json.Unmarshal(data, &raw); err != nil {
			return err
		}
		if raw == "" {
			*t = nil
			return nil
		}
		*t = []string{raw}
		return nil
	}
	if strings.HasPrefix(trimmed, `[`) {
		var elems []json.RawMessage
		if err := json.Unmarshal(data, &elems); err != nil {
			return err
		}
		if len(elems) == 0 {
			*t = nil
			return nil
		}
		out := make([]string, 0, len(elems))
		for _, elem := range elems {
			et := strings.TrimSpace(string(elem))
			if !strings.HasPrefix(et, `"`) {
				return errors.New("to must be a string or string array")
			}
			var sv string
			if err := json.Unmarshal(elem, &sv); err != nil {
				return err
			}
			out = append(out, sv)
		}
		*t = out
		return nil
	}
	return errors.New("to must be a string or string array")
}

type postRequest struct {
	From      string     `json:"from"`
	To        targetList `json:"to"`
	Channel   string     `json:"channel"`
	Tag       string     `json:"tag"`
	Body      string     `json:"body"`
	Sticky    bool       `json:"sticky"`
	NoDeliver bool       `json:"no_deliver"`
}

func decodePost(w http.ResponseWriter, r *http.Request, req *postRequest) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := json.NewDecoder(r.Body).Decode(req); err != nil {
		writeJSON(w, 400, map[string]any{"error": "invalid json: " + err.Error()})
		return false
	}
	if strings.TrimSpace(req.Body) == "" {
		writeJSON(w, 400, map[string]any{"error": "empty body"})
		return false
	}
	return true
}

func (s *Server) appendAndDeliver(r *http.Request, in store.PostInput, noDeliver bool) (map[string]any, int) {
	post, err := store.AppendPost(s.runDir, in)
	if err != nil {
		return map[string]any{"error": err.Error()}, 400
	}
	s.wake()
	out := map[string]any{"seq": post.Seq, "post": post}
	if !noDeliver {
		out["delivery"] = s.router.Deliver(r.Context(), post)
	}
	return out, 200
}

func (s *Server) handlePost(w http.ResponseWriter, r *http.Request) {
	var req postRequest
	if !decodePost(w, r, &req) {
		return
	}
	out, code := s.appendAndDeliver(r, store.PostInput{
		From: req.From, To: []string(req.To), Channel: req.Channel, Tag: req.Tag, Body: req.Body, Sticky: req.Sticky,
	}, req.NoDeliver)
	writeJSON(w, code, out)
}

func (s *Server) handleBroadcast(w http.ResponseWriter, r *http.Request) {
	var req postRequest
	if !decodePost(w, r, &req) {
		return
	}
	out, code := s.appendAndDeliver(r, store.PostInput{
		From: req.From, To: []string(req.To), Channel: "main", Tag: "broadcast", Body: req.Body, Sticky: true,
	}, req.NoDeliver)
	writeJSON(w, code, out)
}

func (s *Server) handleRoster(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var req struct {
		ID     string `json:"id"`
		Status string `json:"status"`
		Note   string `json:"note"`
		Round  *int   `json:"round"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, 400, map[string]any{"error": "invalid json"})
		return
	}
	id := store.NormalizeID(req.ID)
	var updated *store.Member
	found := false
	_, err := store.UpdateRoster(s.runDir, func(roster *store.Roster) error {
		for i := range roster.Members {
			if roster.Members[i].ID == id {
				m := &roster.Members[i]
				if req.Status != "" {
					m.Status = req.Status
				}
				if req.Note != "" {
					m.Note = req.Note
				}
				if req.Round != nil {
					m.Round = *req.Round
				}
				m.UpdatedAt = store.NowUTC()
				cp := *m
				updated = &cp
				found = true
			}
		}
		return nil
	})
	if err != nil {
		writeJSON(w, 500, map[string]any{"error": err.Error()})
		return
	}
	if !found {
		writeJSON(w, 404, map[string]any{"error": "member not found"})
		return
	}
	s.wake()
	writeJSON(w, 200, map[string]any{"ok": true, "member": updated})
}

func (s *Server) handleRexFocus(w http.ResponseWriter, r *http.Request) {
	if s.runtime != "rex" {
		writeJSON(w, 400, map[string]any{"error": "rex focus only available in rex runtime"})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var req struct {
		MemberID string `json:"member_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, 400, map[string]any{"error": "invalid json"})
		return
	}
	roster, err := store.LoadRoster(s.runDir)
	if err != nil {
		writeJSON(w, 500, map[string]any{"error": err.Error()})
		return
	}
	id := store.NormalizeID(req.MemberID)
	for _, m := range roster.Members {
		if m.ID == id {
			if m.RexWindowID == "" && m.RexBlockID == "" {
				writeJSON(w, 404, map[string]any{"error": "member has no rex pane"})
				return
			}
			if err := router.RexFocus(m.RexWindowID, m.RexBlockID); err != nil {
				writeJSON(w, 500, map[string]any{"error": err.Error()})
				return
			}
			writeJSON(w, 200, map[string]any{"ok": true})
			return
		}
	}
	writeJSON(w, 404, map[string]any{"error": "member not found"})
}

func (s *Server) handleInternalDeliver(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	var req struct {
		Seq int64 `json:"seq"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Seq <= 0 {
		writeJSON(w, 400, map[string]any{"error": "invalid json or missing positive seq"})
		return
	}
	post, err := store.ReadPostBySeq(s.runDir, req.Seq)
	if err != nil {
		writeJSON(w, 404, map[string]any{"error": err.Error()})
		return
	}
	res := s.router.Deliver(r.Context(), post)
	writeJSON(w, 200, res)
}

func (s *Server) handleShutdown(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]any{"ok": true})
	go func() {
		time.Sleep(100 * time.Millisecond)
		s.Shutdown()
	}()
}

// Shutdown stops the server gracefully.
func (s *Server) Shutdown() {
	s.stopOnce.Do(func() { close(s.stopCh) })
}

// RedactURL removes credential material from URLs before printing/logging.
func RedactURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	if u.RawQuery == "" {
		return raw
	}
	parts := strings.Split(u.RawQuery, "&")
	changed := false
	for i, part := range parts {
		name := part
		if ix := strings.IndexByte(name, '='); ix >= 0 {
			name = name[:ix]
		}
		if decoded, err := url.QueryUnescape(name); err == nil && decoded == "token" {
			parts[i] = name + "=[REDACTED]"
			changed = true
		}
	}
	if changed {
		u.RawQuery = strings.Join(parts, "&")
	}
	return u.String()
}

func idleTimeoutSec(d time.Duration) int64 {
	if d <= 0 {
		d = 2 * time.Hour
	}
	sec := int64(d / time.Second)
	if sec <= 0 {
		sec = 1
	}
	return sec
}

// Serve binds 127.0.0.1, writes server.json, runs until shutdown or idle timeout.
func (s *Server) Serve(port int, idleTimeout time.Duration) error {
	lockF, err := store.TryLockFile(filepath.Join(s.runDir, "server.lock"))
	if err != nil {
		if errors.Is(err, store.ErrLocked) {
			return errors.New("another daemon is already running for this run")
		}
		return err
	}
	locked := true
	defer func() {
		if locked {
			store.UnlockAndClose(lockF)
		}
	}()
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return err
	}
	s.port = ln.Addr().(*net.TCPAddr).Port
	if idleTimeout <= 0 {
		idleTimeout = 2 * time.Hour
	}

	info := &store.ServerInfo{
		PID:            os.Getpid(),
		ProcessStart:   ProcessStartIdentity(os.Getpid()),
		RunID:          s.runID,
		Host:           "127.0.0.1",
		Port:           s.port,
		Token:          s.token,
		URL:            fmt.Sprintf("http://127.0.0.1:%d/?run=%s&token=%s", s.port, url.QueryEscape(s.runID), url.QueryEscape(s.token)),
		Runtime:        s.runtime,
		T3PushEnabled:  s.t3PushEnabled,
		CoordThreadID:  s.coordThreadID,
		IdleTimeoutSec: idleTimeoutSec(idleTimeout),
		StartedAt:      store.NowUTC(),
	}
	if err := store.SaveServerInfo(s.runDir, info); err != nil {
		ln.Close()
		return err
	}
	if s.onReady != nil {
		s.onReady(info)
	}
	defer func() {
		// clean up server.json only if it's still ours
		if cur, err := store.LoadServerInfo(s.runDir); err == nil && cur.PID == os.Getpid() {
			store.RemoveServerInfo(s.runDir)
		}
	}()

	s.httpServer = &http.Server{Handler: s.handler()}

	// activity-tracking middleware is embedded in handlers via touch
	go func() {
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-s.stopCh:
				return
			case <-ticker.C:
				s.mu.Lock()
				idle := time.Since(s.lastActivity)
				s.mu.Unlock()
				if idle > idleTimeout {
					s.Shutdown()
					return
				}
			}
		}
	}()

	errCh := make(chan error, 1)
	go func() {
		errCh <- s.httpServer.Serve(ln)
	}()

	select {
	case <-s.stopCh:
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = s.httpServer.Shutdown(ctx)
		_ = s.router.Close()
		return nil
	case err := <-errCh:
		return err
	}
}

func (s *Server) Token() string { return s.token }
func (s *Server) Port() int     { return s.port }

// IndexHTML serves the embedded board with config injection.
func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	s.touch()
	cfg := map[string]any{"run_id": s.runID, "api_base": ""}
	if tok := r.URL.Query().Get("token"); tok != "" && subtle.ConstantTimeCompare([]byte(tok), []byte(s.token)) == 1 {
		cfg["token"] = s.token
	}
	cfgJSON, _ := json.Marshal(cfg)
	injected := "<script>window.__SWARM_CONFIG__=" + string(cfgJSON) + ";</script>"
	html := strings.Replace(web.IndexHTML, "<!-- SWARM_CONFIG -->", injected, 1)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(200)
	fmt.Fprint(w, html)
}
