package store

import (
	"fmt"
	"regexp"
	"strings"
)

var validWindowsSIDRe = regexp.MustCompile(`^S-\d+(-\d+)+$`)

// BuildOwnerOnlySDDL renders a protected DACL granting generic-all access only
// to the supplied Windows SID.
func BuildOwnerOnlySDDL(sid string) (string, error) {
	if strings.TrimSpace(sid) != sid {
		return "", fmt.Errorf("invalid windows sid %q", sid)
	}
	if !validWindowsSIDRe.MatchString(sid) {
		return "", fmt.Errorf("invalid windows sid %q", sid)
	}
	return fmt.Sprintf("D:P(A;;GA;;;%s)", sid), nil
}
