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

func redactStringReplacements(re *regexp.Regexp, s string, replacement string, count *int) string {
	return re.ReplaceAllStringFunc(s, func(match string) string {
		*count++
		return replacement
	})
}

func rewriteRegexMatches(s string, re *regexp.Regexp, fn func(groups []int, match string, end int) (string, bool)) (string, int) {
	matches := re.FindAllStringSubmatchIndex(s, -1)
	if len(matches) == 0 {
		return s, 0
	}
	var b strings.Builder
	count := 0
	last := 0
	for _, groups := range matches {
		match := s[groups[0]:groups[1]]
		repl, changed := fn(groups, match, groups[1])
		if !changed {
			continue
		}
		b.WriteString(s[last:groups[0]])
		b.WriteString(repl)
		last = groups[1]
		count++
	}
	if count == 0 {
		return s, 0
	}
	b.WriteString(s[last:])
	return b.String(), count
}

func groupText(s string, groups []int, ix int) string {
	if ix*2+1 >= len(groups) || groups[ix*2] < 0 {
		return ""
	}
	return s[groups[ix*2]:groups[ix*2+1]]
}

func replaceGroupInMatch(match string, groups []int, ix int, replacement string) string {
	start := groups[ix*2] - groups[0]
	end := groups[ix*2+1] - groups[0]
	return match[:start] + replacement + match[end:]
}

var pemPrivateKeyBlockRe = regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?-----END [A-Z0-9 ]*PRIVATE KEY-----`)
var pemPrivateKeyTruncatedRe = regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----(?:\r?\n[A-Za-z0-9+/=\r\n]{16,})?`)
var jsonSecretValueRe = regexp.MustCompile(`"([A-Za-z_][A-Za-z0-9_.-]*)"([ \t\r\n]*:[ \t\r\n]*)(?:"((?:[^"\\\r\n]|\\.)+)"|'((?:[^'\\\r\n]|\\.)+)')`)
var singleQuotedJSONSecretValueRe = regexp.MustCompile(`'([A-Za-z_][A-Za-z0-9_.-]*)'([ \t\r\n]*:[ \t\r\n]*)(?:"((?:[^"\\\r\n]|\\.)+)"|'((?:[^'\\\r\n]|\\.)+)')`)
var equalsSecretValueRe = regexp.MustCompile(`(^|[^A-Za-z0-9_.-])([A-Za-z_][A-Za-z0-9_.-]*)([ \t]*=[ \t]*)(?:"((?:[^"\\\r\n]|\\.)*)"|'((?:[^'\\\r\n]|\\.)*)'|([^\s"'&,;)}\]>]+))`)
var authorizationSchemeRe = regexp.MustCompile(`(?i)(^|[^A-Za-z0-9_./\\-])((?:proxy-)?authorization)(:[ \t]*)(?:"((?:[^"\\\r\n]|\\.)*)"|'((?:[^'\\\r\n]|\\.)*)'|((?:Bearer|Basic|Token|Digest|ApiKey)[ \t]+[^\s"'&,;)}\]>]+|[^\s"'&,;)}\]>]+))`)
var colonSecretValueRe = regexp.MustCompile(`(^|[^A-Za-z0-9_./\\-])([A-Za-z_][A-Za-z0-9_.-]*)(:[ \t]+)(?:"((?:[^"\\\r\n]|\\.)*)"|'((?:[^'\\\r\n]|\\.)*)'|((?:Bearer|Basic|Token|Digest|ApiKey)[ \t]+[^\s"'&,;)}\]>]+|[^\s"'&,;)}\]>]+))`)

