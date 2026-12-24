package rexplugin

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"agent-swarm/swarmctl/internal/store"
)

//go:embed plugin.lua
var pluginSource []byte

const (
	blockStart = "-- >>> agent-swarm >>>"
	blockEnd   = "-- <<< agent-swarm <<<"
)

// PluginSource returns the embedded Rex Lua plugin bytes.
func PluginSource() []byte {
	out := make([]byte, len(pluginSource))
	copy(out, pluginSource)
	return out
}

// PluginHash returns the 16-hex-char SHA-256 fingerprint of the embedded plugin.
func PluginHash() string {
	sum := sha256.Sum256(pluginSource)
	return hex.EncodeToString(sum[:8])
}

// DefaultConfigPath resolves Rex's init.lua path matching Rex's own rules:
//   - REX_CONFIG if set
//   - Windows: %AppData%\rex\init.lua
//   - Unix/macOS: $XDG_CONFIG_HOME/rex/init.lua or ~/.config/rex/init.lua
func DefaultConfigPath() (string, error) {
	if v := strings.TrimSpace(os.Getenv("REX_CONFIG")); v != "" {
		return filepath.Abs(v)
	}
	if runtime.GOOS == "windows" {
		appData := strings.TrimSpace(os.Getenv("APPDATA"))
		if appData == "" {
			cfgDir, err := os.UserConfigDir()
			if err != nil {
				return "", fmt.Errorf("resolve Windows Rex config dir: %w", err)
			}
			appData = cfgDir
		}
		return filepath.Join(appData, "rex", "init.lua"), nil
	}
	if xdg := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); xdg != "" {
		return filepath.Join(xdg, "rex", "init.lua"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home dir: %w", err)
	}
	return filepath.Join(home, ".config", "rex", "init.lua"), nil
}

// PluginPathForConfig returns <config_dir>/plugins/agent-swarm/init.lua.
func PluginPathForConfig(configPath string) string {
	return filepath.Join(filepath.Dir(configPath), "plugins", "agent-swarm", "init.lua")
}

// ResolveBinary returns the absolute path to the swarmctl binary.
func ResolveBinary(override string) (string, error) {
	if strings.TrimSpace(override) != "" {
		return filepath.Abs(override)
	}
	exe, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("resolve swarmctl binary path: %w", err)
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	return filepath.Abs(exe)
}

// luaQuote returns a double-quoted Lua string literal with backslashes and quotes escaped.
func luaQuote(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 2)
	b.WriteByte('"')
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		default:
			b.WriteByte(s[i])
		}
	}
	b.WriteByte('"')
	return b.String()
}

func renderManagedBlock(pluginPath, binPath, hash string) string {
	var b strings.Builder
	b.WriteString(blockStart + "\n")
	b.WriteString("-- Managed by `swarmctl rex install`; `swarmctl rex uninstall` removes it.\n")
	b.WriteString("-- plugin: " + hash + "\n")
	b.WriteString(fmt.Sprintf("dofile(%s).setup({ bin = { %s } })\n", luaQuote(pluginPath), luaQuote(binPath)))
	b.WriteString(blockEnd)
	return b.String()
}

func upsertManagedBlock(existing, managed string) string {
	norm := strings.ReplaceAll(existing, "\r\n", "\n")
	startIdx := strings.Index(norm, blockStart)
	if startIdx >= 0 {
		afterStart := startIdx + len(blockStart)
		if endRel := strings.Index(norm[afterStart:], blockEnd); endRel >= 0 {
			endIdx := afterStart + endRel + len(blockEnd)
			before := norm[:startIdx]
			after := norm[endIdx:]
			combined := before + managed + after
			if !strings.HasSuffix(combined, "\n") {
				combined += "\n"
			}
			return combined
		}
	}
	trimmed := strings.TrimRight(norm, "\n")
	if trimmed == "" {
		return managed + "\n"
	}
	return trimmed + "\n\n" + managed + "\n"
}

func removeManagedBlock(existing string) (string, bool) {
	norm := strings.ReplaceAll(existing, "\r\n", "\n")
	startIdx := strings.Index(norm, blockStart)
	if startIdx < 0 {
		return existing, false
	}
	afterStart := startIdx + len(blockStart)
	endRel := strings.Index(norm[afterStart:], blockEnd)
	if endRel < 0 {
		return existing, false
	}
	endIdx := afterStart + endRel + len(blockEnd)
	// Consume trailing newline(s) immediately following the block.
	for endIdx < len(norm) && norm[endIdx] == '\n' {
		endIdx++
	}
	before := strings.TrimRight(norm[:startIdx], "\n")
	after := strings.TrimLeft(norm[endIdx:], "\n")
	switch {
	case before == "" && after == "":
		return "", true
	case before == "":
		return after, true
	case after == "":
		return before + "\n", true
	default:
		return before + "\n\n" + after, true
	}
}

