package router

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"agent-swarm/swarmctl/internal/store"
)

func installFakeT3CLI(t *testing.T) (cliPath, argsPath, stdinPath, dir string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell test fixture")
	}
	hideT3CLI(t)
	dir = t.TempDir()
	argsPath = filepath.Join(dir, "args")
	stdinPath = filepath.Join(dir, "stdin")
	cliPath = writeExecutable(t, dir, "t3", `
printf '%s\n' "$@" > "$T3CLI_TEST_ARGS"
cat > "$T3CLI_TEST_STDIN"
if [ -n "${T3CLI_TEST_STDERR-}" ]; then printf '%s' "$T3CLI_TEST_STDERR" >&2; fi
if [ -n "${T3CLI_TEST_EXIT-}" ]; then exit "$T3CLI_TEST_EXIT"; fi
printf '%s' "${T3CLI_TEST_OUTPUT-}"
`)
	t.Setenv("SWARM_T3_CLI", cliPath)
	t.Setenv("T3CLI_TEST_ARGS", argsPath)
	t.Setenv("T3CLI_TEST_STDIN", stdinPath)
	return cliPath, argsPath, stdinPath, dir
}

func clearT3ACP(t *testing.T) {
	t.Helper()
	for _, key := range []string{"T3_ACP_MCP_NODE", "T3_ACP_MCP_CALL", "T3_ACP_MCP_ENTRYPOINT", "T3_ACP_MCP_ENDPOINT", "T3_ACP_MCP_AUTHORIZATION"} {
		t.Setenv(key, "")
	}
}

