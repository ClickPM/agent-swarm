package envdetect

import "testing"

func TestRound2CanT3PushRequiresEndpointAndAuthorization(t *testing.T) {
	clearRuntimeEnv(t)
	t.Setenv("T3CODE_THREAD_ID", "thread-1")
	t.Setenv("T3_ACP_MCP_CALL", "/bin/echo")
	if CanT3Push("") {
		t.Fatal("CanT3Push true with call channel but missing endpoint/authorization")
	}
	t.Setenv("T3_ACP_MCP_ENDPOINT", "https://mcp.example.invalid")
	if CanT3Push("") {
		t.Fatal("CanT3Push true without authorization")
	}
	t.Setenv("T3_ACP_MCP_AUTHORIZATION", "Bearer test")
	if !CanT3Push("") {
		t.Fatal("CanT3Push false with complete call channel")
	}
}

func TestRound2DshInteractiveProfileHelpers(t *testing.T) {
	for _, name := range []string{"headless", "acp", "web", " HEADLESS "} {
		if !isNonInteractiveDshProfile(name) {
			t.Errorf("%q not classified non-interactive", name)
		}
	}
	if isNonInteractiveDshProfile("tui") {
		t.Error("tui classified non-interactive")
	}
}
