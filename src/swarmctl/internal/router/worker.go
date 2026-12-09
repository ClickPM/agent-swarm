package router

import (
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"

	"agent-swarm/swarmctl/internal/envdetect"
	"agent-swarm/swarmctl/internal/store"
)

// BuildAgentCmd builds the CLI invocation for a worker agent.
func BuildAgentCmd(agent, model, prompt string) ([]string, error) {
	return BuildAgentCmdWithOpts(agent, model, prompt, "", nil)
}

// BuildAgentCmdWithOpts builds agent argv with option boundaries that prevent
// prompt text from being parsed as flags.
func BuildAgentCmdWithOpts(agent, model, prompt, dshProfile string, extraArgs []string) ([]string, error) {
	args := []string{}
	addPrompt := func() {
		if prompt != "" {
			args = append(args, "--", prompt)
		}
	}
	switch agent {
	case "claude", "pi":
		if model != "" {
			args = append(args, "--model", model)
		}
		args = append(args, extraArgs...)
		addPrompt()
	case "codex", "grok":
		if model != "" {
			args = append(args, "-m", model)
		}
		args = append(args, extraArgs...)
		addPrompt()
	case "agy":
		if model != "" {
			args = append(args, "--model", model)
		}
		args = append(args, extraArgs...)
		if prompt != "" {
			args = append(args, "--prompt-interactive="+prompt)
		}
	case "dsh":
		if model != "" {
			return nil, fmt.Errorf("dsh adapter does not support --model flag; configure model in the dsh profile")
		}
		profile, err := envdetect.SelectDshProfile(dshProfile)
		if err != nil {
			return nil, err
		}
		args = append(args, "--profile", profile)
		args = append(args, extraArgs...)
		addPrompt()
	default:
		return nil, fmt.Errorf("unknown agent %q", agent)
	}
	return append([]string{agent}, args...), nil
}

type WorkerEnvOpts struct {
	SwarmctlPath string
	ScrubEnv     bool
	KeepEnv      []string
	GOOS         string // defaults to runtime.GOOS when empty
}

func dirForOS(goos, path string) string {
	if goos == "windows" {
		ix := strings.LastIndexAny(path, `\/`)
		if ix < 0 {
			return "."
		}
		if ix == 0 {
			return path[:1]
		}
		if ix == 2 && len(path) > 2 && path[1] == ':' {
			return path[:3]
		}
		return path[:ix]
	}
	return filepath.Dir(path)
}

func envKey(entry string) string {
	if ix := strings.IndexByte(entry, '='); ix >= 0 {
		return entry[:ix]
	}
	return entry
}

func keepEnvSet(keep []string, caseInsensitive bool) map[string]bool {
	out := map[string]bool{}
	for _, item := range keep {
		for _, part := range strings.Split(item, ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			if caseInsensitive {
				part = strings.ToUpper(part)
			}
			out[part] = true
		}
	}
	return out
}

func sameEnvKey(a, b string, caseInsensitive bool) bool {
	if caseInsensitive {
		return strings.EqualFold(a, b)
	}
	return a == b
}

func samePathEntry(a, b string, windows bool) bool {
	if windows {
		trim := func(s string) string {
			return strings.TrimRight(s, `\/`)
		}
		return strings.EqualFold(trim(a), trim(b))
	}
	return a == b
}

// BuildWorkerEnv constructs the child worker environment, optionally scrubbing
// secret-shaped variables and always injecting the swarmctl binary location.
func BuildWorkerEnv(base []string, opts WorkerEnvOpts) []string {
	goos := opts.GOOS
	if goos == "" {
		goos = runtime.GOOS
	}
	windows := goos == "windows"
	pathSep := ":"
	if windows {
		pathSep = ";"
	}

	keep := keepEnvSet(opts.KeepEnv, windows)
	filtered := make([]string, 0, len(base)+2)
	if opts.ScrubEnv {
		for _, entry := range base {
			key := envKey(entry)
			lookup := key
			if windows {
				lookup = strings.ToUpper(key)
			}
			if !keep[lookup] && store.IsSecretEnvName(key) {
				continue
			}
			filtered = append(filtered, entry)
		}
	} else {
		filtered = append(filtered, base...)
	}

	if opts.SwarmctlPath == "" {
		return filtered
	}

	swarmDir := dirForOS(goos, opts.SwarmctlPath)
	pathKey := "PATH"
	pathValues := []string{}
	pathInserted := false
	swarmInserted := false
	const pathPlaceholder = "\x00swarm-path\x00"
	const swarmPlaceholder = "\x00swarmctl\x00"
	kept := make([]string, 0, len(filtered)+2)
	for _, entry := range filtered {
		key := envKey(entry)
		if sameEnvKey(key, "PATH", windows) {
			if !pathInserted {
				kept = append(kept, pathPlaceholder)
				pathInserted = true
				pathKey = key
			}
			if ix := strings.IndexByte(entry, '='); ix >= 0 {
				pathValues = append(pathValues, entry[ix+1:])
			}
			continue
		}
		if sameEnvKey(key, "SWARMCTL", windows) {
			if !swarmInserted {
				kept = append(kept, swarmPlaceholder)
				swarmInserted = true
			}
			continue
		}
		kept = append(kept, entry)
	}

	mergedParts := []string{swarmDir}
	seen := map[string]bool{}
	pathKeyForSeen := func(v string) string {
		if windows {
			return strings.ToUpper(strings.TrimRight(v, `\/`))
		}
		return v
	}
	seen[pathKeyForSeen(swarmDir)] = true
	for _, value := range pathValues {
		for _, part := range strings.Split(value, pathSep) {
			if part == "" {
				continue
			}
			if samePathEntry(part, swarmDir, windows) {
				continue
			}
			key := pathKeyForSeen(part)
			if seen[key] {
				continue
			}
			seen[key] = true
			mergedParts = append(mergedParts, part)
		}
	}
	pathEntry := pathKey + "=" + strings.Join(mergedParts, pathSep)
	swarmEntry := "SWARMCTL=" + opts.SwarmctlPath
	for i, entry := range kept {
		switch entry {
		case pathPlaceholder:
			kept[i] = pathEntry
		case swarmPlaceholder:
			kept[i] = swarmEntry
		}
	}
	if !pathInserted {
		kept = append(kept, pathEntry)
	}
	if !swarmInserted {
		kept = append(kept, swarmEntry)
	}
	return kept
}

