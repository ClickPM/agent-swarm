package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"agent-swarm/swarmctl/internal/envdetect"
	"agent-swarm/swarmctl/internal/rexplugin"
	"agent-swarm/swarmctl/internal/router"
	"agent-swarm/swarmctl/internal/server"
	"agent-swarm/swarmctl/internal/store"
	"agent-swarm/swarmctl/internal/tui"
	"agent-swarm/swarmctl/internal/worktree"
)

const version = "0.3.0"

func fatalf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "swarmctl: "+format+"\n", args...)
	os.Exit(1)
}

func printJSON(v any) {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}

func out(jsonMode bool, v any, human func()) {
	if jsonMode {
		printJSON(v)
	} else if human != nil {
		human()
	} else {
		printJSON(v)
	}
}

// parseFlagsInterspersed parses flags anywhere in args (including after
// positional arguments), stopping flag scanning at "--".
// valueFlags declares which flags consume a value; all others are boolean.
func parseFlagsInterspersed(args []string, valueFlags map[string]bool) ([]string, map[string]string, error) {
	pos := []string{}
	flags := map[string]string{}
	i := 0
	for i < len(args) {
		a := args[i]
		if a == "--" {
			pos = append(pos, args[i+1:]...)
			break
		}
		if strings.HasPrefix(a, "--") && len(a) > 2 {
			name := a[2:]
			if eq := strings.Index(name, "="); eq >= 0 {
				flags[name[:eq]] = name[eq+1:]
				i++
				continue
			}
			if valueFlags[name] {
				if i+1 >= len(args) {
					return nil, nil, fmt.Errorf("flag --%s requires a value", name)
				}
				flags[name] = args[i+1]
				i += 2
				continue
			}
			flags[name] = "true"
			i++
			continue
		}
		pos = append(pos, a)
		i++
	}
	return pos, flags, nil
}

func boolFlag(flags map[string]string, name string) bool {
	v, ok := flags[name]
	return ok && v != "false"
}

func splitCSV(s string) []string {
	out := []string{}
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part != "" {
			out = append(out, part)
		}
	}
	return out
}

// flagFirst returns the first non-empty value among alias flag names.
func flagFirst(flags map[string]string, names ...string) string {
	for _, n := range names {
		if v := flags[n]; v != "" {
			return v
		}
	}
	return ""
}

func resolveRunDir(flags map[string]string) string {
	runID := flags["run"]
	if runID == "" {
		if data, err := store.ReadLatestRun(); err == nil {
			runID = data
		}
	}
	if runID == "" {
		fatalf("--run is required (no latest run found)")
	}
	dir, err := store.FindRunDir(runID)
	if err != nil {
		fatalf("%v", err)
	}
	return dir
}

func readBody(flags map[string]string, pos []string) string {
	if f := flags["body-file"]; f != "" {
		if data, err := os.ReadFile(f); err == nil {
			return strings.TrimSpace(string(data))
		} else {
			fatalf("read body-file: %v", err)
		}
	}
	return strings.Join(pos, " ")
}

const usage = `swarmctl — agent-swarm orchestration CLI

Usage: swarmctl <command> [flags] [args]

Commands:
  env            Detect runtime & local agent CLIs
  init           Create a new swarm run
  runs           List active or historical swarm runs
  plan           plan get|set — read or update plan.json
  roster         roster add|update|list — manage members
  post           Append a post to the board and trigger wake router
  broadcast      Broadcast sticky directive to workers / coordinator
  read           Read board posts
  digest         Token-efficient incremental brief digest
  rex            rex install|uninstall|status — manage Rex terminal plugin
  rex-layout     Create Rex Tab-1 right split with swarmctl tui
  rex-spawn      Spawn a worker in a role-grouped Rex tab
  worker-wrap    Internal: wrap worker CLI with OSC 7501 status
  worktree       worktree create|list|landing-check|remove
  serve          Run localhost HTTP+SSE board daemon
  tui            Launch terminal board TUI
  stop           Stop daemon and mark run completed
  version        Print version

Use "swarmctl <command> --help" for command-specific flags.
`

