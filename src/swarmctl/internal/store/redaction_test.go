package store

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func assertRedaction(t *testing.T, input, want string, wantCount int) {
	t.Helper()
	got, count := RedactSecrets(input)
	if got != want || count != wantCount {
		t.Fatalf("RedactSecrets(%q) = (%q, %d), want (%q, %d)", input, got, count, want, wantCount)
	}
}

func TestRedactSecretsPositiveShapes(t *testing.T) {
	cases := []struct {
		name  string
		input string
		want  string
	}{
		{"sk", "use sk-abcdefghijklmnopqrstuv", "use [REDACTED]"},
		{"ghp", "ghp_abcdefghijklmnop", "[REDACTED]"},
		{"github pat", "github_pat_abcdefghijklmnop", "[REDACTED]"},
		{"xoxb", "xoxb-1234567890abcd", "[REDACTED]"},
		{"aws", "key AKIAABCDEFGHIJKLMNOP end", "key [REDACTED] end"},
		{"google", "AIzaabcdefghijklmnopqrstuvwxyzabcdefghi", "[REDACTED]"},
		{"bare bearer", "use Bearer abcdefghijklmnopqrst", "use Bearer [REDACTED]"},
		{"pem block", "before\n-----BEGIN RSA PRIVATE KEY-----\nabcdef1234567890\n-----END RSA PRIVATE KEY-----\nafter", "before\n[REDACTED]\nafter"},
		{"pem truncated", "log\n-----BEGIN RSA PRIVATE KEY-----\nabcdef1234567890", "log\n[REDACTED]"},
		{"env assign", "OPENAI_API_KEY=secret-value", "OPENAI_API_KEY=[REDACTED]"},
		{"env no double count", "OPENAI_API_KEY=sk-abcdefghijklmnopqrstuv", "OPENAI_API_KEY=[REDACTED]"},
		{"dollar password", "PASSWORD=$uper$ecret123", "PASSWORD=[REDACTED]"},
		{"quoted assign escaped", `DB_PASSWORD="val\"with\"quotes"`, `DB_PASSWORD="[REDACTED]"`},
		{"query param", "/?run=x&token=secret&k=v", "/?run=x&token=[REDACTED]&k=v"},
		{"yaml colon", "client_secret: secret-value", "client_secret: [REDACTED]"},
		{"colon escaped", `client_secret: "my \"escaped\" secret"`, `client_secret: "[REDACTED]"`},
		{"json multiline", "{\"api_key\"\n  :\n  \"multiline secret\"}", "{\"api_key\"\n  :\n  \"[REDACTED]\"}"},
		{"json escaped", `{"api_key": "my \"quoted\" secret"}`, `{"api_key": "[REDACTED]"}`},
		{"single quoted json", "{'api_key': 'my \\'quoted\\' secret'}", "{'api_key': '[REDACTED]'}"},
		{"auth bearer", "Authorization: Bearer abcdefghijklmnopqrst", "Authorization: [REDACTED]"},
		{"auth no space", "Authorization:Bearer abcdef123456", "Authorization:[REDACTED]"},
		{"proxy auth basic", "Proxy-Authorization:Basic dXNlcg==", "Proxy-Authorization:[REDACTED]"},
		{"auth quoted", `Authorization: "Bearer abcdef123456"`, `Authorization: "[REDACTED]"`},
		{"auth raw", "Authorization: rawcred123", "Authorization: [REDACTED]"},
		{"auth digest parameterized", `Authorization: Digest username="Mufasa", realm="test", response="6629fae49393a05397450978507c4ef1"`, "Authorization: [REDACTED]"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) { assertRedaction(t, tc.input, tc.want, 1) })
	}
}

