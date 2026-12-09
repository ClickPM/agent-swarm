package worktree

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"agent-swarm/swarmctl/internal/router"
	"agent-swarm/swarmctl/internal/store"
)

func git(dir string, args ...string) (string, error) {
	out, err := gitBytes(dir, args...)
	return strings.TrimSpace(string(out)), err
}

func gitBytes(dir string, args ...string) ([]byte, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	return cmd.CombinedOutput()
}

// gitRaw preserves leading whitespace (critical for porcelain status) — only
// trailing newlines are trimmed.
func gitRaw(dir string, args ...string) (string, error) {
	out, err := gitBytes(dir, args...)
	return strings.TrimRight(string(out), "\r\n"), err
}

func BranchName(runID, memberID string) string {
	return "swarm/" + runID + "/" + memberID
}

func validateMemberID(id string) error { return store.ValidateMemberID(id) }

type CreateOpts struct {
	RunDir   string
	MemberID string
	BaseRef  string
	Branch   string
}

type CreateResult struct {
	MemberID     string `json:"member_id"`
	WorktreePath string `json:"worktree_path"`
	Branch       string `json:"branch"`
	Isolation    string `json:"isolation"`
}

// Create creates a git worktree + branch for a member.
func Create(opts CreateOpts) (*CreateResult, error) {
	plan, err := store.LoadPlan(opts.RunDir)
	if err != nil {
		return nil, err
	}
	if err := store.ValidateRunID(plan.RunID); err != nil {
		return nil, err
	}
	id := store.NormalizeID(opts.MemberID)
	if err := validateMemberID(id); err != nil {
		return nil, err
	}
	base := opts.BaseRef
	if base == "" {
		base = "HEAD"
	}
	if strings.HasPrefix(base, "-") {
		return nil, fmt.Errorf("invalid base ref %q", base)
	}
	branch := opts.Branch
	if branch == "" {
		branch = BranchName(plan.RunID, id)
	}
	if strings.HasPrefix(branch, "-") {
		return nil, fmt.Errorf("invalid branch %q", branch)
	}
	baseOID, err := git(plan.ProjectDir, "rev-parse", "--verify", base+"^{commit}")
	if err != nil {
		return nil, fmt.Errorf("resolve base ref %q: %w: %s", base, err, baseOID)
	}
	if out, err := git(plan.ProjectDir, "check-ref-format", "--branch", branch); err != nil {
		return nil, fmt.Errorf("invalid branch %q: %w: %s", branch, err, out)
	}
	wtPath := store.WorktreePath(plan.ProjectSlug, plan.RunID, id)
	if err := os.MkdirAll(filepath.Dir(wtPath), 0o755); err != nil {
		return nil, err
	}
	if out, err := git(plan.ProjectDir, "worktree", "add", "-b", branch, "--", wtPath, baseOID); err != nil {
		return nil, fmt.Errorf("git worktree add: %v: %s", err, out)
	}

	if _, err := store.UpdateRoster(opts.RunDir, func(roster *store.Roster) error {
		found := false
		for i := range roster.Members {
			if roster.Members[i].ID == id {
				roster.Members[i].WorktreePath = wtPath
				roster.Members[i].Branch = branch
				roster.Members[i].Isolation = "worktree"
				roster.Members[i].UpdatedAt = store.NowUTC()
				found = true
			}
		}
		if !found {
			roster.Members = append(roster.Members, store.Member{
				ID: id, RoleGroup: id, InstanceIndex: 1,
				Options: map[string]any{}, Isolation: "worktree",
				Branch: branch, WorktreePath: wtPath,
				Status: "waiting", Round: 1, UpdatedAt: store.NowUTC(),
			})
		}
		return nil
	}); err != nil {
		return nil, err
	}
	return &CreateResult{MemberID: id, WorktreePath: wtPath, Branch: branch, Isolation: "worktree"}, nil
}

