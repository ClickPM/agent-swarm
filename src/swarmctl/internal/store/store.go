package store

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

func SwarmHome() string {
	var h string
	if v := os.Getenv("SWARM_HOME"); v != "" {
		h = v
	} else if home, err := os.UserHomeDir(); err == nil {
		h = filepath.Join(home, ".agent-swarm")
	} else {
		h = ".agent-swarm"
	}
	if abs, err := filepath.Abs(h); err == nil {
		return abs
	}
	return h
}

var ErrLocked = errors.New("lock already held")

const MaxRecordBytes = 2 << 20

var strictIDRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

func ValidateID(kind, id string) error {
	if id == "" {
		return fmt.Errorf("empty %s id", kind)
	}
	if strings.Contains(id, "..") || !strictIDRe.MatchString(id) {
		return fmt.Errorf("invalid %s id %q", kind, id)
	}
	return nil
}

func ValidateMemberID(id string) error  { return ValidateID("member", id) }
func ValidateRoleGroup(id string) error { return ValidateID("role group", id) }

func RunsRoot(slug string) string {
	return filepath.Join(SwarmHome(), "runs", slug)
}

func RunDir(slug, runID string) string {
	return filepath.Join(RunsRoot(slug), runID)
}

func WorktreesRoot(slug, runID string) string {
	return filepath.Join(SwarmHome(), "worktrees", slug, runID)
}

func WorktreePath(slug, runID, memberID string) string {
	return filepath.Join(WorktreesRoot(slug, runID), memberID)
}

var slugRe = regexp.MustCompile(`[^a-z0-9]+`)

func ProjectSlug(dir string) string {
	base := filepath.Base(strings.TrimRight(dir, string(filepath.Separator)+"/"))
	if base == "" || base == "." || base == "/" {
		base = "project"
	}
	s := strings.ToLower(base)
	s = slugRe.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-")
	if s == "" {
		s = "project"
	}
	return s
}

func NewRunID() string {
	b := make([]byte, 2)
	_, _ = rand.Read(b)
	return time.Now().UTC().Format("20060102-150405") + "-" + hex.EncodeToString(b)
}

func ValidateRunID(runID string) error { return ValidateID("run", runID) }

