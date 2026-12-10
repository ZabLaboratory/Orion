//go:build !windows

package main

import (
	"os/exec"
	"syscall"
)

func configureShutdownProcess(_ *exec.Cmd) {}

func signalShutdown(cmd *exec.Cmd) error {
	return cmd.Process.Signal(syscall.SIGTERM)
}