type Info struct {
	MemberID     string `json:"member_id"`
	WorktreePath string `json:"worktree_path"`
	Branch       string `json:"branch"`
	HeadSHA      string `json:"head_sha"`
	Dirty        bool   `json:"dirty"`
}

type gitWorktreeEntry struct {
	Path     string
	HEAD     string
	Branch   string
	Detached bool
	Bare     bool
	Prunable bool
}

func listGitWorktrees(projectDir string) ([]gitWorktreeEntry, error) {
	out, err := gitBytes(projectDir, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return nil, fmt.Errorf("git worktree list: %w: %s", err, strings.TrimSpace(string(out)))
	}
	parts := bytes.Split(out, []byte{0})
	entries := []gitWorktreeEntry{}
	cur := gitWorktreeEntry{}
	have := false
	flush := func() {
		if have && cur.Path != "" {
			entries = append(entries, cur)
		}
		cur = gitWorktreeEntry{}
		have = false
	}
	for _, raw := range parts {
		line := string(raw)
		if line == "" {
			flush()
			continue
		}
		have = true
		switch {
		case strings.HasPrefix(line, "worktree "):
			cur.Path = strings.TrimPrefix(line, "worktree ")
		case strings.HasPrefix(line, "HEAD "):
			cur.HEAD = strings.TrimPrefix(line, "HEAD ")
		case strings.HasPrefix(line, "branch refs/heads/"):
			cur.Branch = strings.TrimPrefix(line, "branch refs/heads/")
		case line == "detached":
			cur.Detached = true
		case line == "bare":
			cur.Bare = true
		case strings.HasPrefix(line, "prunable"):
			cur.Prunable = true
		}
	}
	flush()
	return entries, nil
}

func canonicalPath(path string) string {
	if path == "" {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return resolved
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return path
	}
	// The leaf may not exist yet; resolve symlinks of the deepest existing
	// parent and re-join the leaf so comparisons stay canonical.
	if resolvedDir, err := filepath.EvalSymlinks(filepath.Dir(abs)); err == nil {
		return filepath.Join(resolvedDir, filepath.Base(abs))
	}
	return abs
}

