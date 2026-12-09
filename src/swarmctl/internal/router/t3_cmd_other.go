//go:build !windows

package router

import "os/exec"

func applyWindowsCmdLine(cmd *exec.Cmd, cmdLine string) {}