var knownTokenRes = []*regexp.Regexp{
	regexp.MustCompile(`(^|[^A-Za-z0-9_-])(sk-[A-Za-z0-9_-]{20,})`),
	regexp.MustCompile(`(^|[^A-Za-z0-9_])(gh[pousr]_[A-Za-z0-9_]{16,})`),
	regexp.MustCompile(`(^|[^A-Za-z0-9_])(github_pat_[A-Za-z0-9_]{16,})`),
	regexp.MustCompile(`(^|[^A-Za-z0-9_-])(xox[abprs]-[A-Za-z0-9-]{10,})`),
	regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`),
	regexp.MustCompile(`(^|[^A-Za-z0-9_-])(AIza[0-9A-Za-z_-]{35})`),
	regexp.MustCompile(`(?i)\b(Bearer[ \t]+)[A-Za-z0-9._~+/=-]{20,}`),
}

func unquotedPlaceholderContinuation(s string, end int, val string) bool {
	if end >= len(s) {
		return false
	}
	if strings.HasPrefix(val, "<") && s[end] == '>' {
		return true
	}
	if val == "[REDACTED" && s[end] == ']' {
		return true
	}
	if strings.HasPrefix(val, "${") && s[end] == '}' && shellVarRefRe.MatchString(val+"}") {
		return true
	}
	return false
}

func schemeCredential(val string) string {
	for _, scheme := range []string{"Bearer", "Basic", "Token", "Digest", "ApiKey"} {
		if len(val) > len(scheme) && strings.EqualFold(val[:len(scheme)], scheme) && (val[len(scheme)] == ' ' || val[len(scheme)] == '\t') {
			return strings.TrimLeft(val[len(scheme):], " \t")
		}
	}
	return ""
}

// RedactSecrets replaces common credential values and token shapes with
// [REDACTED], returning the rewritten text and number of redactions.
func RedactSecrets(s string) (string, int) {
	count := 0
	s = redactStringReplacements(pemPrivateKeyBlockRe, s, "[REDACTED]", &count)
	s = redactStringReplacements(pemPrivateKeyTruncatedRe, s, "[REDACTED]", &count)

	var n int
	jsonValue := func(groups []int, match string, end int) (string, bool) {
		name := groupText(s, groups, 1)
		val := groupText(s, groups, 3)
		ix := 3
		if groups[3*2] < 0 {
			val = groupText(s, groups, 4)
			ix = 4
		}
		if !IsSecretEnvName(name) || isRedactionSafePlaceholder(val) {
			return match, false
		}
		if cred := schemeCredential(val); cred != "" && isRedactionSafePlaceholder(cred) {
			return match, false
		}
		return replaceGroupInMatch(match, groups, ix, "[REDACTED]"), true
	}
	s, n = rewriteRegexMatches(s, jsonSecretValueRe, jsonValue)
	count += n
	s, n = rewriteRegexMatches(s, singleQuotedJSONSecretValueRe, jsonValue)
	count += n

	s, n = rewriteRegexMatches(s, equalsSecretValueRe, func(groups []int, match string, end int) (string, bool) {
		base := s
		name := groupText(base, groups, 2)
		val := groupText(base, groups, 4)
		if groups[4*2] < 0 {
			val = groupText(base, groups, 5)
		}
		unquoted := groupText(base, groups, 6)
		if unquoted != "" {
			val = unquoted
			if strings.HasPrefix(val, "=") || unquotedPlaceholderContinuation(base, end, val) {
				return match, false
			}
		}
		if !IsSecretEnvName(name) || isRedactionSafePlaceholder(val) {
			return match, false
		}
		if cred := schemeCredential(val); cred != "" && isRedactionSafePlaceholder(cred) {
			return match, false
		}
		ix := 4
		if groups[4*2] < 0 {
			ix = 5
		}
		if groups[4*2] < 0 && groups[5*2] < 0 {
			ix = 6
		}
		return replaceGroupInMatch(match, groups, ix, "[REDACTED]"), true
	})
	count += n

	s, n = rewriteRegexMatches(s, authorizationSchemeRe, func(groups []int, match string, end int) (string, bool) {
		val := groupText(s, groups, 4)
		ix := 4
		if groups[4*2] < 0 {
			val = groupText(s, groups, 5)
			ix = 5
		}
		unquoted := ""
		if groups[4*2] < 0 && groups[5*2] < 0 {
			unquoted = groupText(s, groups, 6)
			val = unquoted
			ix = 6
		}
		if isRedactionSafePlaceholder(val) {
			return match, false
		}
		if unquoted != "" && unquotedPlaceholderContinuation(s, end, val) {
			return match, false
		}
		if cred := schemeCredential(val); cred != "" && (isRedactionSafePlaceholder(cred) || unquotedPlaceholderContinuation(s, end, cred)) {
			return match, false
		}
		return replaceGroupInMatch(match, groups, ix, "[REDACTED]"), true
	})
	count += n

	s, n = rewriteRegexMatches(s, colonSecretValueRe, func(groups []int, match string, end int) (string, bool) {
		name := groupText(s, groups, 2)
		val := groupText(s, groups, 4)
		ix := 4
		if groups[4*2] < 0 {
			val = groupText(s, groups, 5)
			ix = 5
		}
		if groups[4*2] < 0 && groups[5*2] < 0 {
			val = groupText(s, groups, 6)
			ix = 6
			if unquotedPlaceholderContinuation(s, end, val) {
				return match, false
			}
			if cred := schemeCredential(val); cred != "" && (isRedactionSafePlaceholder(cred) || unquotedPlaceholderContinuation(s, end, cred)) {
				return match, false
			}
		}
		if !IsSecretEnvName(name) || isRedactionSafePlaceholder(val) {
			return match, false
		}
		if cred := schemeCredential(val); cred != "" && isRedactionSafePlaceholder(cred) {
			return match, false
		}
		return replaceGroupInMatch(match, groups, ix, "[REDACTED]"), true
	})
	count += n

	for _, re := range knownTokenRes {
		n := 0
		s = re.ReplaceAllStringFunc(s, func(match string) string {
			parts := re.FindStringSubmatch(match)
			n++
			if len(parts) >= 3 {
				return parts[1] + "[REDACTED]"
			}
			if len(parts) == 2 && parts[1] != "" && strings.HasPrefix(match, parts[1]) {
				return parts[1] + "[REDACTED]"
			}
			return "[REDACTED]"
		})
		count += n
	}
	return s, count
}