// FindRunDir locates <SWARM_HOME>/runs/*/<runID> verifying plan.json exists.
func FindRunDir(runID string) (string, error) {
	if err := ValidateRunID(runID); err != nil {
		return "", err
	}
	runsBase := filepath.Join(SwarmHome(), "runs")
	entries, err := os.ReadDir(runsBase)
	if err != nil {
		return "", fmt.Errorf("run %q not found under %s", runID, runsBase)
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		candidate := filepath.Join(runsBase, entry.Name(), runID)
		if st, err := os.Stat(filepath.Join(candidate, "plan.json")); err == nil && !st.IsDir() {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("run %q not found under %s", runID, runsBase)
}

func nowUTC() string { return time.Now().UTC().Format(time.RFC3339) }

func NowUTC() string { return nowUTC() }

// AtomicWriteFile writes data atomically: temp file in same dir, sync, rename.
func AtomicWriteFile(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := createTempFile(dir, ".tmp-", perm)
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := applyFilePerm(tmpName, perm); err != nil {
		return err
	}
	if err := renameAtomic(tmpName, path); err != nil {
		return err
	}
	if perm&0o077 == 0 {
		return restrictOwnerOnly(path)
	}
	return nil
}

// withLock executes fn while holding the per-run exclusive lock.
func withLock(runDir string, fn func() error) error {
	if err := os.MkdirAll(runDir, 0o755); err != nil {
		return err
	}
	lf, err := os.OpenFile(filepath.Join(runDir, ".lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer lf.Close()
	if err := lockFile(lf); err != nil {
		return err
	}
	defer unlockFile(lf)
	return fn()
}

func WithLock(runDir string, fn func() error) error { return withLock(runDir, fn) }

func writeJSONLocked(runDir, name string, v any, perm os.FileMode) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return AtomicWriteFile(filepath.Join(runDir, name), append(data, '\n'), perm)
}

func LoadPlan(runDir string) (*Plan, error) {
	data, err := readFileShared(filepath.Join(runDir, "plan.json"))
	if err != nil {
		return nil, err
	}
	var p Plan
	if err := json.Unmarshal(data, &p); err != nil {
		return nil, err
	}
	if p.Threads == nil {
		p.Threads = []Thread{}
	}
	if p.Ownership == nil {
		p.Ownership = map[string][]string{}
	}
	return &p, nil
}

func SavePlan(runDir string, p *Plan) error {
	return withLock(runDir, func() error {
		return writeJSONLocked(runDir, "plan.json", p, 0o644)
	})
}

func LoadRoster(runDir string) (*Roster, error) {
	data, err := readFileShared(filepath.Join(runDir, "roster.json"))
	if err != nil {
		return nil, err
	}
	var r Roster
	if err := json.Unmarshal(data, &r); err != nil {
		return nil, err
	}
	if r.Members == nil {
		r.Members = []Member{}
	}
	return &r, nil
}

func SaveRoster(runDir string, r *Roster) error {
	r.UpdatedAt = nowUTC()
	return withLock(runDir, func() error {
		return writeJSONLocked(runDir, "roster.json", r, 0o644)
	})
}

// UpdatePlan performs a locked read-modify-write of plan.json.
func UpdatePlan(runDir string, fn func(*Plan) error) (*Plan, error) {
	var out *Plan
	err := withLock(runDir, func() error {
		data, err := readFileShared(filepath.Join(runDir, "plan.json"))
		if err != nil {
			return err
		}
		var p Plan
		if err := json.Unmarshal(data, &p); err != nil {
			return err
		}
		if p.Threads == nil {
			p.Threads = []Thread{}
		}
		if p.Ownership == nil {
			p.Ownership = map[string][]string{}
		}
		if err := fn(&p); err != nil {
			return err
		}
		if err := writeJSONLocked(runDir, "plan.json", &p, 0o644); err != nil {
			return err
		}
		out = &p
		return nil
	})
	return out, err
}

// UpdateRoster performs a locked read-modify-write of roster.json.
func UpdateRoster(runDir string, fn func(*Roster) error) (*Roster, error) {
	var out *Roster
	err := withLock(runDir, func() error {
		var r Roster
		data, err := readFileShared(filepath.Join(runDir, "roster.json"))
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		if err == nil {
			if err := json.Unmarshal(data, &r); err != nil {
				return err
			}
		}
		if r.Members == nil {
			r.Members = []Member{}
		}
		if err := fn(&r); err != nil {
			return err
		}
		r.UpdatedAt = nowUTC()
		if err := writeJSONLocked(runDir, "roster.json", &r, 0o644); err != nil {
			return err
		}
		out = &r
		return nil
	})
	return out, err
}

type InitOptions struct {
	ProjectDir    string
	Title         string
	Line          string
	Runtime       string
	T3Mode        string
	CoordThreadID string
	CoordBlockID  string
	CoordAgent    string
	CoordProvider string
	CoordModel    string
}

// InitRun creates the run directory, plan.json, roster.json (with a default
// coordinator member), first board post, and the <SWARM_HOME>/latest-run file.
func InitRun(opts InitOptions) (string, *Plan, error) {
	abs, err := filepath.Abs(opts.ProjectDir)
	if err != nil {
		abs = opts.ProjectDir
	}
	slug := ProjectSlug(abs)
	runID := NewRunID()
	runDir := RunDir(slug, runID)
	if err := os.MkdirAll(runDir, 0o755); err != nil {
		return "", nil, err
	}
	coordBlock := opts.CoordBlockID
	if coordBlock == "" && opts.Runtime == "rex" {
		coordBlock = os.Getenv("REX_BLOCK")
	}
	plan := &Plan{
		RunID:         runID,
		ProjectSlug:   slug,
		ProjectDir:    abs,
		Runtime:       opts.Runtime,
		T3Mode:        opts.T3Mode,
		CoordThreadID: opts.CoordThreadID,
		CoordBlockID:  coordBlock,
		CreatedAt:     nowUTC(),
		Status:        "active",
		Goal:          Goal{Title: opts.Title, Line: opts.Line},
		Threads:       []Thread{},
		Ownership:     map[string][]string{},
	}
	provider := opts.CoordProvider
	if provider == "" {
		provider = opts.CoordAgent
	}
	roster := &Roster{UpdatedAt: nowUTC(), Members: []Member{
		{
			ID:            "coordinator",
			RoleGroup:     "coordinator",
			InstanceIndex: 1,
			Agent:         opts.CoordAgent,
			Provider:      provider,
			Model:         opts.CoordModel,
			Options:       map[string]any{},
			Isolation:     "shared",
			RexBlockID:    coordBlock,
			T3ThreadID:    opts.CoordThreadID,
			Status:        "working",
			Round:         1,
			LastSeq:       1,
			ReadSeq:       1,
			UpdatedAt:     nowUTC(),
		},
	}}
	err = withLock(runDir, func() error {
		if err := writeJSONLocked(runDir, "plan.json", plan, 0o644); err != nil {
			return err
		}
		if err := writeJSONLocked(runDir, "roster.json", roster, 0o644); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return "", nil, err
	}
	if err := AtomicWriteFile(filepath.Join(SwarmHome(), "latest-run"), []byte(runID+"\n"), 0o644); err != nil {
		return "", nil, err
	}
	return runDir, plan, nil
}

// NormalizeID trims whitespace and strips a leading '@'.
func NormalizeID(id string) string {
	return strings.TrimPrefix(strings.TrimSpace(id), "@")
}

// NormalizeTargets splits comma lists, normalizes ids, dedupes, defaults to ["all"].
// Invalid target elements (empty, malformed ids) are rejected with an error.
func NormalizeTargets(input []string) ([]string, error) {
	if len(input) == 0 {
		return []string{"all"}, nil
	}
	seen := map[string]bool{}
	out := []string{}
	for _, item := range input {
		if strings.TrimSpace(item) == "" {
			return nil, errors.New("invalid target: empty target element")
		}
		for _, part := range strings.Split(item, ",") {
			p := NormalizeID(part)
			if p == "" {
				return nil, fmt.Errorf("invalid target in %q: empty target", item)
			}
			if p != "all" {
				if err := ValidateID("target", p); err != nil {
					return nil, err
				}
			}
			if !seen[p] {
				seen[p] = true
				out = append(out, p)
			}
		}
	}
	return out, nil
}

type PostInput struct {
	From    string
	To      []string
	Channel string
	Tag     string
	Body    string
	Sticky  bool
}

var testAfterBoardAppendHook func() error

// AppendPost appends a post to board.jsonl under the run lock with strictly
// monotonic seq, updates the sender's roster last_seq, and returns the post.
func AppendPost(runDir string, in PostInput) (*Post, error) {
	if in.From = NormalizeID(in.From); in.From == "" {
		in.From = "human"
	}
	if err := ValidateMemberID(in.From); err != nil {
		return nil, err
	}
	if in.Tag == "" {
		in.Tag = "note"
	}
	if !ValidTag(in.Tag) {
		return nil, fmt.Errorf("invalid tag %q (allowed: plan, brief, result, review, broadcast, blocker, monitor, escalate, done, note)", in.Tag)
	}
	if in.Channel == "" {
		in.Channel = "main"
	}
	to, err := NormalizeTargets(in.To)
	if err != nil {
		return nil, err
	}
	if len(in.Body) > MaxRecordBytes {
		return nil, fmt.Errorf("post body size %d exceeds maximum %d bytes", len(in.Body), MaxRecordBytes)
	}
	body, redacted := RedactSecrets(in.Body)

	var post *Post
	err = withLock(runDir, func() error {
		boardPath := filepath.Join(runDir, "board.jsonl")

		// Validate roster before touching the board so metadata corruption never
		// leaves a phantom post behind.
		var roster *Roster
		rosterPath := filepath.Join(runDir, "roster.json")
		rosterData, rosterErr := readFileShared(rosterPath)
		if rosterErr != nil && !os.IsNotExist(rosterErr) {
			return rosterErr
		}
		if rosterErr == nil {
			var r Roster
			if err := json.Unmarshal(rosterData, &r); err != nil {
				return fmt.Errorf("load roster before append: %w", err)
			}
			roster = &r
		}

		if err := repairBoardTailLocked(boardPath); err != nil {
			return err
		}
		st, statErr := os.Stat(boardPath)
		if statErr != nil && !os.IsNotExist(statErr) {
			return statErr
		}
		existed := statErr == nil
		origSize := int64(0)
		if existed {
			origSize = st.Size()
		}
		maxSeq, err := maxSeqLocked(runDir)
		if err != nil {
			return err
		}
		p := Post{
			Seq:     maxSeq + 1,
			Ts:      nowUTC(),
			From:    in.From,
			To:      to,
			Channel: in.Channel,
			Tag:     in.Tag,
			Body:    body,
			Meta:    PostMeta{Sticky: in.Sticky || in.Tag == "broadcast", Redacted: redacted},
		}
		line, err := json.Marshal(p)
		if err != nil {
			return err
		}
		if len(line)+1 > MaxRecordBytes {
			return fmt.Errorf("post record size %d exceeds maximum %d bytes", len(line)+1, MaxRecordBytes)
		}
		f, err := os.OpenFile(boardPath, os.O_CREATE|os.O_RDWR, 0o644)
		if err != nil {
			return err
		}
		rollback := func() {
			_ = f.Truncate(origSize)
			_ = f.Sync()
			_ = f.Close()
			if !existed {
				_ = os.Remove(boardPath)
			}
		}
		if _, err := f.Seek(0, io.SeekEnd); err != nil {
			rollback()
			return err
		}
		if _, err := f.Write(append(line, '\n')); err != nil {
			rollback()
			return err
		}
		if err := f.Sync(); err != nil {
			rollback()
			return err
		}
		if testAfterBoardAppendHook != nil {
			if err := testAfterBoardAppendHook(); err != nil {
				rollback()
				return err
			}
		}
		if roster != nil {
			changed := false
			for i := range roster.Members {
				if roster.Members[i].ID == in.From {
					roster.Members[i].LastSeq = p.Seq
					roster.Members[i].UpdatedAt = nowUTC()
					changed = true
				}
			}
			if changed {
				roster.UpdatedAt = nowUTC()
				if err := writeJSONLocked(runDir, "roster.json", roster, 0o644); err != nil {
					rollback()
					return err
				}
			}
		}
		if err := f.Close(); err != nil {
			return err
		}
		post = &p
		return nil
	})
	return post, err
}

func repairBoardTailLocked(boardPath string) error {
	st, err := os.Stat(boardPath)
	if os.IsNotExist(err) || (err == nil && st.Size() == 0) {
		return nil
	}
	if err != nil {
		return err
	}
	f, err := os.OpenFile(boardPath, os.O_RDWR, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	buf := make([]byte, 1)
	if _, err := f.ReadAt(buf, st.Size()-1); err != nil {
		return err
	}
	if buf[0] == '\n' {
		return nil
	}
	lastNL := int64(-1)
	const chunkSize = 8192
	for end := st.Size(); end > 0 && lastNL < 0; {
		start := end - chunkSize
		if start < 0 {
			start = 0
		}
		chunk := make([]byte, end-start)
		if _, err := f.ReadAt(chunk, start); err != nil {
			return err
		}
		for i := len(chunk) - 1; i >= 0; i-- {
			if chunk[i] == '\n' {
				lastNL = start + int64(i)
				break
			}
		}
		end = start
	}
	trunc := int64(0)
	if lastNL >= 0 {
		trunc = lastNL + 1
	}
	if err := f.Truncate(trunc); err != nil {
		return err
	}
	return f.Sync()
}

// ReadLatestRun reads the latest-run pointer using sharing-safe reads.
func ReadLatestRun() (string, error) {
	data, err := readFileShared(filepath.Join(SwarmHome(), "latest-run"))
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(data)), nil
}

func maxSeqLocked(runDir string) (int64, error) {
	f, err := os.Open(filepath.Join(runDir, "board.jsonl"))
	if os.IsNotExist(err) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	defer f.Close()
	var max int64
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var p Post
		if json.Unmarshal([]byte(line), &p) == nil && p.Seq > max {
			max = p.Seq
		}
	}
	return max, scanner.Err()
}

// ReadPostBySeq locates a single board record by sequence number.
func ReadPostBySeq(runDir string, seq int64) (*Post, error) {
	f, err := os.Open(filepath.Join(runDir, "board.jsonl"))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var p Post
		if err := json.Unmarshal([]byte(line), &p); err != nil {
			return nil, fmt.Errorf("corrupt board.jsonl record: %w", err)
		}
		if p.Seq == seq {
			return &p, nil
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return nil, fmt.Errorf("post #%d not found", seq)
}

type ReadFilter struct {
	Since   int64
	To      string
	From    string
	Tag     string
	Channel string
	Tail    int
}

func ReadPosts(runDir string, filter ReadFilter) ([]Post, error) {
	f, err := os.Open(filepath.Join(runDir, "board.jsonl"))
	if os.IsNotExist(err) {
		return []Post{}, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	posts := []Post{}
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var p Post
		if err := json.Unmarshal([]byte(line), &p); err != nil {
			return nil, fmt.Errorf("corrupt board.jsonl record: %w", err)
		}
		if filter.Since > 0 && p.Seq <= filter.Since {
			continue
		}
		if filter.To != "" {
			want := NormalizeID(filter.To)
			found := false
			for _, t := range p.To {
				if NormalizeID(t) == want {
					found = true
					break
				}
			}
			if !found {
				continue
			}
		}
		if filter.From != "" && NormalizeID(filter.From) != NormalizeID(p.From) {
			continue
		}
		if filter.Tag != "" && p.Tag != filter.Tag {
			continue
		}
		if filter.Channel != "" && p.Channel != filter.Channel {
			continue
		}
		posts = append(posts, p)
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if filter.Tail > 0 && len(posts) > filter.Tail {
		posts = posts[len(posts)-filter.Tail:]
	}
	return posts, nil
}

func LatestSeq(runDir string) int64 {
	posts, err := ReadPosts(runDir, ReadFilter{Tail: 1})
	if err != nil || len(posts) == 0 {
		return 0
	}
	return posts[len(posts)-1].Seq
}

func LoadServerInfo(runDir string) (*ServerInfo, error) {
	data, err := readFileShared(filepath.Join(runDir, "server.json"))
	if err != nil {
		return nil, err
	}
	var s ServerInfo
	if err := json.Unmarshal(data, &s); err != nil {
		return nil, err
	}
	return &s, nil
}

func SaveServerInfo(runDir string, s *ServerInfo) error {
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return AtomicWriteFile(filepath.Join(runDir, "server.json"), append(data, '\n'), 0o600)
}

func RemoveServerInfo(runDir string) {
	_ = os.Remove(filepath.Join(runDir, "server.json"))
}