func samePath(a, b string) bool { return canonicalPath(a) == canonicalPath(b) }
func pathUnder(path, root string) bool {
	if path == "" || root == "" {
		return false
	}
	p, r := canonicalPath(path), canonicalPath(root)
	rel, err := filepath.Rel(r, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// scanTargets merges roster targets, registered git worktrees, and orphan
// directories under the run worktree root.
func scanTargets(plan *store.Plan, roster *store.Roster) ([]Info, map[string]bool, error) {
	out := []Info{}
	byMember := map[string]int{}
	byPath := map[string]int{}
	addOrMerge := func(info Info) {
		cp := canonicalPath(info.WorktreePath)
		if ix, ok := byPath[cp]; ok && cp != "" {
			if out[ix].MemberID == "" {
				out[ix].MemberID = info.MemberID
			}
			if out[ix].Branch == "" {
				out[ix].Branch = info.Branch
			}
			return
		}
		if ix, ok := byMember[info.MemberID]; ok && info.MemberID != "" {
			if out[ix].WorktreePath == "" {
				out[ix].WorktreePath = info.WorktreePath
				byPath[canonicalPath(info.WorktreePath)] = ix
			}
			if out[ix].Branch == "" {
				out[ix].Branch = info.Branch
			}
			return
		}
		ix := len(out)
		out = append(out, info)
		if info.MemberID != "" {
			byMember[info.MemberID] = ix
		}
		if cp != "" {
			byPath[cp] = ix
		}
	}

	if roster != nil {
		for _, m := range roster.Members {
			if m.WorktreePath != "" || m.Branch != "" {
				addOrMerge(Info{MemberID: m.ID, WorktreePath: m.WorktreePath, Branch: m.Branch})
			}
		}
	}

	root := store.WorktreesRoot(plan.ProjectSlug, plan.RunID)
	branchPrefix := "swarm/" + plan.RunID + "/"
	entries, err := listGitWorktrees(plan.ProjectDir)
	if err != nil {
		return nil, nil, err
	}
	registered := map[string]bool{}
	for _, e := range entries {
		if !e.Bare && !samePath(e.Path, plan.ProjectDir) {
			registered[canonicalPath(e.Path)] = true
		}
	}
	for _, e := range entries {
		if e.Bare || samePath(e.Path, plan.ProjectDir) {
			continue
		}
		underRoot := pathUnder(e.Path, root)
		swarmBranch := strings.HasPrefix(e.Branch, branchPrefix)
		if !underRoot && !swarmBranch {
			continue
		}
		member := filepath.Base(e.Path)
		if swarmBranch {
			member = strings.TrimPrefix(e.Branch, branchPrefix)
		}
		branch := e.Branch
		if branch == "" && e.Detached {
			branch = "(detached)"
		}
		addOrMerge(Info{MemberID: member, WorktreePath: e.Path, Branch: branch, HeadSHA: e.HEAD})
	}

	dirEntries, err := os.ReadDir(root)
	if err != nil && !os.IsNotExist(err) {
		return nil, nil, fmt.Errorf("read worktrees dir: %w", err)
	}
	if err == nil {
		for _, e := range dirEntries {
			if !e.IsDir() {
				continue
			}
			wt := filepath.Join(root, e.Name())
			if _, ok := byPath[canonicalPath(wt)]; ok {
				continue
			}
			addOrMerge(Info{MemberID: e.Name(), WorktreePath: wt, Branch: BranchName(plan.RunID, e.Name())})
		}
	}
	return out, registered, nil
}

func fillLiveInfo(plan *store.Plan, info *Info) {
	dir := info.WorktreePath
	if dir == "" {
		return
	}
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		info.Dirty = true
		return
	}
	if sha, err := git(dir, "rev-parse", "--verify", "HEAD^{commit}"); err == nil {
		info.HeadSHA = sha
	}
	out, err := gitBytes(dir, "status", "--porcelain=v1", "-z", "--untracked-files=all")
	if err != nil || len(bytes.TrimRight(out, "\x00")) > 0 {
		info.Dirty = true
	}
}

func List(runDir string) ([]Info, error) {
	plan, err := store.LoadPlan(runDir)
	if err != nil {
		return nil, err
	}
	roster, err := store.LoadRoster(runDir)
	if err != nil {
		return nil, fmt.Errorf("load roster: %w", err)
	}
	out, _, err := scanTargets(plan, roster)
	if err != nil {
		return nil, err
	}
	for i := range out {
		fillLiveInfo(plan, &out[i])
	}
	return out, nil
}

type LandingItem struct {
	MemberID        string   `json:"member_id"`
	Branch          string   `json:"branch"`
	WorktreePath    string   `json:"worktree_path"`
	HeadSHA         string   `json:"head_sha,omitempty"`
	DirtyModified   []string `json:"dirty_modified"`
	Untracked       []string `json:"untracked"`
	CommitsAhead    int      `json:"commits_ahead"`
	MergeClean      bool     `json:"merge_clean"`
	MergeConflicts  []string `json:"merge_conflicts"`
	Errors          []string `json:"errors,omitempty"`
	Clean           bool     `json:"clean"`
	WorktreeMissing bool     `json:"worktree_missing"`
}

type LandingReport struct {
	RunID string        `json:"run_id"`
	Clean bool          `json:"clean"`
	Items []LandingItem `json:"items"`
}

func parseStatusZ(data []byte, item *LandingItem) {
	fields := bytes.Split(data, []byte{0})
	for i := 0; i < len(fields); i++ {
		rec := fields[i]
		if len(rec) == 0 {
			continue
		}
		if len(rec) < 4 || rec[2] != ' ' {
			item.Errors = append(item.Errors, "malformed git status record")
			continue
		}
		xy := string(rec[:2])
		path1 := string(rec[3:])
		if xy == "!!" {
			continue
		}
		if xy[0] == 'R' || xy[0] == 'C' || xy[1] == 'R' || xy[1] == 'C' {
			orig := ""
			if i+1 < len(fields) {
				i++
				orig = string(fields[i])
			}
			if orig != "" {
				item.DirtyModified = append(item.DirtyModified, orig+" -> "+path1)
			} else {
				item.DirtyModified = append(item.DirtyModified, path1)
			}
			continue
		}
		if xy == "??" {
			item.Untracked = append(item.Untracked, path1)
		} else {
			item.DirtyModified = append(item.DirtyModified, path1)
		}
	}
}

// auditOne inspects a single live worktree HEAD. All git failures fail closed.
func auditOne(plan *store.Plan, info Info, baseOID string, registered map[string]bool) LandingItem {
	item := LandingItem{
		MemberID:       info.MemberID,
		Branch:         info.Branch,
		WorktreePath:   info.WorktreePath,
		DirtyModified:  []string{},
		Untracked:      []string{},
		MergeConflicts: []string{},
		Errors:         []string{},
		MergeClean:     true,
	}
	statusOK, headOK, revListOK := true, true, true
	dir := info.WorktreePath
	if dir == "" {
		item.WorktreeMissing = true
		item.Errors = append(item.Errors, "worktree path is empty")
	} else if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		item.WorktreeMissing = true
		if err != nil {
			item.Errors = append(item.Errors, "worktree missing: "+err.Error())
		} else {
			item.Errors = append(item.Errors, "worktree path is not a directory")
		}
	}
	wtValid := !item.WorktreeMissing
	if item.WorktreeMissing {
		item.MergeClean = false
		statusOK, headOK, revListOK = false, false, false
	} else {
		candCanon := canonicalPath(dir)
		topOut, err := git(dir, "rev-parse", "--show-toplevel")
		if err != nil {
			wtValid = false
			item.Errors = append(item.Errors, "git rev-parse --show-toplevel failed: "+topOut+": "+err.Error())
		} else if canonicalPath(topOut) != candCanon {
			wtValid = false
			item.Errors = append(item.Errors, fmt.Sprintf("path %q is inside enclosing worktree %q", dir, topOut))
		}
		if !registered[candCanon] {
			wtValid = false
			item.Errors = append(item.Errors, fmt.Sprintf("path %q is not a registered git worktree", dir))
		}
		if !wtValid {
			item.MergeClean = false
			statusOK, headOK, revListOK = false, false, false
		}
	}
	if wtValid {
		statusOut, err := gitBytes(dir, "status", "--porcelain=v1", "-z", "--untracked-files=all")
		if err != nil {
			statusOK = false
			item.Errors = append(item.Errors, "git status failed: "+strings.TrimSpace(string(statusOut))+": "+err.Error())
		} else {
			parseStatusZ(statusOut, &item)
		}

		headOID, err := git(dir, "rev-parse", "--verify", "HEAD^{commit}")
		if err != nil {
			headOK = false
			item.MergeClean = false
			item.Errors = append(item.Errors, "resolve live HEAD failed: "+headOID+": "+err.Error())
		} else {
			item.HeadSHA = headOID
		}
		if branch, err := git(dir, "symbolic-ref", "--short", "-q", "HEAD"); err == nil && branch != "" {
			item.Branch = branch
		} else {
			item.Branch = "(detached)"
		}

		if headOK {
			countOut, err := git(plan.ProjectDir, "rev-list", "--count", baseOID+".."+headOID)
			if err != nil {
				revListOK = false
				item.Errors = append(item.Errors, "git rev-list failed: "+countOut+": "+err.Error())
			} else if n, convErr := strconv.Atoi(countOut); convErr != nil {
				revListOK = false
				item.Errors = append(item.Errors, "git rev-list returned non-integer count "+strconv.Quote(countOut))
			} else {
				item.CommitsAhead = n
			}

			mtOut, mtErr := gitBytes(plan.ProjectDir, "merge-tree", "--write-tree", baseOID, headOID)
			if mtErr != nil {
				item.MergeClean = false
				text := string(mtOut)
				for _, line := range strings.Split(text, "\n") {
					if strings.Contains(line, "CONFLICT") || strings.Contains(line, "<<<<<<<") {
						item.MergeConflicts = append(item.MergeConflicts, strings.TrimSpace(line))
					}
				}
				if len(item.MergeConflicts) == 0 {
					item.Errors = append(item.Errors, "git merge-tree failed: "+strings.TrimSpace(text)+": "+mtErr.Error())
				}
			} else if bytes.Contains(mtOut, []byte("<<<<<<<")) || bytes.Contains(mtOut, []byte("CONFLICT")) {
				item.MergeClean = false
				for _, line := range strings.Split(string(mtOut), "\n") {
					if strings.Contains(line, "CONFLICT") || strings.Contains(line, "<<<<<<<") {
						item.MergeConflicts = append(item.MergeConflicts, strings.TrimSpace(line))
					}
				}
			}
		}
	}
	item.Clean = !item.WorktreeMissing && statusOK && headOK && revListOK && item.MergeClean &&
		len(item.DirtyModified) == 0 && len(item.Untracked) == 0 && len(item.Errors) == 0
	return item
}

