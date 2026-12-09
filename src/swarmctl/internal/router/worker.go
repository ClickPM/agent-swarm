package router

import (
	"fmt"
	"os"
	"os/exec"
	"os/signal"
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
	cmd.Env = os.Environ()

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