func TestRedactSecretsNegativeShapesRemainUntouched(t *testing.T) {
	negatives := []string{
		"commit abc1234",
		"commit 0123456789abcdef0123456789abcdef01234567",
		"run 20261209-063039-0987",
		"#1 and #42",
		"src/auth/token.go:42",
		"/Users/dev/project/secret.go",
		"if token == expected",
		"Bearer short",
		"/?run=<RUN_ID>&token=<TOKEN>",
		"API_KEY=$MY_KEY",
		"API_KEY=${MY_KEY}",
		"Authorization: Bearer [REDACTED]",
		"Authorization:Bearer <TOKEN>",
		"Proxy-Authorization: Bearer ${MY_TOKEN}",
		`{"Authorization": "Bearer [REDACTED]"}`,
		"token: [REDACTED]",
		"OPENAI_MAX_TOKENS=4096",
		"LLM_TOKENS_LIMIT=8192",
		"token budget discussion",
	}
	for _, input := range negatives {
		t.Run(input, func(t *testing.T) { assertRedaction(t, input, input, 0) })
	}
}

func TestIsSecretEnvNameSegmented(t *testing.T) {
	for _, name := range []string{
		"OPENAI_API_KEY", "APIKEY", "apiKey", "x-api-key", "GITHUB_TOKEN", "accessToken",
		"AWS_SECRET_ACCESS_KEY", "DB_PASSWORD", "DB_PASSWD", "DB_PASS", "T3_ACP_MCP_AUTHORIZATION",
		"Proxy-Authorization", "GOOGLE_APPLICATION_CREDENTIALS", "SSH_PRIVATE_KEY",
		"AUTH_TOKEN", "SESSION_KEY", "client_secret", "clientSecret",
	} {
		if !IsSecretEnvName(name) {
			t.Errorf("IsSecretEnvName(%q) = false, want true", name)
		}
	}
	for _, name := range []string{
		"OPENAI_MAX_TOKENS", "ANTHROPIC_MAX_TOKENS", "LLM_TOKENS_LIMIT", "MAX_TOKENS",
		"TOKENIZER_MODEL", "BYPASS_CACHE", "SSH_AUTH_SOCK", "PATH", "HOME", "tokenize", "passage",
	} {
		if IsSecretEnvName(name) {
			t.Errorf("IsSecretEnvName(%q) = true, want false", name)
		}
	}
}

func TestAppendPostPersistsRedactedBodyAndRejectsOversizedBody(t *testing.T) {
	runDir, _ := newTestRun(t)
	body := strings.Join([]string{
		"token=secret-1",
		`Authorization: Digest username="u", response="secret-2"`,
		"OPENAI_MAX_TOKENS=4096",
	}, "\n")
	post, err := AppendPost(runDir, PostInput{From: "impl-1", To: []string{"coordinator"}, Tag: "result", Body: body})
	if err != nil {
		t.Fatal(err)
	}
	if post.Meta.Redacted != 2 || strings.Contains(post.Body, "secret-1") || strings.Contains(post.Body, "secret-2") {
		t.Fatalf("unexpected redacted post: %+v", post)
	}
	if !strings.Contains(post.Body, "OPENAI_MAX_TOKENS=4096") {
		t.Fatalf("benign env stripped: %q", post.Body)
	}
	data, err := os.ReadFile(filepath.Join(runDir, "board.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "secret-1") || strings.Contains(string(data), "secret-2") {
		t.Fatalf("secret leaked into board.jsonl")
	}
	var persisted Post
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &persisted); err != nil {
		t.Fatal(err)
	}
	if persisted.Body != post.Body || persisted.Meta.Redacted != 2 {
		t.Fatalf("persisted = %+v, want %+v", persisted, post)
	}

	// Zero-redaction post omits meta.redacted in JSON.
	plain, err := AppendPost(runDir, PostInput{From: "coordinator", To: []string{"all"}, Tag: "note", Body: "ordinary body"})
	if err != nil || plain.Meta.Redacted != 0 {
		t.Fatalf("plain post = %+v, err = %v", plain, err)
	}
	data, _ = os.ReadFile(filepath.Join(runDir, "board.jsonl"))
	lines = strings.Split(strings.TrimSpace(string(data)), "\n")
	if strings.Contains(lines[len(lines)-1], "redacted") {
		t.Fatalf("zero redacted count emitted: %s", lines[len(lines)-1])
	}

	// Oversized body is rejected before scanning or persisting.
	huge := strings.Repeat("a", MaxRecordBytes+1)
	if _, err := AppendPost(runDir, PostInput{From: "coordinator", To: []string{"all"}, Tag: "note", Body: huge}); err == nil {
		t.Fatal("oversized body was accepted")
	}
}