var cmdHelps = map[string]string{
	"env":                    "swarmctl env [--runtime t3|rex|tmux|standalone] [--json]",
	"init":                   "swarmctl init --project DIR --title TITLE [--line L] [--runtime R] [--t3-mode wave|persistent] [--coord-thread-id ID] [--coord-block|--coord-block-id B] [--coord-agent A] [--coord-provider P] [--coord-model M] [--plan-body TEXT] [--json]",
	"runs":                   "swarmctl runs [--status active|completed|all] [--limit N] [--json]",
	"plan":                   "swarmctl plan get --run ID [--json]\nswarmctl plan set --run ID [--status S] [--runtime R] [--t3-mode M] [--coord-block-id|--coord-block B] [--board-block-id|--board-block B] [--coord-thread-id ID] [--title T] [--line L] [--threads-json JSON] [--ownership-json JSON] [--json]",
	"plan get":               "swarmctl plan get --run ID [--json]",
	"plan set":               "swarmctl plan set --run ID [--status S] [--runtime R] [--t3-mode M] [--coord-block-id|--coord-block B] [--board-block-id|--board-block B] [--coord-thread-id ID] [--title T] [--line L] [--threads-json JSON] [--ownership-json JSON] [--json]",
	"roster":                 "swarmctl roster add|update|list — manage swarm members (see roster <sub> --help)",
	"roster add":             "swarmctl roster add --run ID --id M [--role-group G] [--agent CLI] [--provider P] [--model M] [--options-json JSON] [--isolation shared|worktree] [--branch B] [--worktree-path P] [--rex-window-id|--rex-window W] [--rex-block-id|--rex-block B] [--tmux-pane-id|--tmux-pane P] [--t3-thread-id|--t3-thread T] [--t3-task-id|--t3-task T] [--status S] [--note N] [--json]",
	"roster update":          "swarmctl roster update --run ID --id M [--status S] [--note N] [--round N] [--read-seq N] [--last-seq N] [--role-group G] [--agent CLI] [--provider P] [--model M] [--options-json JSON] [--isolation ISO] [--branch B] [--worktree-path P] [--rex-window-id|--rex-window W] [--rex-block-id|--rex-block B] [--tmux-pane-id|--tmux-pane P] [--t3-thread-id|--t3-thread T] [--t3-task-id|--t3-task T] [--json]",
	"roster list":            "swarmctl roster list --run ID [--role-group G] [--status S] [--json]",
	"post":                   "swarmctl post --run ID --from M [--to A,B] [--tag T] [--channel C] [--body-file F] [--sticky] [--no-deliver] [--json] [MSG]",
	"broadcast":              "swarmctl broadcast --run ID --from M [--to all|coordinator|@role] [--body-file F] [--no-deliver] [--json] [MSG]",
	"read":                   "swarmctl read --run ID [--since N] [--to M] [--from M] [--tag T] [--channel C] [--tail N] [--json]\n  --since N returns posts with seq > N (exclusive of N)",
	"digest":                 "swarmctl digest --run ID --for M [--since N] [--max-chars 6000] [--json]\n  --since N includes posts with seq > N (exclusive of N)",
	"rex":                    "swarmctl rex install|uninstall|status — manage Rex terminal plugin\n  install:   swarmctl rex install [--bin PATH] [--config PATH] [--no-reload] [--skip-check] [--json]\n  uninstall: swarmctl rex uninstall [--config PATH] [--no-reload] [--json]\n  status:    swarmctl rex status [--config PATH] [--json]",
	"rex install":            "swarmctl rex install [--bin PATH] [--config PATH] [--no-reload] [--skip-check] [--json]",
	"rex uninstall":          "swarmctl rex uninstall [--config PATH] [--no-reload] [--json]",
	"rex status":             "swarmctl rex status [--config PATH] [--json]",
	"rex-layout":             "swarmctl rex-layout --run ID [--coord-block B] [--ratio 45] [--json]",
	"rex-spawn":              "swarmctl rex-spawn --run ID --id M --role-group G --agent CLI [--model M] [--cwd DIR] [--brief-file F] [--dsh-profile P] [--scrub-env] [--keep-env A,B] [--json]",
	"worker-wrap":            "swarmctl worker-wrap --run ID --id M --agent CLI [--model M] [--brief-file F] [--dsh-profile P] [--scrub-env] [--keep-env A,B] [-- ...]",
	"worktree":               "swarmctl worktree create|list|landing-check|remove (see worktree <sub> --help)",
	"worktree create":        "swarmctl worktree create --run ID --member|--id M [--base REF] [--branch B] [--json]",
	"worktree list":          "swarmctl worktree list --run ID [--json]",
	"worktree landing-check": "swarmctl worktree landing-check --run ID [--member|--id M] [--base REF] [--strict] [--json]",
	"worktree remove":        "swarmctl worktree remove --run ID --member|--id M [--force] [--json]",
	"serve":                  "swarmctl serve --run ID [--port 0] [--detach] [--foreground] [--idle-timeout 2h] [--no-t3-push] [--json]\n  default: foreground; --detach spawns a background daemon",
	"tui":                    "swarmctl tui --run ID",
	"stop":                   "swarmctl stop --run ID [--close-rex-panes] [--json]",
}

// helpRequested scans args for --help/-h but stops at "--".
func helpRequested(args []string) bool {
	for _, a := range args {
		if a == "--" {
			return false
		}
		if a == "--help" || a == "-h" {
			return true
		}
	}
	return false
}

func printCmdHelp(cmd string) {
	if h, ok := cmdHelps[cmd]; ok {
		fmt.Println(h)
	} else {
		fmt.Print(usage)
	}
}

func init() {
	router.EnsureDaemonFunc = func(runDir, runID, runtimeName, coordThreadID string) (*store.ServerInfo, error) {
		return server.EnsureDaemon(server.DaemonOpts{
			RunDir: runDir, RunID: runID, Runtime: runtimeName, CoordThreadID: coordThreadID,
			IdleTimeout: 2 * time.Hour,
		})
	}
}

func main() {
	args := os.Args[1:]
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" || args[0] == "help" {
		fmt.Print(usage)
		os.Exit(0)
	}
	cmd := args[0]
	rest := args[1:]
	if helpRequested(rest) {
		// nested help: "roster add --help" -> key "roster add"
		key := cmd
		if len(rest) > 0 && !strings.HasPrefix(rest[0], "-") {
			nested := cmd + " " + rest[0]
			if _, ok := cmdHelps[nested]; ok {
				key = nested
			}
		}
		printCmdHelp(key)
		os.Exit(0)
	}

	switch cmd {
	case "version":
		fmt.Printf("swarmctl %s\n", version)
	case "env":
		cmdEnv(rest)
	case "init":
		cmdInit(rest)
	case "runs":
		cmdRuns(rest)
	case "plan":
		cmdPlan(rest)
	case "roster":
		cmdRoster(rest)
	case "post":
		cmdPost(rest, false)
	case "broadcast":
		cmdPost(rest, true)
	case "read":
		cmdRead(rest)
	case "digest":
		cmdDigest(rest)
	case "rex":
		cmdRex(rest)
	case "rex-layout":
		cmdRexLayout(rest)
	case "rex-spawn":
		cmdRexSpawn(rest)
	case "worker-wrap":
		cmdWorkerWrap(rest)
	case "worktree":
		cmdWorktree(rest)
	case "serve":
		cmdServe(rest)
	case "tui":
		cmdTUI(rest)
	case "stop":
		cmdStop(rest)
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n", cmd)
		fmt.Print(usage)
		os.Exit(2)
	}
}

