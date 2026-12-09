package router

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"agent-swarm/swarmctl/internal/envdetect"
)

// T3Push pushes a message into the T3 coordinator thread, preferring the
// complete acp-mcp-call channel and falling back to the t3 CLI.
func T3Push(parent context.Context, threadID, message string) error {
	if err := ValidateThreadID(threadID); err != nil {
		return fmt.Errorf("t3 push: %w", err)
	}
	ctx, cancel := context.WithTimeout(parent, 15*time.Second)
	defer cancel()

	payload := map[string]any{
		"threadId": threadID,
		"message":  message,
		"mode":     "queue",
	}
	payloadJSON, err := json.Marshal(payload)
	if err != nil {
		return err
	}

	hasACPCreds := os.Getenv("T3_ACP_MCP_ENDPOINT") != "" && os.Getenv("T3_ACP_MCP_AUTHORIZATION") != ""
	if hasACPCreds {
		node := os.Getenv("T3_ACP_MCP_NODE")
		if node != "" {
			args := []string{}
			if ep := os.Getenv("T3_ACP_MCP_ENTRYPOINT"); ep != "" {
				args = append(args, ep)
			}
			args = append(args, "acp-mcp-call", "t3_thread_send", "-")
			cmd := exec.CommandContext(ctx, node, args...)
			cmd.Stdin = bytes.NewReader(payloadJSON)
			cmd.Env = append(os.Environ(), "ELECTRON_RUN_AS_NODE=1")
			var stdout, stderr bytes.Buffer
			cmd.Stdout = &stdout
			cmd.Stderr = &stderr
			if err := cmd.Run(); err != nil {
				return fmt.Errorf("t3 push: %v: %s", err, strings.TrimSpace(stderr.String()))
			}
			return checkMCPResult(stdout.Bytes())
		}

		if call := os.Getenv("T3_ACP_MCP_CALL"); call != "" {
			name, args, cmdLine, err := t3CallCommandArgs(runtime.GOOS, call)
			if err != nil {
				return err
			}
			cmd := exec.CommandContext(ctx, name, args...)
			applyWindowsCmdLine(cmd, cmdLine)
			cmd.Stdin = strings.NewReader(asciiEscape(string(payloadJSON)))
			var stdout, stderr bytes.Buffer
			cmd.Stdout = &stdout
			cmd.Stderr = &stderr
			if err := cmd.Run(); err != nil {
				return fmt.Errorf("t3 push: %v: %s", err, strings.TrimSpace(stderr.String()))
			}
			return checkMCPResult(stdout.Bytes())
		}
	}

	if cli := envdetect.FindT3CLI(); cli != "" {
		name, args, cmdLine, err := t3CLICommandArgs(runtime.GOOS, cli, threadID)
		if err != nil {
			return err
		}
		cmd := exec.CommandContext(ctx, name, args...)
		applyWindowsCmdLine(cmd, cmdLine)
		cmd.Stdin = strings.NewReader(message)
		var stdout, stderr bytes.Buffer
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			detail := strings.TrimSpace(stderr.String())
			if detail == "" {
				detail = strings.TrimSpace(stdout.String())
			}
			if detail != "" {
				return fmt.Errorf("t3 cli push: %v: %s", err, detail)
			}
			return fmt.Errorf("t3 cli push: %v", err)
		}
		return checkT3CLIResult(stdout.Bytes())
	}

	if (os.Getenv("T3_ACP_MCP_NODE") != "" || os.Getenv("T3_ACP_MCP_CALL") != "") && !hasACPCreds {
		return errors.New("t3 push requires T3_ACP_MCP_ENDPOINT and T3_ACP_MCP_AUTHORIZATION (and no t3 CLI fallback found)")
	}
	return errors.New("no T3 push channel available (neither complete ACP acp-mcp-call nor t3 CLI found)")
}

func t3CallCommandArgs(goos, call string) (name string, args []string, cmdLine string, err error) {
	if goos == "windows" && envdetect.IsWindowsBatchPath(call) {
		if strings.ContainsAny(call, "\"%!&|<>^\r\n") {
			return "", nil, "", fmt.Errorf("t3 push: acp-mcp-call batch path %q contains cmd.exe metacharacters", call)
		}
		inner := fmt.Sprintf(`"%s" t3_thread_send -`, call)
		return "cmd.exe", []string{"/d", "/s", "/c", inner}, fmt.Sprintf(`cmd.exe /d /s /c "%s"`, inner), nil
	}
	return call, []string{"t3_thread_send", "-"}, "", nil
}

