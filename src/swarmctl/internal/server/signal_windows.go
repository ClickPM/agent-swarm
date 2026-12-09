//go:build windows

package server

import (
	"context"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"

	"golang.org/x/sys/windows"
)

// NotifyShutdown delivers interrupt notifications on the channel.
func NotifyShutdown(ch chan<- os.Signal) {
	signal.Notify(ch, os.Interrupt)
}

// TerminatePID kills the process (Windows has no SIGTERM).
func TerminatePID(pid int) error {
	if pid <= 0 {
		return nil
	}
	p, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	return p.Kill()
}

func processCreationIdentity(h windows.Handle) (string, error) {
	var creation, exit, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(h, &creation, &exit, &kernel, &user); err != nil {
		return "", err
	}
	return strconv.FormatInt(creation.Nanoseconds(), 10), nil
}

// ProcessStartIdentity returns the Windows process creation timestamp as a
// PID-reuse-resistant identity token.
func ProcessStartIdentity(pid int) string {
	if pid <= 0 {
		return ""
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return ""
	}
	defer windows.CloseHandle(h)
	identity, err := processCreationIdentity(h)
	if err != nil {
		return ""
	}
	return identity
}

// VerifySwarmctlProcess protects against PID reuse before terminating a pid.
func VerifySwarmctlProcess(pid int, runID string, expectedStart string) bool {
	if pid <= 0 || pid == os.Getpid() || runID == "" {
		return false
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	buf := make([]uint16, 32768)
	size := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &size); err != nil {
		return false
	}
	exe := strings.ToLower(filepath.Base(string(utf16.Decode(buf[:size]))))
	if !strings.Contains(exe, "swarmctl") {
		return false
	}
	if strings.TrimSpace(expectedStart) == "" {
		return false
	}
	actual, err := processCreationIdentity(h)
	if err != nil || actual != expectedStart {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	ps := "(Get-CimInstance Win32_Process -Filter 'ProcessId=" + strconv.Itoa(pid) + "').CommandLine"
	out, err := exec.CommandContext(ctx, "powershell", "-NoProfile", "-NonInteractive", "-Command", ps).Output()
	if err != nil {
		return false
	}
	return matchSwarmctlServeTokens(splitCmdlineTokens(string(out)), runID)
}
