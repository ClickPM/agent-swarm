package router

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"agent-swarm/swarmctl/internal/envdetect"
	"agent-swarm/swarmctl/internal/store"
)

// ---------- Rex coalesced delivery ----------

type queuedNotice struct {
	runID string
	seq   int64
	from  string
	to    []string
	line  string
}

type rexQueue struct {
	gen   uint64
	items []queuedNotice
	timer *time.Timer
}

type rexSendOp struct {
	done chan struct{}
	err  error
}

type RexCoalescer struct {
	mu       sync.Mutex
	closed   bool
	queues   map[string]*rexQueue
	sendMu   map[string]*sync.Mutex
	lastErrs map[string]string
	inflight map[*rexSendOp]struct{}
	wg       sync.WaitGroup
	window   time.Duration
	nextGen  uint64
	sendFn   func(blockID, line string) error
	onError  func(blockID string, err error)
}

func NewRexCoalescer() *RexCoalescer {
	return &RexCoalescer{
		queues: map[string]*rexQueue{}, sendMu: map[string]*sync.Mutex{}, lastErrs: map[string]string{}, inflight: map[*rexSendOp]struct{}{}, window: 2 * time.Second,
		onError: func(blockID string, err error) {
			fmt.Fprintf(os.Stderr, "swarmctl: rex delivery to %s failed: %v\n", blockID, err)
		},
	}
}

func (c *RexCoalescer) send(blockID, line string) error {
	fn := c.sendFn
	if fn == nil {
		fn = rexSendBlock
	}
	return fn(blockID, line)
}

// Enqueue queues a preformatted safe wake line. Router uses EnqueuePost; this
// form is retained for compatibility with existing callers/tests.
func (c *RexCoalescer) Enqueue(blockID string, seq int64, line string) {
	line = store.SanitizeTerminalInline(line)
	line = strings.Map(func(r rune) rune {
		if r >= 0x20 && r <= 0x7e {
			return r
		}
		return -1
	}, line)
	c.enqueueNotice(blockID, queuedNotice{seq: seq, line: line})
}

// EnqueuePost queues structured post metadata so multi-post coalescing can use
// WakeLineRange without ever interpolating the post body.
func (c *RexCoalescer) EnqueuePost(blockID, runID string, post *store.Post) {
	if post == nil {
		return
	}
	to := append([]string(nil), post.To...)
	c.enqueueNotice(blockID, queuedNotice{runID: runID, seq: post.Seq, from: post.From, to: to})
}

func (c *RexCoalescer) enqueueNotice(blockID string, item queuedNotice) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	q, ok := c.queues[blockID]
	if !ok {
		q = &rexQueue{}
		c.queues[blockID] = q
	}
	c.nextGen++
	q.gen = c.nextGen
	q.items = append(q.items, item)
	if q.timer != nil {
		q.timer.Stop()
	}
	gen := q.gen
	q.timer = time.AfterFunc(c.window, func() { _ = c.flushGen(blockID, gen) })
	c.mu.Unlock()
}

func formatCoalescedNotice(items []queuedNotice) string {
	if len(items) == 0 {
		return ""
	}
	if len(items) == 1 && items[0].line != "" {
		return items[0].line
	}
	minSeq, maxSeq := items[0].seq, items[0].seq
	for _, item := range items[1:] {
		if item.seq < minSeq {
			minSeq = item.seq
		}
		if item.seq > maxSeq {
			maxSeq = item.seq
		}
	}
	last := items[len(items)-1]
	runID := last.runID
	if runID == "" {
		for i := len(items) - 1; i >= 0; i-- {
			if items[i].runID != "" {
				runID = items[i].runID
				break
			}
		}
	}
	if runID == "" {
		runID = "unknown"
	}
	return WakeLineRange(runID, minSeq, maxSeq, last.from, last.to)
}

