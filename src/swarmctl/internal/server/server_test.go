package server

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"agent-swarm/swarmctl/internal/store"
)

func newTestServer(t *testing.T, runtime string) (*Server, string) {
	t.Helper()
	t.Setenv("SWARM_HOME", t.TempDir())
	runDir, _, err := store.InitRun(store.InitOptions{
		ProjectDir: t.TempDir(), Title: "server test", Runtime: runtime, T3Mode: "wave",
	})
	if err != nil {
		t.Fatalf("InitRun: %v", err)
	}
	if _, err := store.AppendPost(runDir, store.PostInput{From: "coordinator", To: []string{"all"}, Tag: "plan", Body: "initial"}); err != nil {
		t.Fatal(err)
	}
	srv, err := New(runDir, runtime, false, "")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	srv.port = 43123
	return srv, runDir
}

func doRequest(s *Server, method, path, token, host, origin, body string) *httptest.ResponseRecorder {
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, reader)
	if host != "" {
		req.Host = host
	}
	if token != "" {
		req.Header.Set("X-Swarm-Token", token)
	}
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	s.handler().ServeHTTP(rec, req)
	return rec
}

func TestTokenAuthMissingWrongHeaderAndQuery(t *testing.T) {
	srv, _ := newTestServer(t, "standalone")
	for _, tc := range []struct {
		name   string
		method string
		token  string
		path   string
		want   int
	}{
		{name: "missing", method: http.MethodGet, path: "/api/state", want: 401},
		{name: "wrong header", method: http.MethodGet, token: strings.Repeat("0", 64), path: "/api/state", want: 401},
		{name: "valid header", method: http.MethodGet, token: srv.Token(), path: "/api/state", want: 200},
		{name: "state query rejected", method: http.MethodGet, path: "/api/state?token=" + url.QueryEscape(srv.Token()), want: 401},
		{name: "post query rejected", method: http.MethodPost, path: "/api/post?token=" + url.QueryEscape(srv.Token()), want: 401},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := doRequest(srv, tc.method, tc.path, tc.token, "127.0.0.1:43123", "", "")
			if rec.Code != tc.want {
				t.Fatalf("status = %d, want %d; body: %s", rec.Code, tc.want, rec.Body.String())
			}
		})
	}

	// EventSource cannot send headers, so only /api/events accepts the query token.
	ts := httptest.NewServer(srv.handler())
	defer ts.Close()
	srv.port = ts.Listener.Addr().(*net.TCPAddr).Port
	resp, err := http.Get(ts.URL + "/api/events?token=" + url.QueryEscape(srv.Token()))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("GET /api/events?token status = %d, want 200", resp.StatusCode)
	}
}

func TestStrictHostValidation(t *testing.T) {
	srv, _ := newTestServer(t, "standalone")
	for _, tc := range []struct {
		host string
		want int
	}{
		{host: "127.0.0.1.evil.com", want: 403},
		{host: "evil.com", want: 403},
		{host: "127.0.0.1:43123", want: 401},
		{host: "localhost:43123", want: 401},
	} {
		rec := doRequest(srv, http.MethodGet, "/api/state", "", tc.host, "", "")
		if rec.Code != tc.want {
			t.Errorf("Host %q: status = %d, want %d", tc.host, rec.Code, tc.want)
		}
	}
}

func TestStrictOriginValidation(t *testing.T) {
	srv, _ := newTestServer(t, "standalone")
	for _, tc := range []struct {
		origin string
		want   int
	}{
		{origin: "http://127.0.0.1.evil.com:43123", want: 403},
		{origin: "http://localhost", want: 403},
		{origin: "http://localhost:43124", want: 403},
		{origin: "https://127.0.0.1:43123", want: 403},
		{origin: "http://127.0.0.1:43123/not-an-origin", want: 403},
		{origin: "http://127.0.0.1:43123/", want: 403},
		{origin: "http://127.0.0.1:43123?x=1", want: 403},
		{origin: "http://127.0.0.1:43123#x", want: 403},
		{origin: "http://localhost:43123", want: 403},
		{origin: "null", want: 403},
		{origin: "http://127.0.0.1:43123", want: 200},
	} {
		rec := doRequest(srv, http.MethodGet, "/api/state", srv.Token(), "127.0.0.1:43123", tc.origin, "")
		if rec.Code != tc.want {
			t.Errorf("Origin %q: status = %d, want %d", tc.origin, rec.Code, tc.want)
		}
	}
}