func cmdEnv(args []string) {
	_, flags, err := parseFlagsInterspersed(args, map[string]bool{"runtime": true})
	if err != nil {
		fatalf("%v", err)
	}
	info, err := envdetect.Detect(flags["runtime"])
	if err != nil {
		fatalf("%v", err)
	}
	out(boolFlag(flags, "json"), info, func() {
		fmt.Printf("runtime: %s (%s/%s)\n", info.Runtime, info.OS, info.Arch)
		if info.SwarmctlPath != "" {
			fmt.Printf("swarmctl: %s\n", info.SwarmctlPath)
		}
		fmt.Printf("available CLIs: %s\n", strings.Join(info.AvailableCLIs, ", "))
		if info.T3.Detected {
			fmt.Printf("t3 push: %s\n", info.T3.PushChannel)
		}
		fmt.Printf("recommended template: %s\n", info.RecommendedTemplate)
	})
}

func cmdInit(args []string) {
	pos, flags, err := parseFlagsInterspersed(args, map[string]bool{
		"project": true, "title": true, "line": true, "runtime": true,
		"t3-mode": true, "coord-thread-id": true, "coord-block": true, "coord-block-id": true,
		"coord-agent": true, "coord-provider": true, "coord-model": true, "plan-body": true,
	})
	if err != nil {
		fatalf("%v", err)
	}
	project := flags["project"]
	if project == "" {
		cwd, _ := os.Getwd()
		project = cwd
	}
	title := flags["title"]
	if title == "" {
		fatalf("--title is required")
	}
	rt := flags["runtime"]
	if rt == "" {
		info, derr := envdetect.Detect("")
		if derr != nil {
			fatalf("%v", derr)
		}
		rt = info.Runtime
	}
	t3mode := flags["t3-mode"]
	if t3mode == "" {
		t3mode = "wave"
	}
	coordThread := flags["coord-thread-id"]
	if coordThread == "" {
		coordThread = os.Getenv("T3CODE_THREAD_ID")
	}
	runDir, plan, err := store.InitRun(store.InitOptions{
		ProjectDir:    project,
		Title:         title,
		Line:          flags["line"],
		Runtime:       rt,
		T3Mode:        t3mode,
		CoordThreadID: coordThread,
		CoordBlockID:  flagFirst(flags, "coord-block-id", "coord-block"),
		CoordAgent:    flags["coord-agent"],
		CoordProvider: flags["coord-provider"],
		CoordModel:    flags["coord-model"],
	})
	if err != nil {
		fatalf("init: %v", err)
	}
	body := flags["plan-body"]
	if body == "" {
		body = fmt.Sprintf("Swarm initialized: %s", title)
	}
	if len(pos) > 0 {
		body = strings.Join(pos, " ")
	}
	post, err := store.AppendPost(runDir, store.PostInput{
		From: "coordinator", To: []string{"all"}, Tag: "plan", Body: body,
	})
	if err != nil {
		fatalf("init post: %v", err)
	}
	res := map[string]any{
		"run_id": plan.RunID, "run_dir": runDir, "project_slug": plan.ProjectSlug,
		"runtime": plan.Runtime, "plan": plan, "first_post_seq": post.Seq,
	}
	out(boolFlag(flags, "json"), res, func() {
		fmt.Printf("run %s created in %s\n", plan.RunID, runDir)
	})
}

func cmdPlan(args []string) {
	if len(args) == 0 {
		fatalf("usage: swarmctl plan get|set ...")
	}
	sub := args[0]
	_, flags, err := parseFlagsInterspersed(args[1:], map[string]bool{
		"run": true, "status": true, "runtime": true, "t3-mode": true,
		"coord-block-id": true, "coord-block": true, "board-block-id": true, "board-block": true,
		"title": true, "line": true, "coord-thread-id": true,
		"threads-json": true, "ownership-json": true,
	})
	if err != nil {
		fatalf("%v", err)
	}
	runDir := resolveRunDir(flags)
	switch sub {
	case "get":
		plan, err := store.LoadPlan(runDir)
		if err != nil {
			fatalf("%v", err)
		}
		out(boolFlag(flags, "json"), plan, func() { printJSON(plan) })
	case "set":
		plan, err := store.UpdatePlan(runDir, func(plan *store.Plan) error {
			if v := flags["status"]; v != "" {
				plan.Status = v
			}
			if v := flags["runtime"]; v != "" {
				plan.Runtime = v
			}
			if v := flags["t3-mode"]; v != "" {
				plan.T3Mode = v
			}
			if v := flagFirst(flags, "coord-block-id", "coord-block"); v != "" {
				plan.CoordBlockID = v
			}
			if v := flagFirst(flags, "board-block-id", "board-block"); v != "" {
				plan.BoardBlockID = v
			}
			if v := flags["title"]; v != "" {
				plan.Goal.Title = v
			}
			if v := flags["line"]; v != "" {
				plan.Goal.Line = v
			}
			if v := flags["coord-thread-id"]; v != "" {
				plan.CoordThreadID = v
			}
			if v := flags["threads-json"]; v != "" {
				var threads []store.Thread
				if err := json.Unmarshal([]byte(v), &threads); err != nil {
					return fmt.Errorf("invalid --threads-json: %w", err)
				}
				plan.Threads = threads
			}
			if v := flags["ownership-json"]; v != "" {
				var ownership map[string][]string
				if err := json.Unmarshal([]byte(v), &ownership); err != nil {
					return fmt.Errorf("invalid --ownership-json: %w", err)
				}
				plan.Ownership = ownership
			}
			return nil
		})
		if err != nil {
			fatalf("%v", err)
		}
		out(boolFlag(flags, "json"), plan, func() { fmt.Println("plan updated") })
	default:
		fatalf("unknown plan subcommand %q", sub)
	}
}