func (c *RexCoalescer) flushGen(blockID string, expectedGen uint64) (err error) {
	c.mu.Lock()
	q, ok := c.queues[blockID]
	if !ok || (expectedGen != 0 && q.gen != expectedGen) {
		c.mu.Unlock()
		return nil
	}
	if q.timer != nil {
		q.timer.Stop()
	}
	c.wg.Add(1)
	op := &rexSendOp{done: make(chan struct{})}
	c.inflight[op] = struct{}{}
	delete(c.queues, blockID)
	items := append([]queuedNotice(nil), q.items...)
	sendMu, ok := c.sendMu[blockID]
	if !ok {
		sendMu = &sync.Mutex{}
		c.sendMu[blockID] = sendMu
	}
	c.mu.Unlock()
	defer c.wg.Done()
	defer func() {
		op.err = err
		close(op.done)
		c.mu.Lock()
		delete(c.inflight, op)
		c.mu.Unlock()
	}()

	notice := formatCoalescedNotice(items)
	if notice == "" {
		return nil
	}
	sendMu.Lock()
	err = c.send(blockID, notice)
	sendMu.Unlock()
	c.mu.Lock()
	if err != nil {
		c.lastErrs[blockID] = err.Error()
	} else {
		delete(c.lastErrs, blockID)
	}
	c.mu.Unlock()
	if err != nil && c.onError != nil {
		c.onError(blockID, err)
	}
	return err
}

// Close rejects further enqueues and drains all pending and in-flight sends.
func (c *RexCoalescer) Close() error {
	c.mu.Lock()
	c.closed = true
	c.mu.Unlock()
	return c.FlushAll()
}

// FlushAll drains all pending queues synchronously and joins send errors.
func (c *RexCoalescer) FlushAll() error {
	c.mu.Lock()
	ids := make([]string, 0, len(c.queues))
	for id := range c.queues {
		ids = append(ids, id)
	}
	ops := make([]*rexSendOp, 0, len(c.inflight))
	for op := range c.inflight {
		ops = append(ops, op)
	}
	c.mu.Unlock()
	sort.Strings(ids)
	var errs []error
	for _, id := range ids {
		if err := c.flushGen(id, 0); err != nil {
			errs = append(errs, err)
		}
	}
	for _, op := range ops {
		<-op.done
		if op.err != nil {
			errs = append(errs, op.err)
		}
	}
	c.wg.Wait()
	return errors.Join(errs...)
}

// LastError returns the most recent send error for one rex block.
func (c *RexCoalescer) LastError(blockID string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.lastErrs[blockID]
}

// LastErrors returns a snapshot of recent send errors by rex block.
func (c *RexCoalescer) LastErrors() map[string]string {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make(map[string]string, len(c.lastErrs))
	for k, v := range c.lastErrs {
		out[k] = v
	}
	return out
}

func validateRexID(id string) error {
	if id == "" || strings.HasPrefix(id, "-") {
		return fmt.Errorf("invalid rex id %q", id)
	}
	for _, r := range id {
		if r < 0x20 || r == 0x7f {
			return fmt.Errorf("invalid rex id %q", id)
		}
	}
	return nil
}

type rexProgramStatusRecord struct {
	ID           string `json:"id"`
	State        string `json:"state"`
	App          string `json:"app"`
	EffectiveApp string `json:"effective_app"`
	Owner        *struct {
		PID  int    `json:"pid"`
		Name string `json:"name"`
	} `json:"owner"`
}

type rexProgramStatus struct {
	Records []rexProgramStatusRecord `json:"records"`
}

type rexProcessInfo struct {
	LastExit   any `json:"last_exit"`
	Foreground struct {
		PID    int    `json:"pid"`
		Name   string `json:"name"`
		Path   string `json:"path"`
		Argv0  string `json:"argv0"`
		Script string `json:"script"`
	} `json:"foreground"`
	Child struct {
		PID    int    `json:"pid"`
		Name   string `json:"name"`
		Path   string `json:"path"`
		Argv0  string `json:"argv0"`
		Script string `json:"script"`
	} `json:"child"`
}

func normalizedShellName(name string) string {
	base := strings.ToLower(filepath.Base(strings.ReplaceAll(strings.TrimSpace(name), "\\", "/")))
	base = strings.TrimPrefix(base, "-")
	base = strings.TrimSuffix(base, ".exe")
	return base
}

func isBareShell(name string) bool {
	switch normalizedShellName(name) {
	case "sh", "bash", "zsh", "fish", "dash", "ksh", "csh", "tcsh", "ash", "nu", "nushell", "elvish", "pwsh", "powershell", "cmd", "login", "su", "sudo":
		return true
	}
	return false
}

