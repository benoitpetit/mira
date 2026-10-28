//go:build windows

package main

import (
	"os/exec"
	"syscall"
)

func setDaemonProcessAttrs(command *exec.Cmd) {
	command.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x00000008 | 0x00000200, HideWindow: true}
}
