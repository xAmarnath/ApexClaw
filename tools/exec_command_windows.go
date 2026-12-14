//go:build windows

package tools

import (
	"context"
	"os/exec"
	"strconv"
	"syscall"
	"time"
)

func configureToolCancellation(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	killProcess := cmd.Cancel
	cmd.Cancel = func() error {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		killTree := exec.CommandContext(ctx, "taskkill", "/F", "/T", "/PID", strconv.Itoa(cmd.Process.Pid))
		killTree.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
		if err := killTree.Run(); err != nil {
			return killProcess()
		}
		return nil
	}
}