func extractInstalledHash(configText string) string {
	norm := strings.ReplaceAll(configText, "\r\n", "\n")
	startIdx := strings.Index(norm, blockStart)
	if startIdx < 0 {
		return ""
	}
	afterStart := startIdx + len(blockStart)
	endRel := strings.Index(norm[afterStart:], blockEnd)
	if endRel < 0 {
		return ""
	}
	block := norm[startIdx : afterStart+endRel]
	for _, line := range strings.Split(block, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "-- plugin:") {
			return strings.TrimSpace(strings.TrimPrefix(line, "-- plugin:"))
		}
	}
	return ""
}

// FindRexCLI looks for the `rex` binary on PATH or standard install locations.
func FindRexCLI() string {
	if p, err := exec.LookPath("rex"); err == nil {
		return p
	}
	if runtime.GOOS == "windows" {
		if local := os.Getenv("LOCALAPPDATA"); local != "" {
			cand := filepath.Join(local, "Superlogical", "Rex", "bin", "rex.exe")
			if st, err := os.Stat(cand); err == nil && !st.IsDir() {
				return cand
			}
		}
		return ""
	}
	home, _ := os.UserHomeDir()
	candidates := []string{
		filepath.Join(home, ".local", "bin", "rex"),
		"/opt/homebrew/bin/rex",
		"/usr/local/bin/rex",
		"/Applications/Rex.app/Contents/MacOS/rex",
	}
	for _, c := range candidates {
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			return c
		}
	}
	return ""
}