func TestIndexTokenInjectionIsSafeAndOptIn(t *testing.T) {
	srv, _ := newTestServer(t, "standalone")
	unauth := doRequest(srv, http.MethodGet, "/", "", "127.0.0.1:43123", "", "")
	if unauth.Code != 200 {
		t.Fatalf("index status = %d", unauth.Code)
	}
	if strings.Contains(unauth.Body.String(), srv.Token()) {
		t.Fatal("unauthenticated index leaked the server token")
	}
	auth := doRequest(srv, http.MethodGet, "/?token="+url.QueryEscape(srv.Token()), "", "127.0.0.1:43123", "", "")
	if auth.Code != 200 {
		t.Fatalf("authenticated index status = %d", auth.Code)
	}
	match := regexp.MustCompile(`window\.__SWARM_CONFIG__=(.*);</script>`).FindStringSubmatch(auth.Body.String())
	if len(match) != 2 {
		t.Fatalf("config injection not found: %s", auth.Body.String())
	}
	var cfg map[string]string
	if err := json.Unmarshal([]byte(match[1]), &cfg); err != nil {
		t.Fatalf("invalid injected config JSON: %v", err)
	}
	if cfg["token"] != srv.Token() || cfg["run_id"] != srv.runID {
		t.Fatalf("injected config = %+v", cfg)
	}
	wrong := doRequest(srv, http.MethodGet, "/?token=wrong", "", "127.0.0.1:43123", "", "")
	if strings.Contains(wrong.Body.String(), srv.Token()) {
		t.Fatal("wrong query token still injected server token")
	}
}

func TestMutationAndRexFocusEndpoints(t *testing.T) {
	srv, _ := newTestServer(t, "standalone")
	post := doRequest(srv, http.MethodPost, "/api/post", srv.Token(), "127.0.0.1:43123", "", `{"from":"human","to":["coordinator"],"tag":"note","body":"hello","no_deliver":true}`)
	if post.Code != 200 {
		t.Fatalf("post status = %d: %s", post.Code, post.Body.String())
	}
	broadcast := doRequest(srv, http.MethodPost, "/api/broadcast", srv.Token(), "127.0.0.1:43123", "", `{"from":"human","to":["all"],"body":"broadcast","no_deliver":true}`)
	if broadcast.Code != 200 {
		t.Fatalf("broadcast status = %d: %s", broadcast.Code, broadcast.Body.String())
	}
	var broadcastResp struct {
		Post     store.Post     `json:"post"`
		Delivery map[string]any `json:"delivery"`
	}
	if err := json.Unmarshal(broadcast.Body.Bytes(), &broadcastResp); err != nil {
		t.Fatal(err)
	}
	if broadcastResp.Post.Tag != "broadcast" || !broadcastResp.Post.Meta.Sticky {
		t.Fatalf("broadcast post = %+v", broadcastResp.Post)
	}
	if _, ok := broadcastResp.Delivery["delivery"]; ok {
		t.Fatal("unexpected nested delivery field")
	}
	// The endpoint's top-level delivery object is required when delivery runs.
	if broadcastResp.Delivery != nil {
		t.Fatalf("delivery = %+v, want nil for no_deliver", broadcastResp.Delivery)
	}
	withDelivery := doRequest(srv, http.MethodPost, "/api/broadcast", srv.Token(), "127.0.0.1:43123", "", `{"from":"human","to":["all"],"body":"broadcast delivered"}`)
	var delivered struct {
		Delivery struct {
			Mode string `json:"mode"`
			OK   bool   `json:"ok"`
		} `json:"delivery"`
	}
	if err := json.Unmarshal(withDelivery.Body.Bytes(), &delivered); err != nil {
		t.Fatal(err)
	}
	if delivered.Delivery.Mode != "board_only" || !delivered.Delivery.OK {
		t.Fatalf("delivery = %+v", delivered.Delivery)
	}

	roster := doRequest(srv, http.MethodPost, "/api/roster", srv.Token(), "127.0.0.1:43123", "", `{"id":"@coordinator","status":"done","note":"finished","round":2}`)
	if roster.Code != 200 {
		t.Fatalf("roster status = %d: %s", roster.Code, roster.Body.String())
	}
	focus := doRequest(srv, http.MethodPost, "/api/rex/focus", srv.Token(), "127.0.0.1:43123", "", `{"member_id":"coordinator"}`)
	if focus.Code != 400 {
		t.Fatalf("non-rex focus status = %d, want 400", focus.Code)
	}
}

