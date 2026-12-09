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

func TestRedactSecretsKnownTokenShapes(t *testing.T) {
	cases := []struct {
		name  string
		input string
		want  string
	}{
		{"sk", "use sk-abcdefghijklmnopqrstuv", "use [REDACTED]"},
		{"ghp", "ghp_abcdefghijklmnop", "[REDACTED]"},
		{"gho", "gho_abcdefghijklmnop", "[REDACTED]"},
		{"ghu", "ghu_abcdefghijklmnop", "[REDACTED]"},
		{"ghs", "ghs_abcdefghijklmnop", "[REDACTED]"},
		{"ghr", "ghr_abcdefghijklmnop", "[REDACTED]"},
		{"github pat", "github_pat_abcdefghijklmnop", "[REDACTED]"},
		{"xoxb", "xoxb-1234567890abcd", "[REDACTED]"},
		{"xoxp", "xoxp-1234567890abcd", "[REDACTED]"},
		{"aws", "key AKIAABCDEFGHIJKLMNOP end", "key [REDACTED] end"},
		{"google", "AIzaabcdefghijklmnopqrstuvwxyzabcdefghi", "[REDACTED]"},
		{"bearer", "Authorization: Bearer abcdefghijklmnopqrst", "Authorization: [REDACTED]"},
		{"bare bearer", "use Bearer abcdefghijklmnopqrst", "use Bearer [REDACTED]"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) { assertRedaction(t, tc.input, tc.want, 1) })
	}
}

func TestRedactSecretsPEMBlocks(t *testing.T) {
	for _, kind := range []string{"RSA", "OPENSSH", "EC", ""} {
		name := strings.TrimSpace(kind + " PRIVATE KEY")
		input := "before\n-----BEGIN " + name + "-----\nabcdef1234567890\n-----END " + name + "-----\nafter"
		want := "before\n[REDACTED]\nafter"
		assertRedaction(t, input, want, 1)
	}
	truncated := "log\n-----BEGIN RSA PRIVATE KEY-----\nabcdef1234567890"
	assertRedaction(t, truncated, "log\n[REDACTED]", 1)
}

func TestRedactSecretsKeyValueForms(t *testing.T) {
	assertRedaction(t, "OPENAI_API_KEY=secret-value", "OPENAI_API_KEY=[REDACTED]", 1)
	assertRedaction(t, "TOKEN='secret-value'", "TOKEN='[REDACTED]'", 1)
	assertRedaction(t, `TOKEN="secret-value"`, `TOKEN="[REDACTED]"`, 1)
	assertRedaction(t, "/?run=x&token=secret&k=v", "/?run=x&token=[REDACTED]&k=v", 1)
	assertRedaction(t, "client_secret: secret-value", "client_secret: [REDACTED]", 1)
	assertRedaction(t, "Authorization: Basic dXNlcjpwYXNz", "Authorization: [REDACTED]", 1)
	assertRedaction(t, "Authorization: Bearer abcdefghijklmnopqrst", "Authorization: [REDACTED]", 1)
	assertRedaction(t, `{"client_secret": "secret-value"}`, `{"client_secret": "[REDACTED]"}`, 1)
}

func TestRedactSecretsDoesNotDoubleCountSecretShapedValue(t *testing.T) {
	input := "OPENAI_API_KEY=sk-abcdefghijklmnopqrstuv"
	assertRedaction(t, input, "OPENAI_API_KEY=[REDACTED]", 1)
}

func TestRedactSecretsDollarPrefixedSecretValue(t *testing.T) {
	assertRedaction(t, "PASSWORD=$uper$ecret123", "PASSWORD=[REDACTED]", 1)
}

func TestRedactSecretsNegativeShapesRemainUntouched(t *testing.T) {
	negatives := []string{
		"commit abc1234",
		"commit 0123456789abcdef0123456789abcdef01234567",
		"run 20261209-063039-0987",
		"task-20261209-063039-0987",
		"#1 and #42",
		"src/auth/token.go:42",
		"/Users/dev/project/secret.go",
		"if token == expected",
		"Bearer short",
		"/?run=<RUN_ID>&token=<TOKEN>",
		"API_KEY=$MY_KEY",
		"API_KEY=${MY_KEY}",
		"Authorization: Bearer [REDACTED]",
		"Authorization: Bearer <TOKEN>",
		"Authorization: Bearer $MY_TOKEN",
		"Authorization: Bearer ${MY_TOKEN}",
		"token: [REDACTED]",
	}
	for _, input := range negatives {
		t.Run(input, func(t *testing.T) { assertRedaction(t, input, input, 0) })
	}
}