func TestT3CLIPushArgsStdinAndSuccessShapes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script fixture")
	}
	_, argsPath, stdinPath, _ := installFakeT3CLI(t)
	clearT3ACP(t)
	message := "line one\nline two 你好"
	t.Setenv("T3CLI_TEST_OUTPUT", `{"ok":true}`)
	if err := T3Push(context.Background(), "thread-1", message); err != nil {
		t.Fatalf("T3Push cli: %v", err)
	}
	argsData, err := os.ReadFile(argsPath)
	if err != nil {
		t.Fatal(err)
	}
	args := strings.Split(strings.TrimSpace(string(argsData)), "\n")
	wantArgs := []string{"thread", "send", "--json", "thread-1", "-"}
	if strings.Join(args, "\x00") != strings.Join(wantArgs, "\x00") {
		t.Fatalf("t3 argv = %q, want %q", args, wantArgs)
	}
	stdinData, err := os.ReadFile(stdinPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(stdinData) != message {
		t.Fatalf("stdin = %q, want exact message %q", stdinData, message)
	}

	for _, tc := range []struct {
		name   string
		output string
	}{
		{name: "json ok", output: `{"ok":true}`},
		{name: "json thread turn", output: `{"threadId":"t1","turnId":"u1"}`},
		{name: "json queued", output: `{"queued":true}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("T3CLI_TEST_OUTPUT", tc.output)
			if err := T3Push(context.Background(), "thread-1", "msg"); err != nil {
				t.Fatalf("output %q rejected: %v", tc.output, err)
			}
		})
	}

	for _, tc := range []struct {
		name   string
		output string
	}{
		{name: "plain text", output: "sent"},
		{name: "empty stdout", output: ""},
		{name: "null", output: "null"},
		{name: "array", output: "[]"},
		{name: "number", output: "123"},
		{name: "broken json", output: "{bad"},
	} {
		t.Run("reject "+tc.name, func(t *testing.T) {
			t.Setenv("T3CLI_TEST_OUTPUT", tc.output)
			if err := T3Push(context.Background(), "thread-1", "msg"); err == nil {
				t.Fatalf("non-json-object output %q accepted", tc.output)
			}
		})
	}
}

func TestT3CLIPushStructuredAndProcessErrors(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script fixture")
	}
	_, _, _, _ = installFakeT3CLI(t)
	clearT3ACP(t)
	for _, output := range []string{
		`{"isError":true}`,
		`{"error":"boom"}`,
		`{"ok":false}`,
		`{"result":{"isError":true}}`,
		`{"status":"error"}`,
		`{"status":"failed"}`,
	} {
		t.Setenv("T3CLI_TEST_OUTPUT", output)
		if err := T3Push(context.Background(), "thread-1", "msg"); err == nil {
			t.Fatalf("structured error output accepted: %s", output)
		}
	}

	t.Setenv("T3CLI_TEST_OUTPUT", "")
	t.Setenv("T3CLI_TEST_STDERR", "cli exploded")
	t.Setenv("T3CLI_TEST_EXIT", "7")
	err := T3Push(context.Background(), "thread-1", "msg")
	if err == nil || !strings.Contains(err.Error(), "cli exploded") {
		t.Fatalf("non-zero exit error = %v, want stderr", err)
	}
}

func TestT3CLICommandArgsWindowsAndUnix(t *testing.T) {
	name, args, cmdLine, err := t3CLICommandArgs("windows", `C:\tools\t3.cmd`, "thread-1")
	if err != nil {
		t.Fatal(err)
	}
	if name != "cmd.exe" || len(args) != 4 || args[0] != "/d" || args[1] != "/s" || args[2] != "/c" {
		t.Fatalf("windows cmd args = %q %q", name, args)
	}
	wantInner := `"C:\tools\t3.cmd" thread send --json "thread-1" -`
	if args[3] != wantInner {
		t.Fatalf("inner = %q, want %q", args[3], wantInner)
	}
	if cmdLine != `cmd.exe /d /s /c "`+wantInner+`"` {
		t.Fatalf("cmdLine = %q", cmdLine)
	}
	if _, _, _, err := t3CLICommandArgs("windows", `C:\tools\t3.bat`, "thread-1"); err != nil {
		t.Fatalf("bat: %v", err)
	}
	// native t3.exe invokes directly, no cmd.exe wrapping, and allows %
	name, args, cmdLine, err = t3CLICommandArgs("windows", `C:\tools\t3.exe`, "th%read-1")
	if err != nil {
		t.Fatal(err)
	}
	if name != `C:\tools\t3.exe` || cmdLine != "" || strings.Join(args, "\x00") != strings.Join([]string{"thread", "send", "--json", "th%read-1", "-"}, "\x00") {
		t.Fatalf("windows exe args = %q %q %q", name, args, cmdLine)
	}
	name, args, cmdLine, err = t3CLICommandArgs("linux", "/home/u/.local/bin/t3", "thread-1")
	if err != nil {
		t.Fatal(err)
	}
	if name != "/home/u/.local/bin/t3" || cmdLine != "" || strings.Join(args, "\x00") != strings.Join([]string{"thread", "send", "--json", "thread-1", "-"}, "\x00") {
		t.Fatalf("linux args = %q %q", name, args)
	}
}

func TestT3CLICommandArgsWindowsQuotingAndRejection(t *testing.T) {
	// spaces in batch path are quoted inside the cmd.exe inner command line
	_, args, _, err := t3CLICommandArgs("windows", `C:\Program Files\t3\t3.cmd`, "thread-1")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(args[3], `"C:\Program Files\t3\t3.cmd" thread send`) {
		t.Fatalf("spacey path not quoted: %q", args[3])
	}
	// '%' is valid in thread ids but a cmd.exe metacharacter: rejected for batch
	// wrappers with a native t3.exe recommendation.
	if _, _, _, err := t3CLICommandArgs("windows", `C:\tools\t3.cmd`, "a%b"); err == nil || !strings.Contains(err.Error(), "t3.exe") {
		t.Fatalf("%% id not rejected with t3.exe recommendation: %v", err)
	}
	// other cmd metacharacters are invalid thread id characters and rejected at
	// validation time, before ever reaching a batch wrapper.
	for _, id := range []string{"a^b", "a&b", "a|b", "a<b", "a>b", `a"b`, "a(b", "a)b", "a!b", "a b", "a\tb"} {
		if _, _, _, err := t3CLICommandArgs("windows", `C:\tools\t3.cmd`, id); err == nil {
			t.Fatalf("metachar id %q accepted", id)
		}
	}
	// unsafe batch paths rejected
	if _, _, _, err := t3CLICommandArgs("windows", `C:\tools%\.cmd`, "thread-1"); err == nil {
		t.Fatal("metachar batch path accepted")
	}
	// invalid thread ids rejected everywhere
	for _, id := range []string{"", "-lead", "a/b", "a\x01b"} {
		if _, _, _, err := t3CLICommandArgs("linux", "/usr/bin/t3", id); err == nil {
			t.Errorf("invalid thread id %q accepted on linux", id)
		}
	}
}

func TestValidateThreadID(t *testing.T) {
	valid := []string{"thread-1", "abc", "A0_-_.:-", strings.Repeat("a", 256), "th%20", "a:b:c"}
	for _, id := range valid {
		if err := ValidateThreadID(id); err != nil {
			t.Errorf("ValidateThreadID(%q) = %v, want nil", id, err)
		}
	}
	invalid := []string{"", "   ", "\t", "-lead", strings.Repeat("a", 257), "a b", "a/b", "a\\b", "a\x00b", "a\x01b", "héllo"}
	for _, id := range invalid {
		if err := ValidateThreadID(id); err == nil {
			t.Errorf("ValidateThreadID(%q) accepted, want error", id)
		}
	}
}

func TestT3PushWindowsBatchEndToEnd(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("windows-only end-to-end batch execution")
	}
	dir := t.TempDir()
	sub := filepath.Join(dir, "Program Tools")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	argsPath := filepath.Join(dir, "win-args.txt")
	stdinPath := filepath.Join(dir, "win-stdin.txt")
	batch := filepath.Join(sub, "t3.cmd")
	content := "@echo off\r\n" +
		"echo %*> \"%T3_WIN_ARGS%\"\r\n" +
		"more > \"%T3_WIN_STDIN%\"\r\n" +
		"echo {\"ok\":true}\r\n"
	if err := os.WriteFile(batch, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
	clearT3ACP(t)
	t.Setenv("SWARM_T3_CLI", batch)
	t.Setenv("T3_WIN_ARGS", argsPath)
	t.Setenv("T3_WIN_STDIN", stdinPath)

	if err := T3Push(context.Background(), "thread-1", "hello from win"); err != nil {
		t.Fatalf("windows batch push: %v", err)
	}
	argsData, err := os.ReadFile(argsPath)
	if err != nil {
		t.Fatalf("batch did not capture args: %v", err)
	}
	gotArgs := strings.TrimSpace(string(argsData))
	if !strings.Contains(gotArgs, "thread send --json") || !strings.Contains(gotArgs, "thread-1") {
		t.Fatalf("batch args = %q, want thread send --json ... thread-1", gotArgs)
	}
	stdinData, err := os.ReadFile(stdinPath)
	if err != nil {
		t.Fatalf("batch did not capture stdin: %v", err)
	}
	if !strings.Contains(string(stdinData), "hello from win") {
		t.Fatalf("batch stdin = %q, want message body", stdinData)
	}

	// '%' is a valid thread-id character but unsafe through cmd.exe batch wrappers
	err = T3Push(context.Background(), "thread%201", "hello")
	if err == nil || !strings.Contains(err.Error(), "t3.exe") {
		t.Fatalf("%%-thread push error = %v, want rejection mentioning t3.exe", err)
	}
}

func TestT3PushCompleteACPTakesPrecedenceOverCLI(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script fixture")
	}
	_, argsPath, _, dir := installFakeT3CLI(t)
	t.Setenv("T3CLI_TEST_OUTPUT", `{"ok":true}`)
	// If the CLI is invoked it additionally creates this sentinel.
	t.Setenv("T3CLI_TEST_STDERR", "")
	acp := writeExecutable(t, dir, "acp-call", `
cat >/dev/null
printf '%s' '{"result":{"ok":true}}'
`)
	t.Setenv("T3_ACP_MCP_NODE", "")
	t.Setenv("T3_ACP_MCP_CALL", acp)
	t.Setenv("T3_ACP_MCP_ENDPOINT", "https://mcp.example.invalid")
	t.Setenv("T3_ACP_MCP_AUTHORIZATION", "Bearer test")
	if err := T3Push(context.Background(), "thread-1", "msg"); err != nil {
		t.Fatalf("ACP T3Push: %v", err)
	}
	if _, err := os.Stat(argsPath); !os.IsNotExist(err) {
		t.Fatalf("t3 cli args file exists despite complete ACP channel: stat err=%v", err)
	}
}

