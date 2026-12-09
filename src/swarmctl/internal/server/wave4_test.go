package server

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"agent-swarm/swarmctl/internal/store"
)

func TestWave4RedactURLPreservesRunAndHidesToken(t *testing.T) {
	raw := "http://127.0.0.1:43123/?run=run-1&token=secret-token"
	got := RedactURL(raw)
	if got != "http://127.0.0.1:43123/?run=run-1&token=[REDACTED]" {
		t.Fatalf("RedactURL = %q", got)
	}
	if strings.Contains(got, "secret-token") || !strings.Contains(got, "run=run-1") {
		t.Fatalf("redaction incorrect: %q", got)
	}
}

func TestWave4DetachLogFilePermissionsTightened(t *testing.T) {
	path := filepath.Join(t.TempDir(), "server.log")
	if err := os.WriteFile(path, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	f, err := detachLogFile(path)
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("server.log mode = %04o, want 0600", st.Mode().Perm())
	}
}

func TestWave4StateReturns500OnCorruptBoard(t *testing.T) {
	srv, runDir := newTestServer(t, "standalone")
	board := filepath.Join(runDir, "board.jsonl")
	if err := os.WriteFile(board, []byte("{not-json}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rec := doRequest(srv, http.MethodGet, "/api/state", srv.Token(), "127.0.0.1:43123", "", "")
	if rec.Code != 500 {
		t.Fatalf("corrupt board state status = %d, want 500: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "error") {
		t.Fatalf("missing error body: %s", rec.Body.String())
	}
}

func TestWave4ServerLockRejectsDuplicateDaemonAndShutdownOnce(t *testing.T) {
	srv, runDir := newTestServer(t, "standalone")
	errCh := make(chan error, 1)
	go func() { errCh <- srv.Serve(0, time.Minute) }()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := store.LoadServerInfo(runDir); err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if _, err := store.LoadServerInfo(runDir); err != nil {
		t.Fatalf("first daemon did not write server.json: %v", err)
	}

	srv2, err := New(runDir, "standalone", false, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := srv2.Serve(0, time.Minute); !errors.Is(err, store.ErrLocked) && (err == nil || !strings.Contains(err.Error(), "another daemon")) {
		t.Fatalf("duplicate Serve error = %v, want daemon lock rejection", err)
	}

	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			srv.Shutdown()
		}()
	}
	wg.Wait()
	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("first Serve returned error: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("first Serve did not stop after concurrent Shutdown calls")
	}
	if _, err := os.Stat(filepath.Join(runDir, "server.lock")); err != nil {
		t.Fatalf("server.lock missing: %v", err)
	}
}

func TestWave4EnsureDaemonCompatibilityRejectsMismatches(t *testing.T) {
	si := &store.ServerInfo{Port: 43123, Runtime: "t3", T3PushEnabled: true}
	if err := checkDaemonCompat(si, DaemonOpts{Port: 43124}); err == nil || !strings.Contains(err.Error(), "port") {
		t.Fatalf("port mismatch accepted: %v", err)
	}
	if err := checkDaemonCompat(si, DaemonOpts{Runtime: "rex"}); err == nil || !strings.Contains(err.Error(), "runtime") {
		t.Fatalf("runtime mismatch accepted: %v", err)
	}
	if err := checkDaemonCompat(si, DaemonOpts{Runtime: "t3", NoT3Push: true}); err == nil {
		t.Fatal("--no-t3-push incompatibility accepted")
	}
	si.T3PushEnabled = false
	t.Setenv("T3CODE_THREAD_ID", "thread-1")
	t.Setenv("T3_ACP_MCP_CALL", "/bin/echo")
	t.Setenv("T3_ACP_MCP_ENDPOINT", "https://mcp.example.invalid")
	t.Setenv("T3_ACP_MCP_AUTHORIZATION", "Bearer test")
	if err := checkDaemonCompat(si, DaemonOpts{Runtime: "t3", CoordThreadID: "thread-1"}); err == nil {
		t.Fatal("missing t3 push incompatibility accepted")
	}
}

func TestWave4OriginMatrixStrictSameOrigin(t *testing.T) {
	srv, _ := newTestServer(t, "standalone")
	for _, tc := range []struct {
		name   string
		host   string
		origin string
		want   int
	}{
		{"valid exact", "127.0.0.1:43123", "http://127.0.0.1:43123", 200},
		{"cross host localhost", "127.0.0.1:43123", "http://localhost:43123", 403},
		{"cross host reverse", "localhost:43123", "http://127.0.0.1:43123", 403},
		{"trailing slash", "127.0.0.1:43123", "http://127.0.0.1:43123/", 403},
		{"query", "127.0.0.1:43123", "http://127.0.0.1:43123?x=1", 403},
		{"fragment", "127.0.0.1:43123", "http://127.0.0.1:43123#x", 403},
		{"https", "127.0.0.1:43123", "https://127.0.0.1:43123", 403},
		{"wrong port", "127.0.0.1:43123", "http://127.0.0.1:43124", 403},
		{"userinfo", "127.0.0.1:43123", "http://u@127.0.0.1:43123", 403},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := doRequest(srv, http.MethodGet, "/api/state", srv.Token(), tc.host, tc.origin, "")
			if rec.Code != tc.want {
				t.Fatalf("status = %d, want %d", rec.Code, tc.want)
			}
		})
	}
}

