package router

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

// T3Push pushes a message into the T3 coordinator thread via acp-mcp-call.
func T3Push(parent context.Context, threadID, message string) error {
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

	if os.Getenv("T3_ACP_MCP_ENDPOINT") == "" || os.Getenv("T3_ACP_MCP_AUTHORIZATION") == "" {
		return errors.New("t3 push requires T3_ACP_MCP_ENDPOINT and T3_ACP_MCP_AUTHORIZATION")
	}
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
		name, args := t3CallCommandArgs(runtime.GOOS, call)
		cmd := exec.CommandContext(ctx, name, args...)
		cmd.Stdin = strings.NewReader(asciiEscape(string(payloadJSON)))
		var stdout, stderr bytes.Buffer
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("t3 push: %v: %s", err, strings.TrimSpace(stderr.String()))
		}
		return checkMCPResult(stdout.Bytes())
	}
	return errors.New("no T3 acp-mcp-call channel available")
}

func t3CallCommandArgs(goos, call string) (string, []string) {
	lower := strings.ToLower(call)
	if goos == "windows" && (strings.HasSuffix(lower, ".cmd") || strings.HasSuffix(lower, ".bat")) {
		return "cmd.exe", []string{"/c", call, "t3_thread_send", "-"}
	}
	return call, []string{"t3_thread_send", "-"}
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

	rejectMap := func(m map[string]any) error {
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
	if err := rejectMap(obj); err != nil {
		return err
	}
	if nested, ok := obj["result"].(map[string]any); ok {
		if err := rejectMap(nested); err != nil {
			return err
		}
	}
	if sc, ok := obj["structuredContent"].(map[string]any); ok {
		if err := rejectMap(sc); err != nil {
			return err
		}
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