var runRexCmd = func(rexBin, configPath string, args ...string) (string, error) {
	cmd := exec.Command(rexBin, args...)
	cmd.Env = append(os.Environ(), "REX_CONFIG="+configPath)
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

type InstallOpts struct {
	ConfigPath string
	BinPath    string
	NoReload   bool
	SkipCheck  bool
}

type InstallResult struct {
	OK          bool     `json:"ok"`
	ConfigPath  string   `json:"config_path"`
	PluginPath  string   `json:"plugin_path"`
	BinaryPath  string   `json:"binary_path"`
	PluginHash  string   `json:"plugin_hash"`
	Checked     bool     `json:"checked"`
	Reloaded    bool     `json:"reloaded"`
	Warnings    []string `json:"warnings,omitempty"`
}

func Install(opts InstallOpts) (*InstallResult, error) {
	cfgPath := opts.ConfigPath
	if cfgPath == "" {
		var err error
		cfgPath, err = DefaultConfigPath()
		if err != nil {
			return nil, err
		}
	}
	binPath, err := ResolveBinary(opts.BinPath)
	if err != nil {
		return nil, err
	}
	pluginPath := PluginPathForConfig(cfgPath)
	hash := PluginHash()

	if err := os.MkdirAll(filepath.Dir(pluginPath), 0o755); err != nil {
		return nil, fmt.Errorf("create plugin dir: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
		return nil, fmt.Errorf("create rex config dir: %w", err)
	}

	// Remember previous init.lua so we can roll back if `rex config check` fails.
	prevBytes, prevErr := os.ReadFile(cfgPath)
	hadPrev := prevErr == nil
	if prevErr != nil && !os.IsNotExist(prevErr) {
		return nil, fmt.Errorf("read %s: %w", cfgPath, prevErr)
	}

	if err := store.AtomicWriteFile(pluginPath, pluginSource, 0o644); err != nil {
		return nil, fmt.Errorf("write plugin %s: %w", pluginPath, err)
	}

	managed := renderManagedBlock(pluginPath, binPath, hash)
	nextConfig := upsertManagedBlock(string(prevBytes), managed)
	if err := store.AtomicWriteFile(cfgPath, []byte(nextConfig), 0o644); err != nil {
		return nil, fmt.Errorf("write %s: %w", cfgPath, err)
	}

	res := &InstallResult{
		OK:         true,
		ConfigPath: cfgPath,
		PluginPath: pluginPath,
		BinaryPath: binPath,
		PluginHash: hash,
	}

	rexBin := FindRexCLI()
	if rexBin == "" {
		res.Warnings = append(res.Warnings, "rex CLI not found in PATH; skipped config check and reload")
		return res, nil
	}

	if !opts.SkipCheck {
		if out, err := runRexCmd(rexBin, cfgPath, "config", "check"); err != nil {
			// Roll back init.lua so we never leave a broken Rex config behind.
			if hadPrev {
				_ = store.AtomicWriteFile(cfgPath, prevBytes, 0o644)
			} else {
				_ = os.Remove(cfgPath)
			}
			return nil, fmt.Errorf("rex config check failed (rolled back %s): %v (%s)", cfgPath, err, out)
		}
		res.Checked = true
	}

	if !opts.NoReload {
		if out, err := runRexCmd(rexBin, cfgPath, "config", "reload"); err != nil {
			res.Warnings = append(res.Warnings, fmt.Sprintf("rex config reload did not complete (is Rex running?): %s", out))
		} else {
			res.Reloaded = true
		}
	}

	return res, nil
}

type UninstallOpts struct {
	ConfigPath string
	NoReload   bool
}

type UninstallResult struct {
	OK            bool     `json:"ok"`
	ConfigPath    string   `json:"config_path"`
	PluginPath    string   `json:"plugin_path"`
	RemovedBlock  bool     `json:"removed_block"`
	RemovedPlugin bool     `json:"removed_plugin"`
	Reloaded      bool     `json:"reloaded"`
	Warnings      []string `json:"warnings,omitempty"`
}

func Uninstall(opts UninstallOpts) (*UninstallResult, error) {
	cfgPath := opts.ConfigPath
	if cfgPath == "" {
		var err error
		cfgPath, err = DefaultConfigPath()
		if err != nil {
			return nil, err
		}
	}
	pluginPath := PluginPathForConfig(cfgPath)
	res := &UninstallResult{
		OK:         true,
		ConfigPath: cfgPath,
		PluginPath: pluginPath,
	}

	if data, err := os.ReadFile(cfgPath); err == nil {
		if updated, removed := removeManagedBlock(string(data)); removed {
			if err := store.AtomicWriteFile(cfgPath, []byte(updated), 0o644); err != nil {
				return nil, fmt.Errorf("update %s: %w", cfgPath, err)
			}
			res.RemovedBlock = true
		}
	} else if !os.IsNotExist(err) {
		return nil, fmt.Errorf("read %s: %w", cfgPath, err)
	}

	if err := os.Remove(pluginPath); err == nil {
		res.RemovedPlugin = true
		_ = os.Remove(filepath.Dir(pluginPath))
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("remove %s: %w", pluginPath, err)
	}

	if !opts.NoReload {
		if rexBin := FindRexCLI(); rexBin != "" {
			if out, err := runRexCmd(rexBin, cfgPath, "config", "reload"); err != nil {
				res.Warnings = append(res.Warnings, fmt.Sprintf("rex config reload skipped: %s", out))
			} else {
				res.Reloaded = true
			}
		}
	}
	return res, nil
}

type StatusOpts struct {
	ConfigPath string
}

type StatusResult struct {
	Installed     bool   `json:"installed"`
	UpToDate      bool   `json:"up_to_date"`
	ConfigPath    string `json:"config_path"`
	PluginPath    string `json:"plugin_path"`
	InstalledHash string `json:"installed_hash,omitempty"`
	EmbeddedHash  string `json:"embedded_hash"`
	RexBinary     string `json:"rex_binary,omitempty"`
}

func Status(opts StatusOpts) (*StatusResult, error) {
	cfgPath := opts.ConfigPath
	if cfgPath == "" {
		var err error
		cfgPath, err = DefaultConfigPath()
		if err != nil {
			return nil, err
		}
	}
	pluginPath := PluginPathForConfig(cfgPath)
	embeddedHash := PluginHash()
	res := &StatusResult{
		ConfigPath:   cfgPath,
		PluginPath:   pluginPath,
		EmbeddedHash: embeddedHash,
		RexBinary:    FindRexCLI(),
	}

	cfgBytes, cfgErr := os.ReadFile(cfgPath)
	plugBytes, plugErr := os.ReadFile(pluginPath)
	if cfgErr == nil {
		res.InstalledHash = extractInstalledHash(string(cfgBytes))
	}
	if cfgErr == nil && plugErr == nil && strings.Contains(string(cfgBytes), blockStart) {
		res.Installed = true
		sum := sha256.Sum256(plugBytes)
		actualHash := hex.EncodeToString(sum[:8])
		res.UpToDate = actualHash == embeddedHash && res.InstalledHash == embeddedHash
	}
	return res, nil
}