func prependedPathEntry(base []string, swarmctlPath, goos string) string {
	if swarmctlPath == "" {
		return ""
	}
	if goos == "" {
		goos = runtime.GOOS
	}
	windows := goos == "windows"
	env := BuildWorkerEnv(base, WorkerEnvOpts{SwarmctlPath: swarmctlPath, GOOS: goos})
	for _, entry := range env {
		if sameEnvKey(envKey(entry), "PATH", windows) {
			return entry
		}
	}
	return ""
}

func knownAgent(agent string) bool {
	switch agent {
	case "claude", "pi", "codex", "grok", "agy", "dsh":
		return true
	}
	return false
}

type WorkerWrapOpts struct {
	RunDir     string
	ID         string
	Agent      string
	Model      string
	BriefFile  string
	DshProfile string
	ExtraArgs  []string
	ScrubEnv   bool
	KeepEnv    []string
}

// WorkerWrap emits OSC 7501 status, runs the interactive agent CLI with
// inherited stdio, forwards signals, updates roster, returns exit code.
func WorkerWrap(opts WorkerWrapOpts) int {
	id := store.NormalizeID(opts.ID)
	setStatus := func(status string) {
		_, _ = store.UpdateRoster(opts.RunDir, func(roster *store.Roster) error {
			for i := range roster.Members {
				if roster.Members[i].ID == id {
					roster.Members[i].Status = status
					roster.Members[i].UpdatedAt = store.NowUTC()
				}
			}
			return nil
		})
	}
	failBeforeLaunch := func(format string, args ...any) int {
		msg := fmt.Sprintf(format, args...)
		fmt.Fprintln(os.Stderr, msg)
		EmitOSC7501(os.Stdout, "error", id, msg)
		setStatus("error")
		return 1
	}

	prompt := ""
	if opts.BriefFile != "" {
		data, err := os.ReadFile(opts.BriefFile)
		if err != nil {
			return failBeforeLaunch("worker-wrap: read brief file: %v", err)
		}
		prompt = strings.TrimSpace(string(data))
	}

	setStatus("working")
	EmitOSC7501(os.Stdout, "working", id, "")

	if plan, err := store.LoadPlan(opts.RunDir); err == nil && plan.RunID != "" {
		ownerTag := fmt.Sprintf("swarm:%s:%s", plan.RunID, id)
		fmt.Fprintf(os.Stdout, "\x1b]2;%s\x1b\\", stripControl(ownerTag))
		if os.Getenv("TMUX") != "" {
			if pane := os.Getenv("TMUX_PANE"); pane != "" && validateRexID(pane) == nil {
				_ = exec.Command("tmux", "set-option", "-p", "-t", pane, "@swarm_owner", ownerTag).Run()
			}
		}
	}

	argv, err := BuildAgentCmdWithOpts(opts.Agent, opts.Model, prompt, opts.DshProfile, opts.ExtraArgs)
	if err != nil {
		if knownAgent(opts.Agent) {
			return failBeforeLaunch("worker-wrap: %v", err)
		}
		// Unknown custom binary: use conventional argv but preserve a strict
		// option boundary before the prompt.
		argv = []string{opts.Agent}
		if opts.Model != "" {
			argv = append(argv, "--model", opts.Model)
		}
		argv = append(argv, opts.ExtraArgs...)
		if prompt != "" {
			argv = append(argv, "--", prompt)
		}
	}

	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Env = BuildWorkerEnv(os.Environ(), WorkerEnvOpts{SwarmctlPath: envdetect.SwarmctlPath(), ScrubEnv: opts.ScrubEnv, KeepEnv: opts.KeepEnv})

	// forward signals to the child
	sigCh := make(chan os.Signal, 4)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	done := make(chan struct{})
	go func() {
		for {
			select {
			case <-done:
				return
			case s := <-sigCh:
				if cmd.Process != nil {
					_ = cmd.Process.Signal(s)
				}
			}
		}
	}()

	runErr := cmd.Run()
	close(done)
	signal.Stop(sigCh)

	code := 0
	if runErr != nil {
		if exitErr, ok := runErr.(*exec.ExitError); ok {
			code = exitErr.ExitCode()
			if code == -1 {
				code = 1
			}
		} else {
			// failed to start (e.g. binary missing)
			fmt.Fprintf(os.Stderr, "worker-wrap: %v\n", runErr)
			code = 127
		}
	}

	if code == 0 {
		EmitOSC7501(os.Stdout, "done", id, "")
		setStatus("done")
	} else {
		EmitOSC7501(os.Stdout, "error", id, fmt.Sprintf("exit %d", code))
		setStatus("error")
	}
	return code
}