func TestWave4OnReadyAndServerInfoPermissions(t *testing.T) {
	srv, runDir := newTestServer(t, "standalone")
	ready := make(chan *store.ServerInfo, 1)
	srv.onReady = func(si *store.ServerInfo) { ready <- si }
	errCh := make(chan error, 1)
	go func() { errCh <- srv.Serve(0, time.Minute) }()
	var si *store.ServerInfo
	select {
	case si = <-ready:
	case <-time.After(3 * time.Second):
		t.Fatal("onReady was not called")
	}
	if si.Token == "" || !strings.Contains(si.URL, "token="+si.Token) {
		t.Fatalf("server info missing token/url: %+v", si)
	}
	st, err := os.Stat(filepath.Join(runDir, "server.json"))
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("server.json mode = %04o", st.Mode().Perm())
	}
	srv.Shutdown()
	if err := <-errCh; err != nil {
		t.Fatal(err)
	}
}

func TestWave4HealthRejectsQueryToken(t *testing.T) {
	srv, _ := newTestServer(t, "standalone")
	rec := doRequest(srv, http.MethodGet, "/api/health?token="+url.QueryEscape(srv.Token()), "", "127.0.0.1:43123", "", "")
	if rec.Code != 401 {
		t.Fatalf("health query token status = %d, want 401", rec.Code)
	}
}

func TestWave4SSELastSeqQueryReplayAndReconnectRosterOnly(t *testing.T) {
	srv, runDir := newTestServer(t, "standalone")
	ts := httptest.NewServer(srv.handler())
	defer ts.Close()
	srv.port = ts.Listener.Addr().(*net.TCPAddr).Port
	client := &http.Client{Timeout: 6 * time.Second}

	since := store.LatestSeq(runDir)
	for _, body := range []string{"sse-query-replay-1", "sse-query-replay-2"} {
		if _, err := store.AppendPost(runDir, store.PostInput{From: "human", To: []string{"coordinator"}, Tag: "note", Body: body}); err != nil {
			t.Fatal(err)
		}
	}

	eventsURL := fmt.Sprintf("%s/api/events?token=%s&last_seq=%d", ts.URL, url.QueryEscape(srv.Token()), since)
	req, err := http.NewRequest(http.MethodGet, eventsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 200 {
		resp.Body.Close()
		t.Fatalf("query replay SSE status = %d", resp.StatusCode)
	}
	reader := bufio.NewReader(resp.Body)
	if _, err := readSSEEvent(reader); err != nil {
		resp.Body.Close()
		t.Fatalf("read query replay connected frame: %v", err)
	}
	replay, err := readSSEEvent(reader)
	resp.Body.Close()
	if err != nil {
		t.Fatalf("read query replay update: %v", err)
	}
	if replay.Event != "update" || !strings.Contains(replay.Data, "sse-query-replay-1") || !strings.Contains(replay.Data, "sse-query-replay-2") {
		t.Fatalf("last_seq query replay event = %+v", replay)
	}
	var replayPayload struct {
		Posts []store.Post `json:"posts"`
	}
	if err := json.Unmarshal([]byte(replay.Data), &replayPayload); err != nil {
		t.Fatal(err)
	}
	if len(replayPayload.Posts) != 2 || replayPayload.Posts[0].Seq <= since {
		t.Fatalf("replayed posts = %+v, want exactly the two posts after %d", replayPayload.Posts, since)
	}
	lastID := replay.ID

	// Change only the roster while disconnected. A reconnect at the same event
	// cursor must still receive a full roster snapshot even though posts is empty.
	if _, err := store.UpdateRoster(runDir, func(r *store.Roster) error {
		if len(r.Members) == 0 {
			r.Members = append(r.Members, store.Member{ID: "coordinator", RoleGroup: "coordinator", InstanceIndex: 1})
		}
		r.Members[0].Note = "sse-reconnect-roster-only"
		r.Members[0].UpdatedAt = store.NowUTC()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	reconnect, reconnectReader := openSSE(t, client, ts.URL, srv.Token(), lastID)
	defer reconnect.Body.Close()
	event, err := readSSEEvent(reconnectReader)
	if err != nil {
		t.Fatalf("read reconnect update: %v", err)
	}
	var payload struct {
		Posts  []store.Post `json:"posts"`
		Roster store.Roster `json:"roster"`
	}
	if err := json.Unmarshal([]byte(event.Data), &payload); err != nil {
		t.Fatal(err)
	}
	if event.Event != "update" || len(payload.Posts) != 0 {
		t.Fatalf("reconnect roster-only event = %+v, posts=%+v", event, payload.Posts)
	}
	found := false
	for _, m := range payload.Roster.Members {
		if m.Note == "sse-reconnect-roster-only" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("reconnect snapshot missing roster-only change: %+v", payload.Roster.Members)
	}
}