func rosterValueFlags() map[string]bool {
	return map[string]bool{
		"run": true, "id": true, "role-group": true, "agent": true, "provider": true,
		"model": true, "status": true, "note": true, "round": true, "read-seq": true, "last-seq": true,
		"isolation": true, "branch": true, "worktree-path": true, "options-json": true,
		"rex-window-id": true, "rex-window": true, "rex-block-id": true, "rex-block": true,
		"tmux-pane-id": true, "tmux-pane": true,
		"t3-thread-id": true, "t3-thread": true, "t3-task-id": true, "t3-task": true,
	}
}

func parseOptionsJSON(flags map[string]string) (map[string]any, error) {
	if v := flags["options-json"]; v != "" {
		var m map[string]any
		if err := json.Unmarshal([]byte(v), &m); err != nil {
			return nil, fmt.Errorf("invalid --options-json: %w", err)
		}
		return m, nil
	}
	return nil, nil
}

func applyMemberUpdate(m *store.Member, flags map[string]string) error {
	if v := flags["status"]; v != "" {
		m.Status = v
	}
	if v := flags["note"]; v != "" {
		m.Note = v
	}
	if v := flags["round"]; v != "" {
		n, _ := strconv.Atoi(v)
		m.Round = n
	}
	if v := flags["read-seq"]; v != "" {
		n, _ := strconv.ParseInt(v, 10, 64)
		m.ReadSeq = n
	}
	if v := flags["last-seq"]; v != "" {
		n, _ := strconv.ParseInt(v, 10, 64)
		m.LastSeq = n
	}
	if v := flags["role-group"]; v != "" {
		if err := store.ValidateRoleGroup(v); err != nil {
			return err
		}
		m.RoleGroup = v
	}
	if v := flags["agent"]; v != "" {
		m.Agent = v
	}
	if v := flags["provider"]; v != "" {
		m.Provider = v
	}
	if v := flags["model"]; v != "" {
		m.Model = v
	}
	if v := flags["isolation"]; v != "" {
		m.Isolation = v
	}
	if v := flags["branch"]; v != "" {
		m.Branch = v
	}
	if v := flags["worktree-path"]; v != "" {
		m.WorktreePath = v
	}
	if v := flagFirst(flags, "rex-window-id", "rex-window"); v != "" {
		m.RexWindowID = v
	}
	if v := flagFirst(flags, "rex-block-id", "rex-block"); v != "" {
		m.RexBlockID = v
	}
	if v := flagFirst(flags, "tmux-pane-id", "tmux-pane"); v != "" {
		m.TmuxPaneID = v
	}
	if v := flagFirst(flags, "t3-thread-id", "t3-thread"); v != "" {
		m.T3ThreadID = v
	}
	if v := flagFirst(flags, "t3-task-id", "t3-task"); v != "" {
		m.T3TaskID = v
	}
	opts, err := parseOptionsJSON(flags)
	if err != nil {
		return err
	}
	if opts != nil {
		m.Options = opts
	}
	m.UpdatedAt = store.NowUTC()
	return nil
}

func cmdRoster(args []string) {
	if len(args) == 0 {
		fatalf("usage: swarmctl roster add|update|list ...")
	}
	sub := args[0]
	_, flags, err := parseFlagsInterspersed(args[1:], rosterValueFlags())
	if err != nil {
		fatalf("%v", err)
	}
	runDir := resolveRunDir(flags)
	jsonMode := boolFlag(flags, "json")

	switch sub {
	case "add":
		id := store.NormalizeID(flags["id"])
		if err := store.ValidateMemberID(id); err != nil {
			fatalf("%v", err)
		}
		role := flags["role-group"]
		if role == "" {
			role = id
		}
		if err := store.ValidateRoleGroup(role); err != nil {
			fatalf("%v", err)
		}
		status := flags["status"]
		if status == "" {
			status = "waiting"
		}
		opts, err := parseOptionsJSON(flags)
		if err != nil {
			fatalf("%v", err)
		}
		if opts == nil {
			opts = map[string]any{}
		}
		var added store.Member
		var dup error
		roster, err := store.UpdateRoster(runDir, func(roster *store.Roster) error {
			maxIdx := 0
			for _, m := range roster.Members {
				if m.ID == id {
					dup = fmt.Errorf("member %q already exists", id)
					return dup
				}
				if m.RoleGroup == role && m.InstanceIndex > maxIdx {
					maxIdx = m.InstanceIndex
				}
			}
			m := store.Member{
				ID: id, RoleGroup: role, InstanceIndex: maxIdx + 1,
				Agent: flags["agent"], Provider: flags["provider"], Model: flags["model"],
				Options: opts, Isolation: or(flags["isolation"], "shared"),
				Branch: flags["branch"], WorktreePath: flags["worktree-path"],
				RexWindowID: flagFirst(flags, "rex-window-id", "rex-window"),
				RexBlockID:  flagFirst(flags, "rex-block-id", "rex-block"),
				TmuxPaneID:  flagFirst(flags, "tmux-pane-id", "tmux-pane"),
				T3ThreadID:  flagFirst(flags, "t3-thread-id", "t3-thread"),
				T3TaskID:    flagFirst(flags, "t3-task-id", "t3-task"),
				Status:      status, Round: 1, Note: flags["note"], UpdatedAt: store.NowUTC(),
			}
			if m.Provider == "" {
				m.Provider = m.Agent
			}
			roster.Members = append(roster.Members, m)
			added = m
			return nil
		})
		if dup != nil {
			fatalf("%v", dup)
		}
		if err != nil {
			fatalf("%v", err)
		}
		_ = roster
		out(jsonMode, added, func() { fmt.Printf("added @%s (%s #%d)\n", id, role, added.InstanceIndex) })
	case "update":
		id := store.NormalizeID(flags["id"])
		if err := store.ValidateMemberID(id); err != nil {
			fatalf("%v", err)
		}
		found := false
		var applyErr error
		_, err := store.UpdateRoster(runDir, func(roster *store.Roster) error {
			for i := range roster.Members {
				if roster.Members[i].ID == id {
					if err := applyMemberUpdate(&roster.Members[i], flags); err != nil {
						applyErr = err
						return err
					}
					found = true
				}
			}
			return nil
		})
		if applyErr != nil {
			fatalf("%v", applyErr)
		}
		if err != nil {
			fatalf("%v", err)
		}
		if !found {
			fatalf("member %q not found", id)
		}
		out(jsonMode, map[string]any{"ok": true, "id": id}, func() { fmt.Printf("updated @%s\n", id) })
	case "list":
		roster, err := store.LoadRoster(runDir)
		if err != nil {
			fatalf("%v", err)
		}
		members := []store.Member{}
		for _, m := range roster.Members {
			if v := flags["role-group"]; v != "" && m.RoleGroup != v {
				continue
			}
			if v := flags["status"]; v != "" && m.Status != v {
				continue
			}
			members = append(members, m)
		}
		filtered := *roster
		filtered.Members = members
		out(jsonMode, filtered, func() {
			for _, m := range members {
				fmt.Printf("@%-14s %-12s %-8s %-9s round %d last #%d %s\n",
					store.SanitizeTerminalInline(m.ID), store.SanitizeTerminalInline(m.RoleGroup),
					store.SanitizeTerminalInline(m.Status), store.SanitizeTerminalInline(m.Agent),
					m.Round, m.LastSeq, store.SanitizeTerminalInline(m.Note))
			}
		})
	default:
		fatalf("unknown roster subcommand %q", sub)
	}
}