func TestAppendPostPersistsRedactedBodyAndMetaCount(t *testing.T) {
	t.Setenv("SWARM_HOME", t.TempDir())
	runDir, _, err := InitRun(InitOptions{ProjectDir: t.TempDir(), Title: "redaction", Runtime: "standalone", T3Mode: "wave"})
	if err != nil {
		t.Fatal(err)
	}
	input := "token=secret\nAuthorization: Bearer abcdefghijklmnopqrst"
	post, err := AppendPost(runDir, PostInput{From: "coordinator", To: []string{"all"}, Tag: "note", Body: input})
	if err != nil {
		t.Fatal(err)
	}
	if post.Meta.Redacted != 2 {
		t.Fatalf("meta.redacted = %d, want 2", post.Meta.Redacted)
	}
	if strings.Contains(post.Body, "secret") || strings.Contains(post.Body, "abcdefghijklmnop") || strings.Count(post.Body, "[REDACTED]") != 2 {
		t.Fatalf("returned post body not redacted exactly twice: %q", post.Body)
	}
	data, err := os.ReadFile(filepath.Join(runDir, "board.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var persisted Post
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &persisted); err != nil {
		t.Fatal(err)
	}
	if persisted.Body != post.Body || persisted.Meta.Redacted != 2 {
		t.Fatalf("persisted post = %+v, want body/meta %+v", persisted, post)
	}
	if strings.Contains(string(data), "token=secret") || strings.Contains(string(data), "Bearer abcdefghijklmnopqrst") {
		t.Fatalf("secret leaked into board.jsonl: %s", data)
	}
}

func TestAppendPostOmitsZeroRedactedMeta(t *testing.T) {
	t.Setenv("SWARM_HOME", t.TempDir())
	runDir, _, err := InitRun(InitOptions{ProjectDir: t.TempDir(), Title: "redaction zero", Runtime: "standalone", T3Mode: "wave"})
	if err != nil {
		t.Fatal(err)
	}
	post, err := AppendPost(runDir, PostInput{From: "coordinator", To: []string{"all"}, Tag: "note", Body: "ordinary body"})
	if err != nil {
		t.Fatal(err)
	}
	if post.Meta.Redacted != 0 || post.Body != "ordinary body" {
		t.Fatalf("post = %+v", post)
	}
	data, err := os.ReadFile(filepath.Join(runDir, "board.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "redacted") {
		t.Fatalf("zero redacted count emitted in JSON: %s", data)
	}
}

func TestIsSecretEnvNameSegmented(t *testing.T) {
	positive := []string{
		"OPENAI_API_KEY", "APIKEY", "apiKey", "x-api-key", "GITHUB_TOKEN", "accessToken",
		"AWS_SECRET_ACCESS_KEY", "DB_PASSWORD", "DB_PASSWD", "DB_PASS", "T3_ACP_MCP_AUTHORIZATION",
		"Proxy-Authorization", "GOOGLE_APPLICATION_CREDENTIALS", "SSH_PRIVATE_KEY", "AWS_ACCESS_KEY_ID",
		"AUTH_TOKEN", "SESSION_KEY", "client_secret", "clientSecret",
	}
	for _, name := range positive {
		if !IsSecretEnvName(name) {
			t.Errorf("IsSecretEnvName(%q) = false, want true", name)
		}
	}
	negative := []string{
		"OPENAI_MAX_TOKENS", "ANTHROPIC_MAX_TOKENS", "LLM_TOKENS_LIMIT", "MAX_TOKENS",
		"TOKENIZER_MODEL", "BYPASS_CACHE", "SSH_AUTH_SOCK", "PATH", "HOME", "tokenize", "passage",
	}
	for _, name := range negative {
		if IsSecretEnvName(name) {
			t.Errorf("IsSecretEnvName(%q) = true, want false", name)
		}
	}
}

func TestRedactSecretsMultilineJSONAndEscapedQuotes(t *testing.T) {
	assertRedaction(t, "{\"api_key\"\n  :\n  \"multiline secret\"}", "{\"api_key\"\n  :\n  \"[REDACTED]\"}", 1)
	assertRedaction(t, `{"api_key": "my \"quoted\" secret"}`, `{"api_key": "[REDACTED]"}`, 1)
	assertRedaction(t, "{'api_key': 'my \\'quoted\\' secret'}", "{'api_key': '[REDACTED]'}", 1)
	assertRedaction(t, `DB_PASSWORD="val\"with\"quotes"`, `DB_PASSWORD="[REDACTED]"`, 1)
	assertRedaction(t, `DB_PASSWORD='val\'with\'quotes'`, `DB_PASSWORD='[REDACTED]'`, 1)
}

func TestRedactSecretsAuthorizationVariants(t *testing.T) {
	assertRedaction(t, "Authorization: Bearer abcdef123456", "Authorization: [REDACTED]", 1)
	assertRedaction(t, "Authorization:Bearer abcdef123456", "Authorization:[REDACTED]", 1)
	assertRedaction(t, "Proxy-Authorization: Basic dXNlcg==", "Proxy-Authorization: [REDACTED]", 1)
	assertRedaction(t, "authorization: token abcdef123456", "authorization: [REDACTED]", 1)
	assertRedaction(t, `Authorization: "Bearer abcdef123456"`, `Authorization: "[REDACTED]"`, 1)
	assertRedaction(t, "Authorization: rawcred123", "Authorization: [REDACTED]", 1)
	assertRedaction(t, "Proxy-Authorization:Basic dXNlcg==", "Proxy-Authorization:[REDACTED]", 1)
	assertRedaction(t, "Proxy-Authorization:Token tok12345", "Proxy-Authorization:[REDACTED]", 1)
	assertRedaction(t, "Authorization:Token tok12345", "Authorization:[REDACTED]", 1)
}

func TestRedactSecretsColonEscapedQuotes(t *testing.T) {
	assertRedaction(t, `client_secret: "my \"escaped\" secret"`, `client_secret: "[REDACTED]"`, 1)
	assertRedaction(t, `client_secret: 'my \'escaped\' secret'`, `client_secret: '[REDACTED]'`, 1)
}

func TestRedactSecretsAuthorizationPlaceholdersUntouched(t *testing.T) {
	untouched := []string{
		"Authorization: Bearer [REDACTED]",
		"Authorization:Bearer <TOKEN>",
		"Proxy-Authorization: Bearer ${MY_TOKEN}",
		"Authorization: [REDACTED]",
		`{"Authorization": "Bearer [REDACTED]"}`,
		"src/auth/token.go:42",
		"OPENAI_MAX_TOKENS=4096",
		"LLM_TOKENS_LIMIT=8192",
		"token budget",
		"password reset",
	}
	for _, input := range untouched {
		assertRedaction(t, input, input, 0)
	}
}

func TestAppendPostPersistsNewSecretShapes(t *testing.T) {
	runDir, _ := newTestRun(t)
	body := strings.Join([]string{
		"{\"client_secret\"\n  :\n  \"multiline \\\"quoted\\\" secret-1\"}",
		"{'api_key': 'single \\'escaped\\' secret-2'}",
		`DB_PASSWORD="escaped \"quoted\" secret-3"`,
		"Proxy-Authorization:Basic proxycredsecret4",
		"Authorization:Token toksecret5",
		"OPENAI_MAX_TOKENS=4096",
		"token budget discussion",
	}, "\n")
	post, err := AppendPost(runDir, PostInput{From: "impl-1", To: []string{"coordinator"}, Tag: "result", Body: body})
	if err != nil {
		t.Fatal(err)
	}
	secrets := []string{"secret-1", "secret-2", "secret-3", "proxycredsecret4", "toksecret5"}
	// returned body redacted
	for _, leaked := range secrets {
		if strings.Contains(post.Body, leaked) {
			t.Fatalf("returned body leaked %q:\n%s", leaked, post.Body)
		}
	}
	// benign strings survive
	if !strings.Contains(post.Body, "OPENAI_MAX_TOKENS=4096") || !strings.Contains(post.Body, "token budget") {
		t.Fatalf("benign content was redacted:\n%s", post.Body)
	}
	if post.Meta.Redacted != 5 {
		t.Fatalf("redacted count = %d, want 5; body:\n%s", post.Meta.Redacted, post.Body)
	}
	// persisted raw jsonl matches and unmarshals to the same redacted body
	data, err := os.ReadFile(filepath.Join(runDir, "board.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	for _, leaked := range secrets {
		if strings.Contains(string(data), leaked) {
			t.Fatalf("persisted board leaked %q", leaked)
		}
	}
	var persisted Post
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(data))), &persisted); err != nil {
		t.Fatal(err)
	}
	if persisted.Body != post.Body {
		t.Fatalf("persisted body != returned body:\n%s\nvs\n%s", persisted.Body, post.Body)
	}
	if persisted.Meta.Redacted != post.Meta.Redacted {
		t.Fatalf("persisted redacted = %d, want %d", persisted.Meta.Redacted, post.Meta.Redacted)
	}
}
