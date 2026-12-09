package store

import (
	"regexp"
	"strings"
)

// SanitizeTerminal removes terminal control sequences and control characters
// while preserving valid printable Unicode text.
func SanitizeTerminal(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	rs := []rune(s)
	for i := 0; i < len(rs); i++ {
		r := rs[i]
		// CSI / OSC / DCS / SOS / PM / APC, including 8-bit C1 forms.
		if r == 0x1b || (r >= 0x90 && r <= 0x9f) {
			if r == 0x1b {
				if i+1 >= len(rs) {
					continue
				}
				n := rs[i+1]
				if n == '[' {
					i += 2
					for i < len(rs) {
						if rs[i] >= 0x40 && rs[i] <= 0x7e {
							break
						}
						i++
					}
					continue
				}
				if n == ']' || n == 'P' || n == 'X' || n == '^' || n == '_' {
					term := byte(0)
					if n == ']' {
						term = 'B' // BEL or ST
					}
					i += 2
					for i < len(rs) {
						if term == 'B' && rs[i] == '\a' {
							break
						}
						if rs[i] == 0x9c {
							break
						}
						if rs[i] == 0x1b && i+1 < len(rs) && rs[i+1] == '\\' {
							i++
							break
						}
						i++
					}
					continue
				}
				// Other two-byte ESC sequence or stray ESC.
				if n >= 0x20 && n <= 0x7e {
					i++
				}
				continue
			}
			// 8-bit CSI.
			if r == 0x9b {
				for i+1 < len(rs) {
					i++
					if rs[i] >= 0x40 && rs[i] <= 0x7e {
						break
					}
				}
				continue
			}
			// 8-bit OSC/DCS/SOS/PM/APC through ST (or end).
			if r == 0x9d || r == 0x90 || r == 0x98 || r == 0x9e || r == 0x9f {
				for i+1 < len(rs) {
					i++
					if rs[i] == 0x9c {
						break
					}
					if rs[i] == 0x1b && i+1 < len(rs) && rs[i+1] == '\\' {
						i++
						break
					}
					if r == 0x9d && rs[i] == '\a' {
						break
					}
				}
				continue
			}
			continue
		}
		if r == '\r' {
			if i+1 < len(rs) && rs[i+1] == '\n' {
				continue // \r is dropped; following \n is emitted next iteration
			}
			continue
		}
		if r == '\t' {
			b.WriteRune(' ')
			continue
		}
		if r < 0x20 && r != '\n' {
			continue
		}
		if r == 0x7f || (r >= 0x80 && r <= 0x9f) {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// SanitizeTerminalInline sanitizes terminal output and folds whitespace so the
// result is strictly one line.
func SanitizeTerminalInline(s string) string {
	s = SanitizeTerminal(s)
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\t", " ")
	return s
}

var shellVarRefRe = regexp.MustCompile(`^\$(?:[A-Za-z_][A-Za-z0-9_]*|\{[A-Za-z_][A-Za-z0-9_:-]*\})$`)

// splitEnvNameSegments splits a name into lowercase segments on '_', '-', '.'
// and camelCase boundaries.
func splitEnvNameSegments(name string) []string {
	segs := []string{}
	var cur []rune
	flush := func() {
		if len(cur) > 0 {
			segs = append(segs, strings.ToLower(string(cur)))
			cur = cur[:0]
		}
	}
	rs := []rune(name)
	for i, r := range rs {
		if r == '_' || r == '-' || r == '.' {
			flush()
			continue
		}
		if r >= 'A' && r <= 'Z' && len(cur) > 0 {
			prev := cur[len(cur)-1]
			prevLower := (prev >= 'a' && prev <= 'z') || (prev >= '0' && prev <= '9')
			// acronym followed by uppercase+lowercase: split before the last
			// uppercase starting the new word (e.g. APIKey -> API, Key)
			acronymBoundary := i+1 < len(rs) && rs[i+1] >= 'a' && rs[i+1] <= 'z' && !prevLower && prev >= 'A' && prev <= 'Z'
			if prevLower {
				flush()
			} else if acronymBoundary {
				flush()
			}
		}
		cur = append(cur, r)
	}
	flush()
	return segs
}

var secretSingleSegments = map[string]bool{
	"secret": true, "token": true, "password": true, "passwd": true, "pass": true,
	"credential": true, "credentials": true, "authorization": true,
	"apikey": true, "privatekey": true, "accesskey": true, "authtoken": true, "sessionkey": true,
}

var secretSegmentPairs = map[[2]string]bool{
	{"api", "key"}: true, {"private", "key"}: true, {"access", "key"}: true,
	{"auth", "token"}: true, {"session", "key"}: true,
}

// IsSecretEnvName reports whether a variable or field name is secret-shaped
// using segment-based matching so benign names like OPENAI_MAX_TOKENS,
// LLM_TOKENS_LIMIT or SSH_AUTH_SOCK are not scrubbed.
func IsSecretEnvName(name string) bool {
	segs := splitEnvNameSegments(name)
	for _, seg := range segs {
		if secretSingleSegments[seg] {
			return true
		}
	}
	for i := 0; i+1 < len(segs); i++ {
		if secretSegmentPairs[[2]string{segs[i], segs[i+1]}] {
			return true
		}
	}
	return false
}

func isRedactionSafePlaceholder(val string) bool {
	if val == "" || val == "[REDACTED]" {
		return true
	}
	if len(val) > 2 && strings.HasPrefix(val, "<") && strings.HasSuffix(val, ">") {
		return true
	}
	if shellVarRefRe.MatchString(val) {
		return true
	}
	switch strings.ToLower(val) {
	case "true", "false", "null", "nil":
		return true
	}
	return false
}

func isUnquotedSafeContinuation(s string, end int, val string) bool {
	if end >= len(s) {
		return false
	}
	return (strings.HasPrefix(val, "<") && s[end] == '>') ||
		(val == "[REDACTED" && s[end] == ']') ||
		(strings.HasPrefix(val, "${") && s[end] == '}' && shellVarRefRe.MatchString(val+"}"))
}

func stripAuthScheme(val string) string {
	for _, scheme := range []string{"Bearer", "Basic", "Token", "Digest", "ApiKey"} {
		if len(val) > len(scheme) && strings.EqualFold(val[:len(scheme)], scheme) && (val[len(scheme)] == ' ' || val[len(scheme)] == '\t') {
			return strings.TrimLeft(val[len(scheme):], " \t")
		}
	}
	return ""
}

func isSafeCredentialValue(s string, end int, val string, unquoted bool) bool {
	check := func(v string) bool {
		return isRedactionSafePlaceholder(v) || (unquoted && isUnquotedSafeContinuation(s, end, v))
	}
	if check(val) {
		return true
	}
	if cred := stripAuthScheme(val); cred != "" && check(cred) {
		return true
	}
	return false
}

func rewriteMatches(s string, re *regexp.Regexp, fn func(groups []int, match string) (string, bool)) (string, int) {
	matches := re.FindAllStringSubmatchIndex(s, -1)
	if len(matches) == 0 {
		return s, 0
	}
	var b strings.Builder
	count, last := 0, 0
	for _, g := range matches {
		repl, changed := fn(g, s[g[0]:g[1]])
		if !changed {
			continue
		}
		b.WriteString(s[last:g[0]])
		b.WriteString(repl)
		last = g[1]
		count++
	}
	if count == 0 {
		return s, 0
	}
	b.WriteString(s[last:])
	return b.String(), count
}

func firstMatchedGroup(s string, g []int, indices ...int) (int, string) {
	for _, ix := range indices {
		if ix*2+1 < len(g) && g[ix*2] >= 0 {
			return ix, s[g[ix*2]:g[ix*2+1]]
		}
	}
	return -1, ""
}

func replaceGroup(match string, g []int, ix int, repl string) string {
	return match[:g[ix*2]-g[0]] + repl + match[g[ix*2+1]-g[0]:]
}

var (
	pemPrivateKeyRe = regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----(?:.*?-----END [A-Z0-9 ]*PRIVATE KEY-----|(?:\r?\n[A-Za-z0-9+/=\r\n]{16,})?)`)
	authHeaderRe    = regexp.MustCompile(`(?i)(^|[^A-Za-z0-9_./\\"'-])((?:proxy-)?authorization:[ \t]*)([^\r\n]+)`)
	quotedKVRe      = regexp.MustCompile(`["']([A-Za-z_][A-Za-z0-9_.-]*)["'][ \t\r\n]*:[ \t\r\n]*(?:"((?:[^"\\\r\n]|\\.)+)"|'((?:[^'\\\r\n]|\\.)+)')`)
	assignKVRe      = regexp.MustCompile(`(^|[^A-Za-z0-9_./\\-])([A-Za-z_][A-Za-z0-9_.-]*)(?:[ \t]*=[ \t]*|:[ \t]+)(?:"((?:[^"\\\r\n]|\\.)*)"|'((?:[^'\\\r\n]|\\.)*)'|((?:(?:Bearer|Basic|Token|Digest|ApiKey)[ \t]+)?[^\s"'&,;)}\]>]+))`)
	knownTokenRes   = []*regexp.Regexp{
		regexp.MustCompile(`(^|[^A-Za-z0-9_-])(sk-[A-Za-z0-9_-]{20,})`),
		regexp.MustCompile(`(^|[^A-Za-z0-9_])(gh[pousr]_[A-Za-z0-9_]{16,})`),
		regexp.MustCompile(`(^|[^A-Za-z0-9_])(github_pat_[A-Za-z0-9_]{16,})`),
		regexp.MustCompile(`(^|[^A-Za-z0-9_-])(xox[abprs]-[A-Za-z0-9-]{10,})`),
		regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`),
		regexp.MustCompile(`(^|[^A-Za-z0-9_-])(AIza[0-9A-Za-z_-]{35})`),
		regexp.MustCompile(`(?i)\b(Bearer[ \t]+)[A-Za-z0-9._~+/=-]{20,}`),
	}
)

// RedactSecrets replaces common credential values and high-signal token shapes
// with [REDACTED] (best-effort hygiene before persisting board posts).
func RedactSecrets(s string) (string, int) {
	count := 0
	s = pemPrivateKeyRe.ReplaceAllStringFunc(s, func(string) string {
		count++
		return "[REDACTED]"
	})

	var n int
	// Authorization / Proxy-Authorization headers: redact entire rest-of-line
	// value (covers Bearer, Basic, Token, parameterized Digest, raw creds).
	s, n = rewriteMatches(s, authHeaderRe, func(g []int, match string) (string, bool) {
		val := strings.TrimSpace(s[g[6]:g[7]])
		quoted := len(val) >= 2 && ((val[0] == '"' && val[len(val)-1] == '"') || (val[0] == '\'' && val[len(val)-1] == '\''))
		inner := val
		if quoted {
			inner = val[1 : len(val)-1]
		}
		if isSafeCredentialValue(s, g[7], inner, !quoted) {
			return match, false
		}
		repl := "[REDACTED]"
		if quoted {
			repl = string(val[0]) + "[REDACTED]" + string(val[len(val)-1])
		}
		return replaceGroup(match, g, 3, repl), true
	})
	count += n

	// Quoted JSON / dict key-value pairs ("api_key": "...", 'api_key': '...').
	s, n = rewriteMatches(s, quotedKVRe, func(g []int, match string) (string, bool) {
		name := s[g[2]:g[3]]
		ix, val := firstMatchedGroup(s, g, 2, 3)
		if !IsSecretEnvName(name) || isSafeCredentialValue(s, g[1], val, false) {
			return match, false
		}
		return replaceGroup(match, g, ix, "[REDACTED]"), true
	})
	count += n

	// Key=value and key: value assignments.
	s, n = rewriteMatches(s, assignKVRe, func(g []int, match string) (string, bool) {
		name := s[g[4]:g[5]]
		ix, val := firstMatchedGroup(s, g, 3, 4, 5)
		unquoted := ix == 5
		if (unquoted && strings.HasPrefix(val, "=")) || !IsSecretEnvName(name) || isSafeCredentialValue(s, g[1], val, unquoted) {
			return match, false
		}
		return replaceGroup(match, g, ix, "[REDACTED]"), true
	})
	count += n

	for _, re := range knownTokenRes {
		s = re.ReplaceAllStringFunc(s, func(match string) string {
			parts := re.FindStringSubmatch(match)
			count++
			if len(parts) >= 3 || (len(parts) == 2 && parts[1] != "" && strings.HasPrefix(match, parts[1])) {
				return parts[1] + "[REDACTED]"
			}
			return "[REDACTED]"
		})
	}
	return s, count
}