type sseEvent struct {
	ID    string
	Event string
	Data  string
}

func readSSEEvent(reader *bufio.Reader) (sseEvent, error) {
	event := sseEvent{}
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return event, err
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			return event, nil
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		switch {
		case strings.HasPrefix(line, "id:"):
			event.ID = strings.TrimSpace(strings.TrimPrefix(line, "id:"))
		case strings.HasPrefix(line, "event:"):
			event.Event = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
		case strings.HasPrefix(line, "data:"):
			event.Data += strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		}
	}
}

func openSSE(t *testing.T, client *http.Client, base, token, lastID string) (*http.Response, *bufio.Reader) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, base+"/api/events?token="+url.QueryEscape(token), nil)
	if err != nil {
		t.Fatal(err)
	}
	if lastID != "" {
		req.Header.Set("Last-Event-ID", lastID)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("open SSE: %v", err)
	}
	if resp.StatusCode != 200 {
		resp.Body.Close()
		t.Fatalf("SSE status = %d", resp.StatusCode)
	}
	reader := bufio.NewReader(resp.Body)
	if _, err := readSSEEvent(reader); err != nil {
		resp.Body.Close()
		t.Fatalf("read SSE connected frame: %v", err)
	}
	return resp, reader
}

func TestSSELiveUpdatesRosterChangesAndReplay(t *testing.T) {
	srv, _ := newTestServer(t, "standalone")
	ts := httptest.NewServer(srv.handler())
	defer ts.Close()
	srv.port = ts.Listener.Addr().(*net.TCPAddr).Port
	client := &http.Client{Timeout: 6 * time.Second}

	resp, reader := openSSE(t, client, ts.URL, srv.Token(), "")
	defer resp.Body.Close()
	initial, err := readSSEEvent(reader)
	if err != nil {
		t.Fatalf("read initial snapshot: %v", err)
	}
	if initial.Event != "update" || !strings.Contains(initial.Data, "roster") || !strings.Contains(initial.Data, "graph") {
		t.Fatalf("initial snapshot = %+v", initial)
	}

	postJSON := `{"from":"human","to":["coordinator"],"tag":"note","body":"sse-new-post","no_deliver":true}`
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/post", bytes.NewBufferString(postJSON))
	req.Header.Set("X-Swarm-Token", srv.Token())
	req.Header.Set("Content-Type", "application/json")
	postResp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	postResp.Body.Close()
	event, err := readSSEEvent(reader)
	if err != nil {
		t.Fatalf("read live post event: %v", err)
	}
	if event.Event != "update" || !strings.Contains(event.Data, "sse-new-post") {
		t.Fatalf("live post event = %+v", event)
	}
	var payload struct {
		Posts  []store.Post  `json:"posts"`
		Roster *store.Roster `json:"roster"`
	}
	if err := json.Unmarshal([]byte(event.Data), &payload); err != nil {
		t.Fatal(err)
	}
	lastID := event.ID

	rosterJSON := `{"id":"coordinator","status":"done","note":"sse-roster-change"}`
	req, _ = http.NewRequest(http.MethodPost, ts.URL+"/api/roster", bytes.NewBufferString(rosterJSON))
	req.Header.Set("X-Swarm-Token", srv.Token())
	req.Header.Set("Content-Type", "application/json")
	rosterResp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	rosterResp.Body.Close()
	event, err = readSSEEvent(reader)
	if err != nil {
		t.Fatalf("read roster event: %v", err)
	}
	if event.Event != "update" || !strings.Contains(event.Data, "sse-roster-change") {
		t.Fatalf("roster event = %+v", event)
	}
	lastID = event.ID

	replayJSON := `{"from":"human","to":["coordinator"],"tag":"note","body":"sse-missed-post","no_deliver":true}`
	req, _ = http.NewRequest(http.MethodPost, ts.URL+"/api/post", bytes.NewBufferString(replayJSON))
	req.Header.Set("X-Swarm-Token", srv.Token())
	req.Header.Set("Content-Type", "application/json")
	replayResp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	replayResp.Body.Close()

	replayStream, replayReader := openSSE(t, client, ts.URL, srv.Token(), lastID)
	defer replayStream.Body.Close()
	event, err = readSSEEvent(replayReader)
	if err != nil {
		t.Fatalf("read replay event: %v", err)
	}
	if event.Event != "update" || !strings.Contains(event.Data, "sse-missed-post") {
		t.Fatalf("replay event = %+v", event)
	}
	if event.ID == "" || event.ID == lastID {
		t.Fatalf("replay id = %q, previous = %q", event.ID, lastID)
	}
}