func processRunning(pid int, name string) bool { return pid > 0 }

// rexCheckBlockReady verifies that the target block exists, has not exited, and
// is not sitting at a bare shell prompt where wake text would execute as input.
func rexCheckBlockReady(blockID string) error {
	if err := validateRexID(blockID); err != nil {
		return err
	}
	if os.Getenv("SWARM_REX_SKIP_PROCESS_CHECK") == "1" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "rex", "block", "call", "-b", blockID, "process")
	out, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("rex block %s process check failed: %w", blockID, err)
	}
	var pi rexProcessInfo
	if err := json.Unmarshal(bytes.TrimSpace(out), &pi); err != nil {
		return fmt.Errorf("rex block %s process check invalid json: %w", blockID, err)
	}
	if pi.LastExit != nil {
		return fmt.Errorf("rex block %s process has exited", blockID)
	}
	fgRunning := processRunning(pi.Foreground.PID, pi.Foreground.Name)
	childRunning := processRunning(pi.Child.PID, pi.Child.Name)
	if !fgRunning && !childRunning {
		return fmt.Errorf("rex block %s has no running process", blockID)
	}
	active := pi.Foreground
	if !fgRunning {
		active = pi.Child
	}
	name := active.Argv0
	if name == "" {
		name = active.Name
	}
	if name == "" {
		name = active.Path
	}
	if active.Script == "" && isBareShell(name) {
		return fmt.Errorf("rex block %s foreground is shell %s, refusing terminal injection", blockID, normalizedShellName(name))
	}

	ctx2, cancel2 := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel2()
	psCmd := exec.CommandContext(ctx2, "rex", "block", "call", "-b", blockID, "program_status")
	psOut, err := psCmd.Output()
	if err != nil {
		return fmt.Errorf("target readiness unconfirmed (not idle): rex block %s program_status failed: %w", blockID, err)
	}
	var ps rexProgramStatus
	if err := json.Unmarshal(bytes.TrimSpace(psOut), &ps); err != nil {
		return fmt.Errorf("target readiness unconfirmed (not idle): rex block %s program_status invalid json: %w", blockID, err)
	}
	if len(ps.Records) == 0 {
		return fmt.Errorf("target readiness unconfirmed (not idle): rex block %s has no program_status records", blockID)
	}
	var root *rexProgramStatusRecord
	anyIdle := false
	for i := range ps.Records {
		rec := &ps.Records[i]
		if rec.State == "working" || rec.State == "blocked" || rec.State == "error" {
			return fmt.Errorf("target readiness unconfirmed (not idle): rex block %s state is %s", blockID, rec.State)
		}
		if rec.State == "idle" {
			anyIdle = true
		}
		if rec.ID == "" {
			root = rec
		}
	}
	if root != nil {
		if root.State != "idle" {
			return fmt.Errorf("target readiness unconfirmed (not idle): rex block %s not idle", blockID)
		}
		return nil
	}
	if !anyIdle {
		return fmt.Errorf("target readiness unconfirmed (not idle): rex block %s not idle", blockID)
	}
	return nil
}

func rexSendBlock(blockID, line string) error {
	if err := rexCheckBlockReady(blockID); err != nil {
		return err
	}
	if err := exec.Command("rex", "send", "-b", blockID, line).Run(); err != nil {
		return err
	}
	time.Sleep(100 * time.Millisecond)
	return exec.Command("rex", "send-key", "-b", blockID, "enter").Run()
}

// EnsureDaemonFunc is wired by the CLI entrypoint to server.EnsureDaemon. It
// lives here to avoid a server <-> router import cycle.
var EnsureDaemonFunc func(runDir, runID, runtime, coordThreadID string) (*store.ServerInfo, error)