func or(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// resolveDirectT3Push resolves the coordinator thread id once (plan value or
// T3CODE_THREAD_ID fallback) and determines whether direct in-process T3 push
// should happen.
func resolveDirectT3Push(runDir, rt, planCoord string) (string, bool) {
	if rt != "t3" {
		return planCoord, false
	}
	coord := envdetect.ResolveCoordThreadID(planCoord)
	if si, err := store.LoadServerInfo(runDir); err == nil && !si.T3PushEnabled {
		return coord, false
	}
	return coord, envdetect.CanT3PushForThread(coord)
}

func cmdPost(args []string, broadcast bool) {
	pos, flags, err := parseFlagsInterspersed(args, map[string]bool{
		"run": true, "from": true, "to": true, "tag": true, "channel": true, "body-file": true,
	})
	if err != nil {
		fatalf("%v", err)
	}
	runDir := resolveRunDir(flags)
	body := readBody(flags, pos)
	if body == "" {
		fatalf("message body required (positional or --body-file)")
	}
	from := flags["from"]
	if from == "" {
		from = "human"
	}
	var to []string
	if t := flags["to"]; t != "" {
		to = []string{t}
	}
	tag := flags["tag"]
	if broadcast {
		tag = "broadcast"
		if len(to) == 0 {
			to = []string{"all"}
		}
	}
	post, err := store.AppendPost(runDir, store.PostInput{
		From: from, To: to, Channel: flags["channel"], Tag: tag, Body: body,
		Sticky: boolFlag(flags, "sticky"),
	})
	if err != nil {
		fatalf("%v", err)
	}
	result := map[string]any{"seq": post.Seq, "post": post}
	if !boolFlag(flags, "no-deliver") {
		plan, _ := store.LoadPlan(runDir)
		rt, coord := "", ""
		if plan != nil {
			rt = plan.Runtime
			coord = plan.CoordThreadID
		}
		coord, t3push := resolveDirectT3Push(runDir, rt, coord)
		ctx, cancel := context.WithTimeout(context.Background(), 16*time.Second)
		delivery := router.DeliverViaDaemonOrDirect(ctx, runDir, post, rt, t3push, coord)
		cancel()
		result["delivery"] = delivery
	}
	out(boolFlag(flags, "json"), result, func() {
		targets := make([]string, len(post.To))
		for i, target := range post.To {
			targets[i] = store.SanitizeTerminalInline(target)
		}
		fmt.Printf("#%d [%s] @%s → @%s\n", post.Seq, store.SanitizeTerminalInline(post.Tag),
			store.SanitizeTerminalInline(post.From), strings.Join(targets, ",@"))
	})
}

func cmdRead(args []string) {
	_, flags, err := parseFlagsInterspersed(args, map[string]bool{
		"run": true, "since": true, "to": true, "from": true, "tag": true, "channel": true, "tail": true,
	})
	if err != nil {
		fatalf("%v", err)
	}
	runDir := resolveRunDir(flags)
	var filter store.ReadFilter
	if v := flags["since"]; v != "" {
		filter.Since, _ = strconv.ParseInt(v, 10, 64)
	}
	filter.To = flags["to"]
	filter.From = flags["from"]
	filter.Tag = flags["tag"]
	filter.Channel = flags["channel"]
	if v := flags["tail"]; v != "" {
		filter.Tail, _ = strconv.Atoi(v)
	}
	posts, err := store.ReadPosts(runDir, filter)
	if err != nil {
		fatalf("%v", err)
	}
	out(boolFlag(flags, "json"), posts, func() {
		for _, p := range posts {
			targets := make([]string, len(p.To))
			for i, target := range p.To {
				targets[i] = store.SanitizeTerminalInline(target)
			}
			fmt.Printf("#%-4d %-10s @%s → @%s  %s\n  %s\n",
				p.Seq, "["+store.SanitizeTerminalInline(p.Tag)+"]", store.SanitizeTerminalInline(p.From),
				strings.Join(targets, ",@"), store.SanitizeTerminalInline(p.Ts), store.SanitizeTerminal(p.Body))
		}
	})
}

func cmdDigest(args []string) {
	_, flags, err := parseFlagsInterspersed(args, map[string]bool{
		"run": true, "for": true, "since": true, "max-chars": true,
	})
	if err != nil {
		fatalf("%v", err)
	}
	runDir := resolveRunDir(flags)
	forMember := flags["for"]
	if forMember == "" {
		fatalf("--for is required")
	}
	var since int64
	sinceSet := false
	if v := flags["since"]; v != "" {
		since, _ = strconv.ParseInt(v, 10, 64)
		sinceSet = true
	}
	if !sinceSet {
		if roster, err := store.LoadRoster(runDir); err == nil {
			for _, m := range roster.Members {
				if m.ID == store.NormalizeID(forMember) {
					since = m.ReadSeq
				}
			}
		}
	}
	maxChars := 6000
	if v := flags["max-chars"]; v != "" {
		maxChars, _ = strconv.Atoi(v)
	}
	res, err := store.Digest(runDir, forMember, since, maxChars)
	if err != nil {
		fatalf("%v", err)
	}
	out(boolFlag(flags, "json"), res, func() {
		fmt.Print(res.Text)
	})
}

func cmdRexLayout(args []string) {
	_, flags, err := parseFlagsInterspersed(args, map[string]bool{
		"run": true, "coord-block": true, "ratio": true,
	})
	if err != nil {
		fatalf("%v", err)
	}
	runDir := resolveRunDir(flags)
	res, err := router.RexLayout(runDir, flags["coord-block"], flags["ratio"])
	if err != nil {
		fatalf("%v", err)
	}
	out(boolFlag(flags, "json"), res, func() { printJSON(res) })
}

func cmdRexSpawn(args []string) {
	_, flags, err := parseFlagsInterspersed(args, map[string]bool{
		"run": true, "id": true, "role-group": true, "agent": true, "model": true,
		"cwd": true, "brief-file": true, "dsh-profile": true, "keep-env": true,
	})
	if err != nil {
		fatalf("%v", err)
	}
	runDir := resolveRunDir(flags)
	if flags["agent"] == "" {
		fatalf("--agent is required")
	}
	res, err := router.RexSpawn(router.RexSpawnOpts{
		RunDir: runDir, ID: flags["id"], RoleGroup: flags["role-group"],
		Agent: flags["agent"], Model: flags["model"], Cwd: flags["cwd"],
		BriefFile: flags["brief-file"], DshProfile: flags["dsh-profile"],
		ScrubEnv: boolFlag(flags, "scrub-env"), KeepEnv: splitCSV(flags["keep-env"]),
	})
	if err != nil {
		fatalf("%v", err)
	}
	out(boolFlag(flags, "json"), res, func() { printJSON(res) })
}

func cmdWorkerWrap(args []string) {
	var extra []string
	mainArgs := args
	for i, a := range args {
		if a == "--" {
			mainArgs = args[:i]
			extra = args[i+1:]
			break
		}
	}
	_, flags, err := parseFlagsInterspersed(mainArgs, map[string]bool{
		"run": true, "id": true, "agent": true, "model": true, "brief-file": true, "dsh-profile": true, "keep-env": true,
	})
	if err != nil {
		fatalf("%v", err)
	}
	runDir := resolveRunDir(flags)
	code := router.WorkerWrap(router.WorkerWrapOpts{
		RunDir: runDir, ID: flags["id"], Agent: flags["agent"],
		Model: flags["model"], BriefFile: flags["brief-file"], DshProfile: flags["dsh-profile"], ExtraArgs: extra,
		ScrubEnv: boolFlag(flags, "scrub-env"), KeepEnv: splitCSV(flags["keep-env"]),
	})
	os.Exit(code)
}

func cmdWorktree(args []string) {
	if len(args) == 0 {
		fatalf("usage: swarmctl worktree create|list|landing-check|remove ...")
	}
	sub := args[0]
	_, flags, err := parseFlagsInterspersed(args[1:], map[string]bool{
		"run": true, "member": true, "id": true, "base": true, "branch": true,
	})
	if err != nil {
		fatalf("%v", err)
	}
	runDir := resolveRunDir(flags)
	member := flags["member"]
	if member == "" {
		member = flags["id"]
	}
	jsonMode := boolFlag(flags, "json")

	switch sub {
	case "create":
		res, err := worktree.Create(worktree.CreateOpts{
			RunDir: runDir, MemberID: member, BaseRef: flags["base"], Branch: flags["branch"],
		})
		if err != nil {
			fatalf("%v", err)
		}
		out(jsonMode, res, func() { fmt.Printf("worktree %s on %s\n", res.WorktreePath, res.Branch) })
	case "list":
		infos, err := worktree.List(runDir)
		if err != nil {
			fatalf("%v", err)
		}
		out(jsonMode, infos, func() {
			for _, i := range infos {
				dirty := ""
				if i.Dirty {
					dirty = " (dirty)"
				}
				fmt.Printf("@%s  %s  ⎇ %s%s\n", i.MemberID, i.WorktreePath, i.Branch, dirty)
			}
		})
	case "landing-check":
		report, err := worktree.LandingCheck(runDir, member, flags["base"])
		if err != nil {
			fatalf("%v", err)
		}
		out(jsonMode, report, func() {
			for _, item := range report.Items {
				fmt.Printf("@%s clean=%v commits_ahead=%d merge_clean=%v dirty=%d untracked=%d missing=%v\n",
					item.MemberID, item.Clean, item.CommitsAhead, item.MergeClean,
					len(item.DirtyModified), len(item.Untracked), item.WorktreeMissing)
			}
			fmt.Printf("overall clean=%v\n", report.Clean)
		})
		if boolFlag(flags, "strict") && !report.Clean {
			os.Exit(1)
		}
	case "remove":
		if err := worktree.Remove(runDir, member, boolFlag(flags, "force")); err != nil {
			fatalf("%v", err)
		}
		out(jsonMode, map[string]any{"ok": true}, func() { fmt.Println("worktree removed") })
	default:
		fatalf("unknown worktree subcommand %q", sub)
	}
}

func cmdServe(args []string) {
	_, flags, err := parseFlagsInterspersed(args, map[string]bool{
		"run": true, "port": true, "idle-timeout": true, "runtime": true, "coord-thread-id": true,
	})
	if err != nil {
		fatalf("%v", err)
	}
	runDir := resolveRunDir(flags)
	runID := flags["run"]
	if runID == "" {
		if plan, err := store.LoadPlan(runDir); err == nil {
			runID = plan.RunID
		}
	}
	port := 0
	if v := flags["port"]; v != "" {
		port, _ = strconv.Atoi(v)
	}
	idle := 2 * time.Hour
	if v := flags["idle-timeout"]; v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			idle = d
		}
	}
	plan, _ := store.LoadPlan(runDir)
	rt := flags["runtime"]
	coord := ""
	if plan != nil {
		if rt == "" {
			rt = plan.Runtime
		}
		coord = plan.CoordThreadID
	}
	if flags["coord-thread-id"] != "" {
		coord = flags["coord-thread-id"]
	}
	if rt == "" {
		info, derr := envdetect.Detect("")
		if derr != nil {
			fatalf("%v", derr)
		}
		rt = info.Runtime
	}
	if rt == "t3" {
		coord = envdetect.ResolveCoordThreadID(coord)
	}
	opts := server.DaemonOpts{
		RunDir: runDir, RunID: runID, Port: port, IdleTimeout: idle,
		NoT3Push: boolFlag(flags, "no-t3-push"), Runtime: rt, CoordThreadID: coord,
	}
	jsonMode := boolFlag(flags, "json")

	if boolFlag(flags, "detach") {
		si, err := server.EnsureDaemon(opts)
		if err != nil {
			fatalf("serve: %v", err)
		}
		out(jsonMode, si, func() {
			fmt.Printf("daemon at %s (pid %d, run %s)\n", server.RedactURL(si.URL), si.PID, si.RunID)
		})
		return
	}
	// default & --foreground: run in foreground. Detached children inherit this
	// mode with stdout/stderr redirected to server.log, so human output must be redacted.
	opts.OnReady = func(si *store.ServerInfo) {
		if jsonMode {
			printJSON(si)
		} else {
			fmt.Printf("serving %s (run %s)\n", server.RedactURL(si.URL), si.RunID)
		}
	}
	if _, err := server.RunForeground(opts); err != nil {
		fatalf("serve: %v", err)
	}
}