func t3CLICommandArgs(goos, cliPath, threadID string) (name string, args []string, cmdLine string, err error) {
	if verr := ValidateThreadID(threadID); verr != nil {
		return "", nil, "", fmt.Errorf("t3 cli push: %w", verr)
	}
	if goos == "windows" && envdetect.IsWindowsBatchPath(cliPath) {
		if envdetect.HasCmdMeta(threadID) {
			return "", nil, "", fmt.Errorf("t3 cli push: thread id %q contains cmd.exe metacharacters unsafe for %s; use native t3.exe instead", threadID, filepath.Base(cliPath))
		}
		if strings.ContainsAny(cliPath, "\"%!&|<>^\r\n") {
			return "", nil, "", fmt.Errorf("t3 cli push: batch path %q contains cmd.exe metacharacters; use native t3.exe instead", cliPath)
		}
		inner := fmt.Sprintf(`"%s" thread send --json "%s" -`, cliPath, threadID)
		return "cmd.exe", []string{"/d", "/s", "/c", inner}, fmt.Sprintf(`cmd.exe /d /s /c "%s"`, inner), nil
	}
	return cliPath, []string{"thread", "send", "--json", threadID, "-"}, "", nil
}

// ValidateThreadID validates a T3 thread id for safe CLI/MCP usage.
func ValidateThreadID(id string) error { return envdetect.ValidateThreadID(id) }

func rejectMCPErrorMap(m map[string]any) error {
	if v, ok := m["isError"].(bool); ok && v {
		return errors.New("t3 mcp call returned isError=true")
	}
	if v, present := m["error"]; present && v != nil && v != false {
		switch x := v.(type) {
		case string:
			if x != "" {
				return fmt.Errorf("t3 mcp call error: %s", x)
			}
		default:
			return fmt.Errorf("t3 mcp call error: %v", x)
		}
	}
	if v, ok := m["ok"].(bool); ok && !v {
		return errors.New("t3 mcp call returned ok=false")
	}
	return nil
}

func rejectMCPErrorObj(obj map[string]any) error {
	if err := rejectMCPErrorMap(obj); err != nil {
		return err
	}
	if nested, ok := obj["result"].(map[string]any); ok {
		if err := rejectMCPErrorMap(nested); err != nil {
			return err
		}
	}
	if sc, ok := obj["structuredContent"].(map[string]any); ok {
		if err := rejectMCPErrorMap(sc); err != nil {
			return err
		}
	}
	return nil
}

// checkMCPResult treats MCP-protocol error envelopes as failures even when the
// helper process exits zero, and requires a recognized successful result shape.
func checkMCPResult(stdout []byte) error {
	trimmed := bytes.TrimSpace(stdout)
	if len(trimmed) == 0 {
		return errors.New("empty t3 mcp response")
	}
	if trimmed[0] != '{' {
		return errors.New("non-object t3 mcp response")
	}
	var obj map[string]any
	if err := json.Unmarshal(trimmed, &obj); err != nil || obj == nil {
		return fmt.Errorf("invalid t3 mcp json response: %w", err)
	}

	if err := rejectMCPErrorObj(obj); err != nil {
		return err
	}

	recognized := obj["result"] != nil || obj["content"] != nil || obj["structuredContent"] != nil
	if v, ok := obj["ok"].(bool); ok && v {
		recognized = true
	}
	if v, ok := obj["queued"].(bool); ok && v {
		recognized = true
	}
	for _, key := range []string{"threadId", "turnId", "messageId"} {
		if v, ok := obj[key].(string); ok && v != "" {
			recognized = true
		}
	}
	if v, ok := obj["status"].(string); ok && v != "" {
		lower := strings.ToLower(v)
		if lower != "error" && lower != "failed" {
			recognized = true
		}
	}
	if !recognized {
		return errors.New("t3 mcp response missing recognized result field")
	}
	return nil
}

