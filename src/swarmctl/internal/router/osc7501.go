package router

import (
	"encoding/base64"
	"fmt"
	"os"
	"strings"
)

// stripControl removes control characters from s.
func stripControl(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 32 || r == 127 || (r >= 0x80 && r <= 0x9F) {
			return -1
		}
		return r
	}, s)
}

func b64(s string) string {
	return base64.StdEncoding.EncodeToString([]byte(stripControl(s)))
}

// EmitOSC7501 writes an OSC 7501 status sequence to w.
// Format: ESC ] 7501 ; state=<state>:app=swarm:title=<b64>[:msg=<b64>] ESC \
func EmitOSC7501(f *os.File, state, id, msg string) {
	seq := fmt.Sprintf("\x1b]7501;state=%s:app=swarm:title=%s", state, b64("@"+id))
	if msg != "" {
		seq += ":msg=" + b64(msg)
	}
	seq += "\x1b\\"
	fmt.Fprint(f, seq)
}