func cmdTUI(args []string) {
	_, flags, err := parseFlagsInterspersed(args, map[string]bool{"run": true})
	if err != nil {
		fatalf("%v", err)
	}
	runDir := resolveRunDir(flags)
	if err := tui.Run(runDir); err != nil {
		fatalf("tui: %v", err)
	}
}

func daemonAlive(runDir string, si *store.ServerInfo, runID string) bool {
	_, healthy := server.HealthyDaemon(runDir)
	return healthy || (server.PidAlive(si.PID) && server.VerifySwarmctlProcess(si.PID, runID, si.ProcessStart))
}

func cmdStop(args []string) {
	_, flags, err := parseFlagsInterspersed(args, map[string]bool{"run": true})
	if err != nil {
		fatalf("%v", err)
	}
	runDir := resolveRunDir(flags)
	plan, planErr := store.LoadPlan(runDir)

	runID := flags["run"]
	if planErr == nil {
		runID = plan.RunID
	}

	stopped := false
	si, loadErr := store.LoadServerInfo(runDir)
	if loadErr != nil && !os.IsNotExist(loadErr) {
		fatalf("cannot verify daemon state from server.json: %v", loadErr)
	}
	if loadErr == nil {
		_, wasHealthy := server.HealthyDaemon(runDir)
		httpOK := stopDaemon(si)
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) && daemonAlive(runDir, si, runID) {
			time.Sleep(100 * time.Millisecond)
		}
		terminated := false
		if server.PidAlive(si.PID) && server.VerifySwarmctlProcess(si.PID, runID, si.ProcessStart) {
			if err := server.TerminatePID(si.PID); err == nil {
				terminated = true
			}
			deadline = time.Now().Add(3 * time.Second)
			for time.Now().Before(deadline) && server.PidAlive(si.PID) && server.VerifySwarmctlProcess(si.PID, runID, si.ProcessStart) {
				time.Sleep(100 * time.Millisecond)
			}
		}
		_, stillHealthy := server.HealthyDaemon(runDir)
		stillPID := server.PidAlive(si.PID) && server.VerifySwarmctlProcess(si.PID, runID, si.ProcessStart)
		if stillHealthy || stillPID {
			fatalf("failed to stop daemon pid %d", si.PID)
		}
		stopped = httpOK || wasHealthy || terminated
		if lk, err := store.TryLockFile(filepath.Join(runDir, "server.lock")); err == nil {
			store.RemoveServerInfo(runDir)
			store.UnlockAndClose(lk)
		}
	}

	closedBlocks := []string{}
	if boolFlag(flags, "close-rex-panes") && planErr == nil {
		if roster, err := store.LoadRoster(runDir); err == nil {
			ids := []string{}
			for _, m := range roster.Members {
				if m.RexBlockID != "" && m.RexBlockID != plan.CoordBlockID {
					ids = append(ids, m.RexBlockID)
				}
			}
			if plan.BoardBlockID != "" && plan.BoardBlockID != plan.CoordBlockID {
				ids = append(ids, plan.BoardBlockID)
			}
			seen := map[string]bool{}
			uniq := []string{}
			for _, id := range ids {
				if !seen[id] {
					seen[id] = true
					uniq = append(uniq, id)
				}
			}
			if len(uniq) > 0 {
				if err := router.RexCloseBlocks(uniq); err == nil {
					closedBlocks = uniq
				}
			}
		}
	}
	if planErr == nil && plan.Status != "completed" {
		if _, err := store.UpdatePlan(runDir, func(p *store.Plan) error {
			p.Status = "completed"
			return nil
		}); err != nil {
			fatalf("mark run completed: %v", err)
		}
	}
	res := map[string]any{
		"ok": true, "run_id": runID, "server_stopped": stopped,
		"closed_blocks": closedBlocks, "status": "completed",
	}
	out(boolFlag(flags, "json"), res, func() {
		fmt.Println("run stopped")
	})
}