// checkT3CLIResult requires a valid JSON object response without error fields.
func checkT3CLIResult(stdout []byte) error {
	trimmed := bytes.TrimSpace(stdout)
	if len(trimmed) == 0 {
		return errors.New("empty t3 cli json response")
	}
	if trimmed[0] != '{' {
		return errors.New("non-object t3 cli json response")
	}
	var obj map[string]any
	if err := json.Unmarshal(trimmed, &obj); err != nil || obj == nil {
		return fmt.Errorf("invalid t3 cli json response: %w", err)
	}
	if err := rejectMCPErrorObj(obj); err != nil {
		return err
	}
	checkStatus := func(m map[string]any) error {
		if status, ok := m["status"].(string); ok {
			lower := strings.ToLower(status)
			if lower == "error" || lower == "failed" {
				return fmt.Errorf("t3 cli returned status %q", status)
			}
		}
		return nil
	}
	if err := checkStatus(obj); err != nil {
		return err
	}
	if nested, ok := obj["result"].(map[string]any); ok {
		if err := checkStatus(nested); err != nil {
			return err
		}
	}
	return nil
}

// asciiEscape escapes non-ASCII characters as \uXXXX.
func asciiEscape(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r < 128 {
			b.WriteRune(r)
		} else if r <= 0xFFFF {
			fmt.Fprintf(&b, "\\u%04x", r)
		} else {
			r1, r2 := utf16Encode(r)
			fmt.Fprintf(&b, "\\u%04x\\u%04x", r1, r2)
		}
	}
	return b.String()
}

func utf16Encode(r rune) (rune, rune) {
	r -= 0x10000
	return 0xD800 + (r >> 10), 0xDC00 + (r & 0x3FF)
}

func isKnownAgentCLI(name string) bool {
	switch normalizedShellName(name) {
	case "claude", "codex", "agy", "grok", "pi", "dsh", "swarmctl":
		return true
	}
	return false
}

func tmuxCheckPaneReady(pane string) error {
	if err := validateRexID(pane); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "tmux", "display-message", "-p", "-t", pane, "#{pane_current_command}").Output()
	if err != nil {
		return fmt.Errorf("tmux pane %s readiness check failed: %w", pane, err)
	}
	cmdName := strings.TrimSpace(string(out))
	if cmdName == "" {
		return fmt.Errorf("tmux pane %s readiness unconfirmed: empty current command", pane)
	}
	if isBareShell(cmdName) || !isKnownAgentCLI(cmdName) {
		return fmt.Errorf("tmux pane %s current command %q is not a known interactive agent, refusing terminal injection", pane, normalizedShellName(cmdName))
	}
	return nil
}

func tmuxSend(pane, line string) error {
	if err := tmuxCheckPaneReady(pane); err != nil {
		return err
	}
	if err := exec.Command("tmux", "send-keys", "-t", pane, "-l", "--", line).Run(); err != nil {
		return err
	}
	return exec.Command("tmux", "send-keys", "-t", pane, "Enter").Run()
}

// TmuxPaneAlive reports whether a tmux pane id currently resolves.
func TmuxPaneAlive(paneID string) bool {
	if err := validateRexID(paneID); err != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "tmux", "display-message", "-p", "-t", paneID, "#{pane_id}").Output()
	return err == nil && strings.TrimSpace(string(out)) == paneID
}

// TmuxPaneMeta captures live metadata for one tmux pane.
type TmuxPaneMeta struct {
	PaneID      string
	CurrentPath string
	StartPath   string
	Title       string
	SwarmOwner  string
}

// TmuxInspectPane queries live metadata for a tmux pane. It returns (meta, true)
// only when tmux resolves the exact matching pane_id.
func TmuxInspectPane(paneID string) (TmuxPaneMeta, bool) {
	if err := validateRexID(paneID); err != nil {
		return TmuxPaneMeta{}, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "tmux", "display-message", "-p", "-t", paneID,
		"#{pane_id}\t#{pane_current_path}\t#{pane_start_path}\t#{pane_title}\t#{@swarm_owner}").Output()
	if err != nil {
		return TmuxPaneMeta{}, false
	}
	line := strings.TrimRight(string(out), "\r\n")
	parts := strings.Split(line, "\t")
	if len(parts) == 0 || parts[0] != paneID {
		return TmuxPaneMeta{}, false
	}
	meta := TmuxPaneMeta{PaneID: parts[0]}
	if len(parts) > 1 {
		meta.CurrentPath = parts[1]
	}
	if len(parts) > 2 {
		meta.StartPath = parts[2]
	}
	if len(parts) > 3 {
		meta.Title = parts[3]
	}
	if len(parts) > 4 {
		meta.SwarmOwner = parts[4]
	}
	return meta, true
}

// TmuxClosePane closes a tmux pane by id.
func TmuxClosePane(paneID string) error {
	if err := validateRexID(paneID); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, "tmux", "kill-pane", "-t", paneID).Run()
}