func TestT3PushRejectsEmptyThreadID(t *testing.T) {
	for _, threadID := range []string{"", "   ", "\t"} {
		if err := T3Push(context.Background(), threadID, "msg"); err == nil || !strings.Contains(err.Error(), "empty thread id") {
			t.Fatalf("T3Push(%q) error = %v, want empty thread id", threadID, err)
		}
	}
}

func TestRouterDeliverSyncUsesT3CLIFallback(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script fixture")
	}
	_, _, _, _ = installFakeT3CLI(t)
	clearT3ACP(t)
	t.Setenv("T3CLI_TEST_OUTPUT", `{"ok":true}`)
	t.Setenv("SWARM_HOME", t.TempDir())
	runDir, plan, err := store.InitRun(store.InitOptions{ProjectDir: t.TempDir(), Title: "t3 cli", Runtime: "t3", T3Mode: "wave"})
	if err != nil {
		t.Fatal(err)
	}
	res := New(runDir, plan.Runtime, true, "thread-1").DeliverSync(context.Background(), &store.Post{
		Seq: 2, From: "human", To: []string{"coordinator"}, Tag: "broadcast", Body: "direction",
	})
	if res.Mode != "t3_push" || !res.OK || res.Status != "delivered" {
		t.Fatalf("delivery = %+v, want delivered t3_push", res)
	}
}