// LandingCheck audits member worktrees/branches for landability.
func LandingCheck(runDir, memberID, baseRef string) (*LandingReport, error) {
	plan, err := store.LoadPlan(runDir)
	if err != nil {
		return nil, err
	}
	if err := store.ValidateRunID(plan.RunID); err != nil {
		return nil, err
	}
	roster, err := store.LoadRoster(runDir)
	if err != nil {
		return nil, fmt.Errorf("load roster: %w", err)
	}
	if baseRef == "" {
		baseRef = "HEAD"
	}
	if strings.HasPrefix(baseRef, "-") {
		return nil, fmt.Errorf("invalid base ref %q", baseRef)
	}
	baseOID, err := git(plan.ProjectDir, "rev-parse", "--verify", baseRef+"^{commit}")
	if err != nil {
		return nil, fmt.Errorf("resolve base ref %q: %w: %s", baseRef, err, baseOID)
	}
	report := &LandingReport{RunID: plan.RunID, Clean: true, Items: []LandingItem{}}
	targets, registered, err := scanTargets(plan, roster)
	if err != nil {
		return nil, err
	}
	if memberID != "" {
		id := store.NormalizeID(memberID)
		if err := validateMemberID(id); err != nil {
			return nil, err
		}
		filtered := []Info{}
		for _, t := range targets {
			if t.MemberID == id {
				filtered = append(filtered, t)
			}
		}
		if len(filtered) == 0 {
			return nil, fmt.Errorf("member %q not found (no worktree/branch)", id)
		}
		targets = filtered
	}
	for _, t := range targets {
		item := auditOne(plan, t, baseOID, registered)
		report.Items = append(report.Items, item)
		if !item.Clean {
			report.Clean = false
		}
	}
	return report, nil
}

