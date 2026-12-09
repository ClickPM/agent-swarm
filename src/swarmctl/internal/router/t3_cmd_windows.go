//go:build windows

package router

import (
	"os/exec"
	"syscall"
)

func applyWindowsCmdLine(cmd *exec.Cmd, cmdLine string) {
	if cmdLine == "" {
		return
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: cmdLine}
}