// DeliverViaDaemonOrDirect posts to the shared daemon when available (starting
// it for rex runtime), otherwise delivers directly in-process.
func DeliverViaDaemonOrDirect(ctx context.Context, runDir string, post *store.Post, runtime string, t3push bool, coordThreadID string) DeliveryResult {
	if runtime == "t3" && t3push && coordThreadID == "" {
		coordThreadID = envdetect.ResolveCoordThreadID("")
	}
	var daemonErr error
	if runtime == "rex" && EnsureDaemonFunc != nil {
		if _, healthy := healthyServer(runDir); !healthy {
			if plan, err := store.LoadPlan(runDir); err == nil {
				if _, err := EnsureDaemonFunc(runDir, plan.RunID, "rex", plan.CoordThreadID); err != nil {
					daemonErr = err
				}
			} else {
				daemonErr = err
			}
		}
	}
	daemonPresent := false
	if si, ok := healthyServer(runDir); ok {
		daemonPresent = true
		body, _ := json.Marshal(map[string]any{"seq": post.Seq})
		durl := fmt.Sprintf("http://127.0.0.1:%d/api/internal/deliver", si.Port)
		dreq, err := http.NewRequestWithContext(ctx, http.MethodPost, durl, bytes.NewReader(body))
		if err != nil {
			daemonErr = err
		} else {
			dreq.Header.Set("X-Swarm-Token", si.Token)
			dreq.Header.Set("Content-Type", "application/json")
			// generous timeout: T3 push inside the daemon can take up to 15s
			deliverClient := &http.Client{Timeout: 18 * time.Second}
			dresp, err := deliverClient.Do(dreq)
			if err != nil {
				daemonErr = err
			} else {
				defer dresp.Body.Close()
				var res DeliveryResult
				decodeErr := json.NewDecoder(dresp.Body).Decode(&res)
				if dresp.StatusCode == http.StatusOK && decodeErr == nil && res.Mode != "" && res.Status != "" {
					return res
				}
				if dresp.StatusCode != http.StatusOK {
					daemonErr = fmt.Errorf("daemon delivery returned HTTP %d", dresp.StatusCode)
				} else if decodeErr != nil {
					daemonErr = fmt.Errorf("daemon delivery returned invalid json: %w", decodeErr)
				} else {
					daemonErr = fmt.Errorf("daemon delivery returned incomplete result")
				}
			}
		}
	}
	if runtime == "rex" {
		errMsg := "rex delivery daemon unavailable"
		if daemonErr != nil {
			errMsg = daemonErr.Error()
		}
		return DeliveryResult{Mode: "board_only", OK: false, Targets: []string{}, Status: "board_only", Error: errMsg}
	}
	if daemonPresent {
		errMsg := "daemon delivery failed"
		if daemonErr != nil {
			errMsg = daemonErr.Error()
		}
		return DeliveryResult{Mode: "board_only", OK: false, Targets: []string{}, Status: "board_only", Error: errMsg}
	}
	// direct in-process delivery for runtimes that do not require the shared daemon
	r := New(runDir, runtime, t3push, coordThreadID)
	return r.DeliverSync(ctx, post)
}

func healthyServer(runDir string) (*store.ServerInfo, bool) {
	si, err := store.LoadServerInfo(runDir)
	if err != nil || si.Token == "" || si.Port <= 0 {
		return nil, false
	}
	url := fmt.Sprintf("http://127.0.0.1:%d/api/health", si.Port)
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return si, false
	}
	req.Header.Set("X-Swarm-Token", si.Token)
	healthClient := &http.Client{Timeout: 2 * time.Second}
	resp, err := healthClient.Do(req)
	if err != nil {
		return si, false
	}
	defer resp.Body.Close()
	return si, resp.StatusCode == 200
}

// ---------- Rex layout ----------

func selfBin() string {
	if p := envdetect.SwarmctlPath(); p != "" {
		return p
	}
	return "swarmctl"
}

func rexJSONEnvArgs() []string {
	args := []string{"--env", "SWARM_HOME=" + store.SwarmHome()}
	if bin := envdetect.SwarmctlPath(); bin != "" {
		args = append(args, "--env", "SWARMCTL="+bin)
		if pathEntry := prependedPathEntry(os.Environ(), bin, runtime.GOOS); pathEntry != "" {
			args = append(args, "--env", pathEntry)
		}
	}
	return args
}

type rexSplitResult struct {
	BlockIDs []string `json:"block_ids"`
	BlockID  string   `json:"block_id"`
	WindowID string   `json:"window_id"`
}

