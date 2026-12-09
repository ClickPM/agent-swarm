package server

import (
	"path/filepath"
	"strings"
)

// splitCmdlineTokens splits command-line whitespace while honoring single and
// double quotes. It intentionally performs no shell expansion or unescaping.
func splitCmdlineTokens(s string) []string {
	out := []string{}
	var cur strings.Builder
	var quote rune
	flush := func() {
		if cur.Len() > 0 {
			out = append(out, cur.String())
			cur.Reset()
		}
	}
	for _, r := range s {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
		case r == '\'' || r == '"':
			quote = r
		case r == ' ' || r == '\t' || r == '\r' || r == '\n':
			flush()
		default:
			cur.WriteRune(r)
		}
	}
	flush()
	return out
}

func matchSwarmctlServeTokens(tokens []string, runID string) bool {
	if len(tokens) < 2 || runID == "" {
		return false
	}
	exe := strings.ToLower(filepath.Base(strings.ReplaceAll(tokens[0], "\\", "/")))
	if !strings.Contains(exe, "swarmctl") {
		return false
	}
	if tokens[1] != "serve" {
		return false
	}
	runMatches := false
	for i := 2; i < len(tokens); i++ {
		tok := tokens[i]
		if tok == "--run" {
			if i+1 >= len(tokens) || tokens[i+1] != runID {
				return false
			}
			runMatches = true
			i++
			continue
		}
		if strings.HasPrefix(tok, "--run=") {
			if strings.TrimPrefix(tok, "--run=") != runID {
				return false
			}
			runMatches = true
		}
	}
	return runMatches
}
