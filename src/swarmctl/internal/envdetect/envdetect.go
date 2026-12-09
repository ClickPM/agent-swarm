package envdetect

import (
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
	OS                  string   `json:"os"`
	Arch                string   `json:"arch"`
	T3                  T3Info   `json:"t3"`
	Rex                 RexInfo  `json:"rex"`
	Tmux                TmuxInfo `json:"tmux"`
	AvailableCLIs       []string `json:"available_clis"`
	DshProfiles         []string `json:"dsh_profiles,omitempty"`
	RecommendedTemplate string   `json:"recommended_template"`
}

// CanT3Push reports whether a complete T3 MCP push channel is configured.
func CanT3Push(threadID string) bool {
	if threadID == "" {
		threadID = os.Getenv("T3CODE_THREAD_ID")
	}
	if threadID == "" || os.Getenv("T3_ACP_MCP_ENDPOINT") == "" || os.Getenv("T3_ACP_MCP_AUTHORIZATION") == "" {
		return false
	}
	return os.Getenv("T3_ACP_MCP_NODE") != "" || os.Getenv("T3_ACP_MCP_CALL") != ""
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

	info := EnvInfo{
		OS:   runtime.GOOS,
		Arch: runtime.GOARCH,
		T3: T3Info{
			Detected:      t3Thread != "" || acpNode != "" || acpCall != "",
			ThreadID:      t3Thread,
			AcpNode:       firstNonEmpty(acpNode, acpCall),
			AcpEntrypoint: acpEntry,
			CanPush:       CanT3Push(t3Thread),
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
