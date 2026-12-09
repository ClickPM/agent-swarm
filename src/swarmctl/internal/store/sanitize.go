package store

import "strings"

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