func stopDaemon(si *store.ServerInfo) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	url := fmt.Sprintf("http://127.0.0.1:%d/api/internal/shutdown", si.Port)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, nil)
	if err != nil {
		return false
	}
	req.Header.Set("X-Swarm-Token", si.Token)
	resp, err := (&http.Client{Timeout: 3 * time.Second}).Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	return resp.StatusCode == 200
}

func cmdRuns(args []string) {
	_, flags, err := parseFlagsInterspersed(args, map[string]bool{
		"status": true, "limit": true,
	})
	if err != nil {
		fatalf("%v", err)
	}
	limit := 0
	if v := flags["limit"]; v != "" {
		limit, _ = strconv.Atoi(v)
	}
	runs, err := store.ListRuns(flags["status"], limit)
	if err != nil {
		fatalf("runs: %v", err)
	}
	out(boolFlag(flags, "json"), runs, func() {
		if len(runs) == 0 {
			fmt.Println("no swarm runs found")
			return
		}
		for _, r := range runs {
			star := " "
			if r.Latest {
				star = "*"
			}
			fmt.Printf("%s %-20s %-10s %-16s members=%d(w:%d/d:%d/e:%d)  %s\n",
				star, r.RunID, r.Status, r.ProjectSlug,
				r.MemberCount, r.WorkingCount, r.DoneCount, r.ErrorCount,
				store.SanitizeTerminalInline(r.Title))
		}
	})
}

