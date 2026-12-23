//go:build !(darwin || linux)

package tools

import (
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"syscall"
)

func newProcessGroup(_ *exec.Cmd) {}

func killGroup(pid int, _ syscall.Signal) error {
	if pid <= 0 {
		return nil
	}
	if runtime.GOOS == "windows" {
		_ = exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(pid)).Run()
		return nil
	}
	p, err := os.FindProcess(pid)
	if err != nil {
		return nil
	}
	return p.Kill()
}

func signalName(_ *exec.Cmd) string {
	return "unknown"
}
