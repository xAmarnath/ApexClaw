//go:build !unix && !windows

package tools

import "os/exec"

func configureToolCancellation(_ *exec.Cmd) {}