func cmdRex(args []string) {
	if len(args) == 0 {
		fatalf("usage: swarmctl rex install|uninstall|status ...")
	}
	sub := args[0]
	_, flags, err := parseFlagsInterspersed(args[1:], map[string]bool{
		"config": true, "bin": true,
	})
	if err != nil {
		fatalf("%v", err)
	}
	jsonMode := boolFlag(flags, "json")

	switch sub {
	case "install":
		res, err := rexplugin.Install(rexplugin.InstallOpts{
			ConfigPath: flags["config"],
			BinPath:    flags["bin"],
			NoReload:   boolFlag(flags, "no-reload"),
			SkipCheck:  boolFlag(flags, "skip-check"),
		})
		if err != nil {
			fatalf("rex install: %v", err)
		}
		out(jsonMode, res, func() {
			fmt.Printf("✓ Installed Agent Swarm Rex plugin (%s)\n", res.PluginHash)
			fmt.Printf("  plugin: %s\n", res.PluginPath)
			fmt.Printf("  config: %s\n", res.ConfigPath)
			if res.Checked {
				fmt.Println("✓ Checked Rex config")
			}
			if res.Reloaded {
				fmt.Println("✓ Reloaded Rex")
			}
			for _, w := range res.Warnings {
				fmt.Fprintf(os.Stderr, "warning: %s\n", w)
			}
			fmt.Println("Agent Swarm is in Rex's command palette. Press Ctrl+Shift+P (or Cmd+Shift+P on macOS) and type Swarm.")
		})
	case "uninstall":
		res, err := rexplugin.Uninstall(rexplugin.UninstallOpts{
			ConfigPath: flags["config"],
			NoReload:   boolFlag(flags, "no-reload"),
		})
		if err != nil {
			fatalf("rex uninstall: %v", err)
		}
		out(jsonMode, res, func() {
			if res.RemovedBlock || res.RemovedPlugin {
				fmt.Printf("✓ Removed Agent Swarm Rex plugin from %s\n", res.ConfigPath)
			} else {
				fmt.Println("Agent Swarm Rex plugin was not installed.")
			}
			if res.Reloaded {
				fmt.Println("✓ Reloaded Rex")
			}
			for _, w := range res.Warnings {
				fmt.Fprintf(os.Stderr, "warning: %s\n", w)
			}
		})
	case "status":
		res, err := rexplugin.Status(rexplugin.StatusOpts{
			ConfigPath: flags["config"],
		})
		if err != nil {
			fatalf("rex status: %v", err)
		}
		out(jsonMode, res, func() {
			state := "not installed"
			if res.Installed {
				if res.UpToDate {
					state = "installed (up to date)"
				} else {
					state = "installed (update available — run `swarmctl rex install`)"
				}
			}
			fmt.Printf("status: %s\n", state)
			fmt.Printf("config: %s\n", res.ConfigPath)
			fmt.Printf("plugin: %s\n", res.PluginPath)
			fmt.Printf("hash:   installed=%s embedded=%s\n", res.InstalledHash, res.EmbeddedHash)
			if res.RexBinary != "" {
				fmt.Printf("rex:    %s\n", res.RexBinary)
			}
		})
	default:
		fatalf("unknown rex subcommand %q (expected install, uninstall, or status)", sub)
	}
}
