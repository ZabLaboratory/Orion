package main

import (
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

func configureShutdownProcess(cmd *exec.Cmd) {
	// Limit Ctrl+Break to the child server and its process group.
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_PROCESS_GROUP}
}

func signalShutdown(cmd *exec.Cmd) error {
	return windows.GenerateConsoleCtrlEvent(windows.CTRL_BREAK_EVENT, uint32(cmd.Process.Pid))
}