type RemoveOpts struct {
	RunDir   string
	MemberID string
	Force    bool
	KeepPane bool
}

type removeDeps struct {
	gitRun       func(dir string, args ...string) (string, error)
	sleep        func(time.Duration)
	rexInspect   func(blockID string) (router.RexBlockMeta, bool)
	rexClose     func(blockIDs []string) error
	tmuxInspect  func(paneID string) (router.TmuxPaneMeta, bool)
	tmuxClose    func(paneID string) error
	envGet       func(string) string
	warn         func(string)
	maxAttempts  int
	initialDelay time.Duration
}

func defaultRemoveDeps() removeDeps {
	return removeDeps{
		gitRun:       git,
		sleep:        time.Sleep,
		rexInspect:   router.RexInspectBlock,
		rexClose:     router.RexCloseBlocks,
		tmuxInspect:  router.TmuxInspectPane,
		tmuxClose:    router.TmuxClosePane,
		envGet:       os.Getenv,
		warn:         func(msg string) { fmt.Fprintf(os.Stderr, "swarmctl: %s\n", msg) },
		maxAttempts:  5,
		initialDelay: 300 * time.Millisecond,
	}
}

// maybeCloseOwnedPane closes the member's runtime pane only when ownership is
// empirically proven. Any doubt fails closed: the pane is preserved and a hint
// is emitted through deps.warn.
func maybeCloseOwnedPane(plan *store.Plan, roster *store.Roster, rosterErr error, id, wtPath string, deps removeDeps) {
	emitWarn := func(msg string) {
		if deps.warn != nil {
			deps.warn(msg)
		}
	}
	if rosterErr != nil || roster == nil {
		if plan.Runtime == "rex" || plan.Runtime == "tmux" {
			emitWarn(fmt.Sprintf("worktree remove: roster for run %s could not be loaded; skipping %s pane cleanup for @%s (close it manually or use swarmctl stop --close-rex-panes)", plan.RunID, plan.Runtime, id))
		}
		return
	}
	var m *store.Member
	for i := range roster.Members {
		if roster.Members[i].ID == id {
			m = &roster.Members[i]
			break
		}
	}
	if m == nil {
		return
	}
	ownerTag := fmt.Sprintf("swarm:%s:%s", plan.RunID, id)
	isolatedWT := wtPath != "" && !samePath(wtPath, plan.ProjectDir)

	if id == "coordinator" || m.RoleGroup == "coordinator" {
		target := ""
		switch plan.Runtime {
		case "rex":
			target = m.RexBlockID
		case "tmux":
			target = m.TmuxPaneID
		}
		if target != "" {
			emitWarn(fmt.Sprintf("worktree remove: @%s is a coordinator; preserving %s pane %s", id, plan.Runtime, target))
		}
		return
	}

	switch plan.Runtime {
	case "rex":
		blockID := m.RexBlockID
		if blockID == "" {
			return
		}
		envBlock := ""
		if deps.envGet != nil {
			envBlock = deps.envGet("REX_BLOCK")
		}
		if blockID == plan.CoordBlockID || blockID == plan.BoardBlockID || (envBlock != "" && blockID == envBlock) {
			emitWarn(fmt.Sprintf("worktree remove: rex block %s is a protected coordinator/board/caller block; preserving pane", blockID))
			return
		}
		refs := 0
		for _, other := range roster.Members {
			if other.RexBlockID == blockID {
				refs++
			}
		}
		if refs != 1 {
			emitWarn(fmt.Sprintf("worktree remove: rex block %s is shared across %d roster entries; preserving pane", blockID, refs))
			return
		}
		if deps.rexInspect == nil {
			emitWarn(fmt.Sprintf("worktree remove: cannot verify rex block %s ownership; preserving pane", blockID))
			return
		}
		meta, ok := deps.rexInspect(blockID)
		if !ok {
			emitWarn(fmt.Sprintf("worktree remove: unable to verify rex block %s ownership via rex CLI; preserving pane (close it manually or use swarmctl stop --close-rex-panes)", blockID))
			return
		}
		if meta.BlockID != "" && meta.BlockID != blockID {
			emitWarn(fmt.Sprintf("worktree remove: rex block %s resolved to different block %s; preserving pane", blockID, meta.BlockID))
			return
		}
		if (strings.HasPrefix(meta.Title, "swarm:") && meta.Title != ownerTag) || (strings.HasPrefix(meta.Label, "swarm:") && meta.Label != ownerTag) {
			emitWarn(fmt.Sprintf("worktree remove: rex block %s belongs to a different swarm run/member; preserving pane", blockID))
			return
		}
		tagMatch := meta.Title == ownerTag || meta.Label == ownerTag
		cwdMatch := false
		if isolatedWT {
			for _, c := range meta.CWDs {
				if c != "" && pathUnder(c, wtPath) {
					cwdMatch = true
					break
				}
			}
		}
		if !tagMatch && !cwdMatch {
			emitWarn(fmt.Sprintf("worktree remove: rex block %s metadata does not match worktree path or owner tag; preserving pane", blockID))
			return
		}
		if deps.rexClose != nil {
			_ = deps.rexClose([]string{blockID})
		}
	case "tmux":
		paneID := m.TmuxPaneID
		if paneID == "" {
			return
		}
		envPane := ""
		if deps.envGet != nil {
			envPane = deps.envGet("TMUX_PANE")
		}
		if paneID == plan.CoordBlockID || paneID == plan.BoardBlockID || (envPane != "" && paneID == envPane) {
			emitWarn(fmt.Sprintf("worktree remove: tmux pane %s is a protected coordinator/board/caller pane; preserving pane", paneID))
			return
		}
		refs := 0
		for _, other := range roster.Members {
			if other.TmuxPaneID == paneID {
				refs++
			}
		}
		if refs != 1 {
			emitWarn(fmt.Sprintf("worktree remove: tmux pane %s is shared across %d roster entries; preserving pane", paneID, refs))
			return
		}
		if deps.tmuxInspect == nil {
			emitWarn(fmt.Sprintf("worktree remove: cannot verify tmux pane %s ownership; preserving pane", paneID))
			return
		}
		meta, ok := deps.tmuxInspect(paneID)
		if !ok {
			emitWarn(fmt.Sprintf("worktree remove: unable to verify tmux pane %s ownership; preserving pane", paneID))
			return
		}
		if meta.PaneID != paneID {
			emitWarn(fmt.Sprintf("worktree remove: tmux pane %s resolved to different pane %s; preserving pane", paneID, meta.PaneID))
			return
		}
		if (meta.SwarmOwner != "" && meta.SwarmOwner != ownerTag) || (strings.HasPrefix(meta.Title, "swarm:") && meta.Title != ownerTag) {
			emitWarn(fmt.Sprintf("worktree remove: tmux pane %s belongs to a different swarm run/member; preserving pane", paneID))
			return
		}
		tagMatch := meta.SwarmOwner == ownerTag || meta.Title == ownerTag
		cwdMatch := isolatedWT && ((meta.CurrentPath != "" && pathUnder(meta.CurrentPath, wtPath)) || (meta.StartPath != "" && pathUnder(meta.StartPath, wtPath)))
		if !tagMatch && !cwdMatch {
			emitWarn(fmt.Sprintf("worktree remove: tmux pane %s path/marker does not match worktree or owner tag; preserving pane", paneID))
			return
		}
		if deps.tmuxClose != nil {
			_ = deps.tmuxClose(paneID)
		}
	}
}

