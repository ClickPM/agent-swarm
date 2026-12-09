package envdetect

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

type T3Info struct {
	Detected      bool   `json:"detected"`
	ThreadID      string `json:"thread_id"`
	AcpNode       string `json:"acp_node"`
	AcpEntrypoint string `json:"acp_entrypoint"`
	CanPush       bool   `json:"can_push"`
	T3CLI         string `json:"t3_cli"`
	PushChannel   string `json:"push_channel"`
}

type RexInfo struct {
	Detected  bool   `json:"detected"`
	BlockID   string `json:"block_id"`
	SessionID string `json:"session_id"`
	CLIPath   string `json:"cli_path"`
}

type TmuxInfo struct {
	Detected bool   `json:"detected"`
	Pane     string `json:"pane"`
}

type EnvInfo struct {
	Runtime             string   `json:"runtime"`
	SwarmctlPath        string   `json:"swarmctl_path"`
	OS                  string   `json:"os"`
	Arch                string   `json:"arch"`
	T3                  T3Info   `json:"t3"`
	Rex                 RexInfo  `json:"rex"`
	Tmux                TmuxInfo `json:"tmux"`
	AvailableCLIs       []string `json:"available_clis"`
	DshProfiles         []string `json:"dsh_profiles,omitempty"`
	RecommendedTemplate string   `json:"recommended_template"`
}

// SwarmctlPath resolves the currently running swarmctl binary path.
func SwarmctlPath() string {
	p, err := os.Executable()
	if err != nil || p == "" {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(p); err == nil && resolved != "" {
		p = resolved
	}
	if abs, err := filepath.Abs(p); err == nil && abs != "" {
		p = abs
	}
	return p
}

func isExecutableFile(path string) bool {
	st, err := os.Stat(path)
	if err != nil || st.IsDir() {
		return false
	}
	if runtime.GOOS != "windows" && st.Mode().Perm()&0o111 == 0 {
		return false
	}
	return true
}

// ValidateThreadID validates a T3 thread id for safe CLI/MCP usage.
func ValidateThreadID(id string) error {
	if strings.TrimSpace(id) == "" {
		return errors.New("empty thread id")
	}
	if len(id) > 256 {
		return fmt.Errorf("thread id length %d exceeds maximum 256", len(id))
	}
	if id[0] == '-' {
		return fmt.Errorf("thread id %q must not start with '-'", id)
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') {
			continue
		}
		switch c {
		case '-', '_', '.', ':', '%':
			continue
		}
		return fmt.Errorf("thread id %q contains disallowed character %q", id, string(c))
	}
	return nil
}

// HasCmdMeta reports whether s contains characters significant to cmd.exe batch parsing.
func HasCmdMeta(s string) bool {
	return strings.ContainsAny(s, "%^&|<>\"()! \t\r\n")
}

// IsWindowsBatchPath reports whether path ends in .cmd or .bat (case-insensitive).
func IsWindowsBatchPath(path string) bool {
	lower := strings.ToLower(path)
	return strings.HasSuffix(lower, ".cmd") || strings.HasSuffix(lower, ".bat")
}

// ResolveCoordThreadID returns the explicit coord thread id or the T3CODE_THREAD_ID fallback.
func ResolveCoordThreadID(explicit string) string {
	if explicit != "" {
		return explicit
	}
	return os.Getenv("T3CODE_THREAD_ID")
}

