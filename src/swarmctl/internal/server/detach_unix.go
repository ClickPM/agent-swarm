//go:build !windows

package server

import (
	"os"
	"os/exec"
	"syscall"

	"agent-swarm/swarmctl/internal/store"
)

func configureDetach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}

func pidAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || err == syscall.EPERM
}

func detachLogFile(path string) (*os.File, error) {
	return store.OpenOwnerOnlyAppend(path)
}