func runRexJSON(args ...string) (*rexSplitResult, error) {
	cmd := exec.Command("rex", args...)
	var out, errOut bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errOut
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("rex %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(errOut.String()))
	}
	var res rexSplitResult
	if err := json.Unmarshal(bytes.TrimSpace(out.Bytes()), &res); err != nil {
		return nil, fmt.Errorf("parse rex json: %w (out: %s)", err, strings.TrimSpace(out.String()))
	}
	return &res, nil
}

// RexBlockMeta captures live metadata for one rex block.
type RexBlockMeta struct {
	BlockID  string
	WindowID string
	Label    string
	Title    string
	CWDs     []string
}

// RexInspectBlock queries live Rex block metadata via `rex block inspect` and
// best-effort `rex block call` (`process`, `pwd`, `title`).
func RexInspectBlock(blockID string) (RexBlockMeta, bool) {
	if err := validateRexID(blockID); err != nil {
		return RexBlockMeta{}, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "rex", "block", "inspect", blockID, "--json").Output()
	if err != nil {
		return RexBlockMeta{}, false
	}
	var raw struct {
		Block struct {
			BlockID  string `json:"block_id"`
			WindowID string `json:"window_id"`
			Label    string `json:"label"`
		} `json:"block"`
		BlockID  string `json:"block_id"`
		WindowID string `json:"window_id"`
		Label    string `json:"label"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(out), &raw); err != nil {
		return RexBlockMeta{}, false
	}
	meta := RexBlockMeta{CWDs: []string{}}
	if raw.Block.BlockID != "" || raw.Block.WindowID != "" || raw.Block.Label != "" {
		meta.BlockID = raw.Block.BlockID
		meta.WindowID = raw.Block.WindowID
		meta.Label = raw.Block.Label
	} else {
		meta.BlockID = raw.BlockID
		meta.WindowID = raw.WindowID
		meta.Label = raw.Label
	}
	if meta.BlockID != "" && meta.BlockID != blockID {
		return RexBlockMeta{}, false
	}

	appendCWD := func(c string) {
		if c != "" {
			meta.CWDs = append(meta.CWDs, c)
		}
	}

	// best-effort process cwds
	func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		out, err := exec.CommandContext(ctx, "rex", "block", "call", "-b", blockID, "process").Output()
		if err != nil {
			return
		}
		var proc struct {
			Foreground struct {
				Cwd string `json:"cwd"`
			} `json:"foreground"`
			Child struct {
				Cwd string `json:"cwd"`
			} `json:"child"`
			Ancestors []struct {
				Cwd string `json:"cwd"`
			} `json:"ancestors"`
		}
		if err := json.Unmarshal(bytes.TrimSpace(out), &proc); err != nil {
			return
		}
		appendCWD(proc.Foreground.Cwd)
		appendCWD(proc.Child.Cwd)
		for _, a := range proc.Ancestors {
			appendCWD(a.Cwd)
		}
	}()

	// best-effort pwd
	func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		out, err := exec.CommandContext(ctx, "rex", "block", "call", "-b", blockID, "pwd").Output()
		if err != nil {
			return
		}
		var res struct {
			Pwd string `json:"pwd"`
		}
		if err := json.Unmarshal(bytes.TrimSpace(out), &res); err != nil || res.Pwd == "" {
			return
		}
		pwd := res.Pwd
		if strings.HasPrefix(strings.ToLower(pwd), "file://") {
			if u, err := url.Parse(pwd); err == nil {
				p := u.Path
				if len(p) >= 3 && p[0] == '/' && ((p[1] >= 'A' && p[1] <= 'Z') || (p[1] >= 'a' && p[1] <= 'z')) && p[2] == ':' {
					p = p[1:]
				}
				if p != "" {
					pwd = p
				}
			}
		}
		appendCWD(pwd)
	}()

	// best-effort title
	func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		out, err := exec.CommandContext(ctx, "rex", "block", "call", "-b", blockID, "title").Output()
		if err != nil {
			return
		}
		var res struct {
			Title string `json:"title"`
		}
		if err := json.Unmarshal(bytes.TrimSpace(out), &res); err == nil {
			meta.Title = res.Title
		}
	}()

	return meta, true
}

// RexLayout creates the Tab-1 right split running `swarmctl tui --run <id>` and
// ensures the shared delivery daemon is running.
func RexLayout(runDir, coordBlock, ratio string) (map[string]any, error) {
	plan, err := store.LoadPlan(runDir)
	if err != nil {
		return nil, err
	}
	if coordBlock == "" {
		coordBlock = os.Getenv("REX_BLOCK")
	}
	if coordBlock == "" {
		coordBlock = plan.CoordBlockID
	}
	if coordBlock == "" {
		return nil, errors.New("no coordinator block: pass --coord-block or set $REX_BLOCK")
	}
	if ratio == "" {
		ratio = "45"
	}
	args := []string{"split", "-b", coordBlock, "--split=right", "--ratio", ratio,
		"--label", "Swarm Board", "--focus=false", "--json"}
	args = append(args, rexJSONEnvArgs()...)
	args = append(args, "--", selfBin(), "tui", "--run", plan.RunID)
	res, err := runRexJSON(args...)
	if err != nil {
		return nil, err
	}
	boardBlock := res.BlockID
	if len(res.BlockIDs) > 0 {
		boardBlock = res.BlockIDs[0]
	}
	coordBlockID, boardBlockID := coordBlock, boardBlock
	if _, err := store.UpdatePlan(runDir, func(p *store.Plan) error {
		p.CoordBlockID = coordBlockID
		p.BoardBlockID = boardBlockID
		return nil
	}); err != nil {
		return nil, err
	}
	// set coordinator rex block id if empty
	_, _ = store.UpdateRoster(runDir, func(roster *store.Roster) error {
		for i := range roster.Members {
			if roster.Members[i].ID == "coordinator" && roster.Members[i].RexBlockID == "" {
				roster.Members[i].RexBlockID = coordBlock
				roster.Members[i].UpdatedAt = store.NowUTC()
			}
		}
		return nil
	})
	out := map[string]any{"coord_block_id": coordBlock, "board_block_id": boardBlock, "window_id": res.WindowID}
	if EnsureDaemonFunc != nil {
		si, err := EnsureDaemonFunc(runDir, plan.RunID, "rex", plan.CoordThreadID)
		if err != nil {
			return nil, err
		}
		if si != nil {
			out["daemon_pid"] = si.PID
			out["daemon_port"] = si.Port
		}
	}
	return out, nil
}

// ---------- Rex spawn ----------

type RexSpawnOpts struct {
	RunDir     string
	ID         string
	RoleGroup  string
	Agent      string
	Model      string
	Cwd        string
	BriefFile  string
	DshProfile string
	ScrubEnv   bool
	KeepEnv    []string
}

// RexBlockAlive reports whether a rex block currently exists.
func RexBlockAlive(blockID string) bool {
	return rexBlockAlive(blockID)
}

func rexBlockAlive(blockID string) bool {
	if err := validateRexID(blockID); err != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, "rex", "block", "inspect", blockID, "--json").Run() == nil
}

func rexBlockRunning(blockID string) bool {
	if !rexBlockAlive(blockID) {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "rex", "block", "call", "-b", blockID, "process").Output()
	if err != nil {
		// Fail safe: if inspect succeeded and process call isn't supported or timed out,
		// treat as active rather than launching a duplicate worker.
		return true
	}
	var proc map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(out), &proc); err != nil {
		return true
	}
	if v, exists := proc["last_exit"]; exists && v != nil {
		return false
	}
	return true
}

// RexSpawn spawns a worker, serialized per run so concurrent spawns choose
// distinct anchors/layouts and never duplicate roster writes.
func RexSpawn(opts RexSpawnOpts) (map[string]any, error) {
	var result map[string]any
	err := store.WithNamedLock(opts.RunDir, "spawn.lock", func() error {
		res, err := rexSpawnLocked(opts)
		if err != nil {
			return err
		}
		result = res
		return nil
	})
	return result, err
}

func rexSpawnLocked(opts RexSpawnOpts) (map[string]any, error) {
	id := store.NormalizeID(opts.ID)
	if err := store.ValidateMemberID(id); err != nil {
		return nil, err
	}
	roleGroup := opts.RoleGroup
	if roleGroup == "" {
		roleGroup = id
	}
	if err := store.ValidateRoleGroup(roleGroup); err != nil {
		return nil, err
	}
	briefFile := opts.BriefFile
	if briefFile != "" {
		abs, err := filepath.Abs(briefFile)
		if err != nil {
			return nil, fmt.Errorf("resolve brief file: %w", err)
		}
		briefFile = abs
		if _, err := os.ReadFile(briefFile); err != nil {
			return nil, fmt.Errorf("read brief file: %w", err)
		}
	}
	plan, err := store.LoadPlan(opts.RunDir)
	if err != nil {
		return nil, err
	}
	roster, err := store.LoadRoster(opts.RunDir)
	if err != nil {
		return nil, err
	}
	for _, m := range roster.Members {
		if m.ID == id && m.RexBlockID != "" && rexBlockRunning(m.RexBlockID) {
			return nil, fmt.Errorf("member @%s is already active in rex block %s", id, m.RexBlockID)
		}
	}
	if _, err := BuildAgentCmdWithOpts(opts.Agent, opts.Model, "", opts.DshProfile, nil); err != nil {
		return nil, err
	}
	cwd := opts.Cwd
	if cwd == "" {
		cwd = plan.ProjectDir
	}
	if abs, err := filepath.Abs(cwd); err == nil {
		cwd = abs
	}

	workerArgs := []string{"worker-wrap", "--run", plan.RunID, "--id", id, "--agent", opts.Agent}
	if opts.Model != "" {
		workerArgs = append(workerArgs, "--model", opts.Model)
	}
	if briefFile != "" {
		workerArgs = append(workerArgs, "--brief-file", briefFile)
	}
	if opts.DshProfile != "" {
		workerArgs = append(workerArgs, "--dsh-profile", opts.DshProfile)
	}
	if opts.ScrubEnv {
		workerArgs = append(workerArgs, "--scrub-env")
	}
	if len(opts.KeepEnv) > 0 {
		workerArgs = append(workerArgs, "--keep-env", strings.Join(opts.KeepEnv, ","))
	}

	existing := []store.Member{}
	maxIdx := 0
	isUpdate := false
	instanceIndex := 1
	for _, m := range roster.Members {
		if m.RoleGroup == roleGroup && m.InstanceIndex > maxIdx {
			maxIdx = m.InstanceIndex
		}
		if m.ID == id {
			isUpdate = true
			if m.InstanceIndex > 0 {
				instanceIndex = m.InstanceIndex
			}
		}
		if m.RoleGroup == roleGroup && m.RexBlockID != "" && m.Status != "killed" && m.ID != id {
			existing = append(existing, m)
		}
	}
	if !isUpdate {
		instanceIndex = maxIdx + 1
	}
	sort.Slice(existing, func(i, j int) bool { return existing[i].InstanceIndex < existing[j].InstanceIndex })

	// Verify anchors live backwards and use the highest-index surviving block.
	anchor := store.Member{}
	liveCount := 0
	for i := len(existing) - 1; i >= 0; i-- {
		if rexBlockAlive(existing[i].RexBlockID) {
			liveCount++
			if anchor.ID == "" {
				anchor = existing[i]
			}
		}
	}

	now := store.NowUTC()
	wtPath, branch, isolation := detectWorktreeMeta(plan, cwd, id)
	// Reserve member before invoking rex so a fast worker cannot race roster creation.
	_, err = store.UpdateRoster(opts.RunDir, func(roster *store.Roster) error {
		for i := range roster.Members {
			if roster.Members[i].ID == id {
				m := &roster.Members[i]
				m.RoleGroup = roleGroup
				m.InstanceIndex = instanceIndex
				m.Agent = opts.Agent
				m.Provider = opts.Agent
				if opts.Model != "" {
					m.Model = opts.Model
				}
				m.Status = "working"
				m.UpdatedAt = now
				if m.WorktreePath == "" && wtPath != "" {
					m.WorktreePath = wtPath
					m.Branch = branch
					m.Isolation = isolation
				}
				return nil
			}
		}
		roster.Members = append(roster.Members, store.Member{
			ID: id, RoleGroup: roleGroup, InstanceIndex: instanceIndex,
			Agent: opts.Agent, Provider: opts.Agent, Model: opts.Model,
			Options: map[string]any{}, Isolation: isolation, Branch: branch, WorktreePath: wtPath,
			Status: "working", Round: 1, UpdatedAt: now,
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	markError := func(cause error) error {
		_, _ = store.UpdateRoster(opts.RunDir, func(roster *store.Roster) error {
			for i := range roster.Members {
				if roster.Members[i].ID == id {
					roster.Members[i].Status = "error"
					roster.Members[i].UpdatedAt = store.NowUTC()
				}
			}
			return nil
		})
		return cause
	}

	envArgs := append(rexJSONEnvArgs(), "--env", "SWARM_OWNER=swarm:"+plan.RunID+":"+id)
	var res *rexSplitResult
	if anchor.ID == "" {
		args := []string{"window", "new", "role:" + roleGroup, "-c", cwd, "--keep-open", "--focus=false", "--json"}
		args = append(args, envArgs...)
		args = append(args, "--", selfBin())
		args = append(args, workerArgs...)
		res, err = runRexJSON(args...)
	} else {
		dir := "below"
		if liveCount%2 == 1 {
			dir = "right"
		}
		args := []string{"split", "-b", anchor.RexBlockID, "--split=" + dir, "-c", cwd,
			"--keep-open", "--focus=false", "--label", "@" + id, "--json"}
		args = append(args, envArgs...)
		args = append(args, "--", selfBin())
		args = append(args, workerArgs...)
		res, err = runRexJSON(args...)
		if err == nil && res.WindowID == "" {
			res.WindowID = anchor.RexWindowID
		}
	}
	if err != nil {
		return nil, markError(err)
	}

	blockID := res.BlockID
	if len(res.BlockIDs) > 0 {
		blockID = res.BlockIDs[0]
	}
	if blockID != "" {
		_ = exec.Command("rex", "block", "rename", blockID, "@"+id).Run()
	}

	status := "working"
	_, err = store.UpdateRoster(opts.RunDir, func(roster *store.Roster) error {
		for i := range roster.Members {
			if roster.Members[i].ID == id {
				m := &roster.Members[i]
				m.RexWindowID = res.WindowID
				m.RexBlockID = blockID
				m.UpdatedAt = store.NowUTC()
				// A very fast child may already have reached a terminal state;
				// never clobber it back to working.
				status = m.Status
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"id": id, "role_group": roleGroup, "instance_index": instanceIndex,
		"rex_window_id": res.WindowID, "rex_block_id": blockID, "status": status,
	}, nil
}

func detectWorktreeMeta(plan *store.Plan, cwd, id string) (path, branch, isolation string) {
	base := filepath.Join(store.WorktreesRoot(plan.ProjectSlug, plan.RunID), id)
	absBase, _ := filepath.Abs(base)
	absCwd, _ := filepath.Abs(cwd)
	if absCwd == absBase {
		return cwd, "swarm/" + plan.RunID + "/" + id, "worktree"
	}
	return "", "", "shared"
}

// ---------- Rex focus & close ----------

func RexFocus(windowID, blockID string) error {
	if windowID == "" && blockID == "" {
		return errors.New("nothing to focus")
	}
	if windowID != "" {
		if err := validateRexID(windowID); err != nil {
			return err
		}
	}
	if blockID != "" {
		if err := validateRexID(blockID); err != nil {
			return err
		}
	}
	if windowID != "" {
		if err := exec.Command("rex", "focus", windowID).Run(); err != nil {
			return err
		}
	}
	if blockID != "" {
		return exec.Command("rex", "focus", blockID).Run()
	}
	return nil
}

func RexCloseBlocks(blockIDs []string) error {
	var errs []string
	for _, id := range blockIDs {
		if id == "" {
			continue
		}
		if err := validateRexID(id); err != nil {
			errs = append(errs, err.Error())
			continue
		}
		if err := exec.Command("rex", "block", "close", id).Run(); err != nil {
			errs = append(errs, err.Error())
		}
	}
	if len(errs) > 0 {
		return errors.New(strings.Join(errs, "; "))
	}
	return nil
}