func findT3CLI(goos, override, home string, lookPath func(string) (string, error), isExec func(string) bool) string {
	if v := strings.TrimSpace(override); v != "" {
		if filepath.IsAbs(v) || strings.ContainsAny(v, `/\`) {
			if isExec(v) {
				return v
			}
		} else if goos == "windows" && !strings.Contains(filepath.Base(v), ".") {
			if p, err := lookPath(v + ".exe"); err == nil && p != "" {
				return p
			}
			if p, err := lookPath(v); err == nil && p != "" {
				return p
			}
		} else if p, err := lookPath(v); err == nil && p != "" {
			return p
		}
	}
	binDir := ""
	if home != "" {
		binDir = filepath.Join(home, ".local", "bin")
	}
	if goos == "windows" {
		if p, err := lookPath("t3.exe"); err == nil && p != "" {
			return p
		}
		if binDir != "" && isExec(filepath.Join(binDir, "t3.exe")) {
			return filepath.Join(binDir, "t3.exe")
		}
		if p, err := lookPath("t3"); err == nil && p != "" {
			return p
		}
		if binDir != "" {
			for _, name := range []string{"t3.cmd", "t3.bat", "t3"} {
				c := filepath.Join(binDir, name)
				if isExec(c) {
					return c
				}
			}
		}
		return ""
	}
	if p, err := lookPath("t3"); err == nil && p != "" {
		return p
	}
	if binDir != "" && isExec(filepath.Join(binDir, "t3")) {
		return filepath.Join(binDir, "t3")
	}
	return ""
}

// FindT3CLI resolves the t3 CLI using SWARM_T3_CLI, PATH, then ~/.local/bin.
func FindT3CLI() string {
	home := os.Getenv("HOME")
	if home == "" {
		if h, err := os.UserHomeDir(); err == nil {
			home = h
		}
	}
	return findT3CLI(runtime.GOOS, os.Getenv("SWARM_T3_CLI"), home, exec.LookPath, isExecutableFile)
}

// T3PushChannelForThread identifies the highest-priority configured T3 push
// channel for an explicit thread id.
func T3PushChannelForThread(threadID string) string {
	if err := ValidateThreadID(threadID); err != nil {
		return "none"
	}
	if os.Getenv("T3_ACP_MCP_ENDPOINT") != "" && os.Getenv("T3_ACP_MCP_AUTHORIZATION") != "" {
		if os.Getenv("T3_ACP_MCP_NODE") != "" {
			return "acp-node"
		}
		if os.Getenv("T3_ACP_MCP_CALL") != "" {
			return "acp-call"
		}
	}
	if cli := FindT3CLI(); cli != "" {
		if runtime.GOOS == "windows" && IsWindowsBatchPath(cli) && HasCmdMeta(threadID) {
			return "none"
		}
		return "t3-cli"
	}
	return "none"
}

// CanT3PushForThread reports whether any complete T3 push channel is configured
// for an explicit thread id.
func CanT3PushForThread(threadID string) bool {
	return T3PushChannelForThread(threadID) != "none"
}

// T3PushChannel identifies the highest-priority configured T3 push channel.
func T3PushChannel(threadID string) string {
	return T3PushChannelForThread(ResolveCoordThreadID(threadID))
}

// CanT3Push reports whether any complete T3 push channel is configured.
func CanT3Push(threadID string) bool {
	return T3PushChannel(threadID) != "none"
}

// DshProfilesDir returns the dsh profiles directory.
func DshProfilesDir() string {
	if h := os.Getenv("DSH_HOME"); h != "" {
		return filepath.Join(h, "profiles")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(".dsh", "profiles")
	}
	return filepath.Join(home, ".dsh", "profiles")
}

// DshProfiles lists sorted non-hidden profile directories.
func DshProfiles() []string {
	entries, err := os.ReadDir(DshProfilesDir())
	if err != nil {
		return nil
	}
	out := []string{}
	for _, e := range entries {
		if e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
			out = append(out, e.Name())
		}
	}
	sort.Strings(out)
	return out
}

func isNonInteractiveDshProfile(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "headless", "acp", "web":
		return true
	}
	return false
}

// DshInteractiveProfiles lists profiles usable for interactive worker panes.
func DshInteractiveProfiles() []string {
	out := []string{}
	for _, p := range DshProfiles() {
		if !isNonInteractiveDshProfile(p) {
			out = append(out, p)
		}
	}
	return out
}

// SelectDshProfile validates an explicit interactive profile or selects a
// suitable interactive default. Non-interactive automation profiles are never
// selected implicitly.
func SelectDshProfile(explicit string) (string, error) {
	profiles := DshProfiles()
	interactive := DshInteractiveProfiles()
	avail := strings.Join(profiles, ", ")
	if avail == "" {
		avail = "(none)"
	}
	if explicit == "" {
		explicit = os.Getenv("SWARM_DSH_PROFILE")
	}
	if explicit != "" {
		if isNonInteractiveDshProfile(explicit) {
			return "", fmt.Errorf("dsh profile %q is non-interactive and cannot host an interactive swarm worker", explicit)
		}
		for _, p := range interactive {
			if p == explicit {
				return explicit, nil
			}
		}
		return "", fmt.Errorf("interactive dsh profile %q not found (available: %s)", explicit, avail)
	}
	for _, p := range interactive {
		if p == "tui" {
			return p, nil
		}
	}
	if len(interactive) > 0 {
		return interactive[0], nil
	}
	return "", fmt.Errorf("no interactive dsh profile found in %s (available: %s)", DshProfilesDir(), avail)
}

var knownCLIs = []string{"claude", "codex", "agy", "grok", "pi", "dsh", "rex", "tmux", "leaf", "git"}

func Detect(force string) (EnvInfo, error) {
	t3Thread := os.Getenv("T3CODE_THREAD_ID")
	acpNode := os.Getenv("T3_ACP_MCP_NODE")
	acpCall := os.Getenv("T3_ACP_MCP_CALL")
	acpEntry := os.Getenv("T3_ACP_MCP_ENTRYPOINT")
	rexBlock := os.Getenv("REX_BLOCK")
	rexSession := os.Getenv("REX_SESSION")
	tmuxEnv := os.Getenv("TMUX")

	rexPath, _ := exec.LookPath("rex")

	pushChannel := T3PushChannel(t3Thread)
	info := EnvInfo{
		OS:           runtime.GOOS,
		Arch:         runtime.GOARCH,
		SwarmctlPath: SwarmctlPath(),
		T3: T3Info{
			Detected:      t3Thread != "" || acpNode != "" || acpCall != "",
			ThreadID:      t3Thread,
			AcpNode:       firstNonEmpty(acpNode, acpCall),
			AcpEntrypoint: acpEntry,
			CanPush:       pushChannel != "none",
			T3CLI:         FindT3CLI(),
			PushChannel:   pushChannel,
		},
		Rex: RexInfo{
			Detected:  rexBlock != "",
			BlockID:   rexBlock,
			SessionID: rexSession,
			CLIPath:   rexPath,
		},
		Tmux: TmuxInfo{
			Detected: tmuxEnv != "",
			Pane:     os.Getenv("TMUX_PANE"),
		},
		AvailableCLIs: []string{},
	}
	info.DshProfiles = DshProfiles()
	for _, cli := range knownCLIs {
		if _, err := exec.LookPath(cli); err != nil {
			continue
		}
		if cli == "dsh" {
			if len(DshInteractiveProfiles()) == 0 {
				continue
			}
		}
		info.AvailableCLIs = append(info.AvailableCLIs, cli)
	}

	rt := ""
	switch {
	case force == "t3" || force == "rex" || force == "tmux" || force == "standalone":
		rt = force
	case force != "":
		return info, fmt.Errorf("unknown runtime %q (valid: t3, rex, tmux, standalone)", force)
	case t3Thread != "" || acpNode != "" || acpCall != "":
		rt = "t3"
	case rexBlock != "":
		rt = "rex"
	case tmuxEnv != "":
		rt = "tmux"
	default:
		rt = "standalone"
	}
	if force == "rex" {
		info.Rex.Detected = rexBlock != "" || rexPath != ""
	}
	info.Runtime = rt
	switch rt {
	case "t3":
		info.RecommendedTemplate = "references/runtime-t3.md"
	case "rex":
		info.RecommendedTemplate = "references/runtime-rex.md"
	default:
		info.RecommendedTemplate = "references/runtime-tmux.md"
	}
	return info, nil
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
