//go:build windows

package server

import (
	"os"
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"

	"agent-swarm/swarmctl/internal/store"
)

func configureDetach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: windows.DETACHED_PROCESS | windows.CREATE_NEW_PROCESS_GROUP,
	}
}

func pidAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return false
	}
	windows.CloseHandle(h)
	return true
}

func detachLogFile(path string) (*os.File, error) {
	return store.OpenOwnerOnlyAppend(path)
}