func TestServerJSONPermissions(t *testing.T) {
	srv, runDir := newTestServer(t, "standalone")
	info := &store.ServerInfo{PID: 1234, RunID: srv.runID, Token: srv.Token(), Port: 43123}
	if err := store.SaveServerInfo(runDir, info); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(filepath.Join(runDir, "server.json"))
	if err != nil {
		t.Fatal(err)
	}
	if got := fi.Mode().Perm(); got != 0o600 {
		t.Fatalf("server.json permissions = %04o, want 0600 (path %s)", got, filepath.Join(runDir, "server.json"))
	}
}

func TestPostAndBroadcastTargetListForms(t *testing.T) {
	srv, _ := newTestServer(t, "standalone")
	do := func(path, body string, wantTo []string) {
		t.Helper()
		rec := doRequest(srv, http.MethodPost, path, srv.Token(), "127.0.0.1:43123", "", body)
		if rec.Code != 200 {
			t.Fatalf("%s status = %d: %s", path, rec.Code, rec.Body.String())
		}
		var resp struct {
			Seq  int64 `json:"seq"`
			Post struct {
				Seq int64    `json:"seq"`
				To  []string `json:"to"`
			} `json:"post"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		if resp.Seq != resp.Post.Seq || resp.Seq == 0 {
			t.Fatalf("top-level seq %d does not match post seq %d", resp.Seq, resp.Post.Seq)
		}
		if strings.Join(resp.Post.To, ",") != strings.Join(wantTo, ",") {
			t.Fatalf("%s to = %v, want %v (body %s)", path, resp.Post.To, wantTo, body)
		}
	}

	boardLen := func() int {
		data, err := os.ReadFile(srv.runDir + "/board.jsonl")
		if os.IsNotExist(err) {
			return 0
		}
		if err != nil {
			t.Fatal(err)
		}
		return len(strings.Split(strings.TrimSpace(string(data)), "\n"))
	}

	for _, path := range []string{"/api/post", "/api/broadcast"} {
		base := `{"from":"human","no_deliver":true,"body":"hello",`
		do(path, strings.Replace(base, `"body"`, `"tag":"note","body"`, 1)+`"to":"@coordinator"}`, []string{"coordinator"})
		do(path, base+`"to":" @impl-1 , @impl-2 , impl-1 "}`, []string{"impl-1", "impl-2"})
		// every default-to-all form
		do(path, base+`"to":""}`, []string{"all"})
		do(path, base+`"to":[]}`, []string{"all"})
		do(path, base+`"to":["@coordinator","impl-1"]}`, []string{"coordinator", "impl-1"})
		do(path, base+`"to":null}`, []string{"all"})
		do(path, `{"from":"human","no_deliver":true,"body":"hello"}`, []string{"all"})

		// every rejection form: 400 and nothing appended to the board
		rejects := []string{
			`"to":123}`,
			`"to":[null]}`,
			`"to":["coordinator",null]}`,
			`"to":[123]}`,
			`"to":[true]}`,
			`"to":[{}]}`,
			`"to":[""]}`,
			`"to":["   "]}`,
			`"to":["@"]}`,
			`"to":["@@coordinator"]}`,
			`"to":"@@coordinator"}`,
			`"to":"@"}`,
			`"to":"   "}`,
			`"to":"impl-1,"}`,
			`"to":["impl-1,"]}`,
			`"to":["bad target"]}`,
			`"to":["-flag"]}`,
		}
		for _, form := range rejects {
			before := boardLen()
			bad := doRequest(srv, http.MethodPost, path, srv.Token(), "127.0.0.1:43123", "", base+form)
			if bad.Code != 400 {
				t.Fatalf("%s %s status = %d, want 400: %s", path, form, bad.Code, bad.Body.String())
			}
			if after := boardLen(); after != before {
				t.Fatalf("%s %s appended a post despite 400 (board len %d -> %d)", path, form, before, after)
			}
		}
	}
}
