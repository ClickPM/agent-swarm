//go:build !windows

package server

import (
	"context"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// NotifyShutdown delivers SIGINT/SIGTERM notifications on the channel.
func NotifyShutdown(ch chan<- os.Signal) {
	signal.Notify(ch, syscall.SIGINT, syscall.SIGTERM)
}

// TerminatePID sends SIGTERM to the process.
func TerminatePID(pid int) error {
	if pid <= 0 {
		return nil
	}
	return syscall.Kill(pid, syscall.SIGTERM)
}

// ProcessStartIdentity returns the platform process-start token used to guard
// against PID reuse.
func ProcessStartIdentity(pid int) string {
	if pid <= 0 {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ps", "-o", "lstart=", "-p", strconv.Itoa(pid))
	cmd.Env = append(os.Environ(), "LC_ALL=C", "TZ=UTC")
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// VerifySwarmctlProcess protects against PID reuse by inspecting the live
// process command line and process start identity before terminating it.
func VerifySwarmctlProcess(pid int, runID string, expectedStart string) bool {
	if pid <= 0 || pid == os.Getpid() || runID == "" || strings.TrimSpace(expectedStart) == "" {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ps", "-o", "command=", "-p", strconv.Itoa(pid))
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	out, err := cmd.Output()
	if err != nil {
		return false
	}
	if !matchSwarmctlServeTokens(strings.Fields(string(out)), runID) {
		return false
	}
	actual := ProcessStartIdentity(pid)
	return actual != "" && actual == expectedStart
}