// Remove removes a worktree, refusing when dirty or when status cannot be
// determined unless force is supplied.
func Remove(runDir, memberID string, force bool) error {
	return RemoveWithOpts(RemoveOpts{RunDir: runDir, MemberID: memberID, Force: force})
}

// RemoveWithOpts removes a worktree after best-effort cleanup of its live
// worker pane, retrying transient directory locks with exponential backoff.
func RemoveWithOpts(opts RemoveOpts) error {
	return removeWithDeps(opts, defaultRemoveDeps())
}

func isWorktreeLockError(err error, out, wtPath string) bool {
	errText := ""
	if err != nil {
		errText = err.Error()
	}
	text := strings.ToLower(out + " " + errText)
	for _, needle := range []string{
		"being used by another process",
		"used by another process",
		"sharing violation",
		"lock violation",
		"resource busy",
		"ebusy",
		"text file busy",
		"etxtbsy",
	} {
		if strings.Contains(text, needle) {
			return true
		}
	}
	// Windows: "Access is denied" only counts as a transient occupancy lock when
	// git failed to unlink/remove a path inside the worktree being removed.
	if strings.Contains(text, "access is denied") {
		unlinkish := false
		for _, needle := range []string{"unable to unlink", "unable to remove", "failed to delete", "cannot remove directory"} {
			if strings.Contains(text, needle) {
				unlinkish = true
				break
			}
		}
		if unlinkish && wtPath != "" {
			normWT := strings.ToLower(strings.ReplaceAll(wtPath, "\\", "/"))
			normCanon := strings.ToLower(strings.ReplaceAll(canonicalPath(wtPath), "\\", "/"))
			normText := strings.ReplaceAll(text, "\\", "/")
			if strings.Contains(normText, normWT) || (normCanon != normWT && strings.Contains(normText, normCanon)) {
				return true
			}
		}
	}
	return false
}

