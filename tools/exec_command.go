package tools

import (
	"context"
	"os/exec"
	"time"
)

func toolCommand(ctx context.Context, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.WaitDelay = 2 * time.Second
	configureToolCancellation(cmd)
	return cmd
}