func removeWithDeps(opts RemoveOpts, deps removeDeps) error {
	if deps.maxAttempts <= 0 {
		deps.maxAttempts = 5
	}
	if deps.initialDelay <= 0 {
		deps.initialDelay = 300 * time.Millisecond
	}
	plan, err := store.LoadPlan(opts.RunDir)
	if err != nil {
		return err
	}
	if err := store.ValidateRunID(plan.RunID); err != nil {
		return err
	}
	id := store.NormalizeID(opts.MemberID)
	if err := validateMemberID(id); err != nil {
		return err
	}
	wtPath := ""
	roster, rosterErr := store.LoadRoster(opts.RunDir)
	if rosterErr == nil {
		for _, m := range roster.Members {
			if m.ID == id {
				wtPath = m.WorktreePath
			}
		}
	}
	if wtPath == "" {
		wtPath = store.WorktreePath(plan.ProjectSlug, plan.RunID, id)
	}
	if !opts.Force {
		out, err := gitBytes(wtPath, "status", "--porcelain=v1", "-z", "--untracked-files=all")
		if err != nil {
			return fmt.Errorf("cannot verify worktree status; use --force to remove anyway: %w: %s", err, strings.TrimSpace(string(out)))
		}
		if len(bytes.TrimRight(out, "\x00")) != 0 {
			return errors.New("worktree is dirty; use --force to remove anyway")
		}
	}
	if !opts.KeepPane {
		maybeCloseOwnedPane(plan, roster, rosterErr, id, wtPath, deps)
	}
	args := []string{"worktree", "remove"}
	if opts.Force {
		args = append(args, "--force")
	}
	args = append(args, "--", wtPath)
	var out string
	var removeErr error
	for attempt := 1; attempt <= deps.maxAttempts; attempt++ {
		out, removeErr = deps.gitRun(plan.ProjectDir, args...)
		if removeErr == nil {
			break
		}
		if !isWorktreeLockError(removeErr, out, wtPath) {
			return fmt.Errorf("git worktree remove: %v: %s", removeErr, out)
		}
		if attempt == deps.maxAttempts {
			return fmt.Errorf("git worktree remove failed after %d attempts due to a transient file lock: %v: %s; close any terminal or pane occupying the worktree directory (for example: swarmctl stop --run %s --close-rex-panes) and retry", deps.maxAttempts, removeErr, out, plan.RunID)
		}
		if deps.sleep != nil {
			deps.sleep(deps.initialDelay << (attempt - 1))
		}
	}
	if removeErr != nil {
		return fmt.Errorf("git worktree remove: %v: %s", removeErr, out)
	}
	_, err = store.UpdateRoster(opts.RunDir, func(roster *store.Roster) error {
		for i := range roster.Members {
			if roster.Members[i].ID == id {
				roster.Members[i].WorktreePath = ""
				roster.Members[i].Branch = ""
				roster.Members[i].Isolation = "shared"
				roster.Members[i].UpdatedAt = store.NowUTC()
			}
		}
		return nil
	})
	return err
}
