package tools

import (
	"context"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"time"
)

const camoufoxRunner = "/opt/apexclaw/camoufox_read.py"

var camoufoxSlot = make(chan struct{}, 1)

var CamoufoxRead = &ToolDef{
	Name:        "camoufox_read",
	Description: "Read visible text from a public HTTPS page in a fresh Firefox browser. Use when a specific page needs JavaScript to render and web_fetch is insufficient.",
	Sequential:  true,
	Timeout:     35 * time.Second,
	MaxOutput:   12 * 1024,
	Args: []ToolArg{
		{Name: "url", Type: ArgString, Description: "Public HTTPS URL on the default port", Required: true},
	},
	Execute: func(args map[string]any) string {
		raw := strings.TrimSpace(String(args, "url"))
		u, err := url.Parse(raw)
		if err != nil || len(raw) > 4096 || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || (u.Port() != "" && u.Port() != "443") {
			return "Error: Camoufox requires a public HTTPS URL without embedded credentials."
		}
		if _, err := os.Stat(camoufoxRunner); err != nil {
			return "Error: Camoufox is unavailable in this installation."
		}

		select {
		case camoufoxSlot <- struct{}{}:
			defer func() { <-camoufoxSlot }()
		default:
			return "Error: Camoufox is already reading a page."
		}

		ctx, cancel := context.WithTimeout(context.Background(), 32*time.Second)
		defer cancel()
		// GNU timeout also terminates the browser driver and its subprocesses.
		cmd := exec.CommandContext(ctx, "/usr/bin/setpriv", "--reuid=65534", "--regid=65534", "--clear-groups",
			"/usr/bin/timeout", "--kill-after=2s", "27s",
			"/opt/camoufox/bin/python", camoufoxRunner)
		cmd.Dir = "/tmp"
		cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=/tmp", "XDG_CACHE_HOME=/opt/camoufox-cache", "LANG=C.UTF-8"}
		cmd.Stdin = strings.NewReader(raw)
		out, err := cmd.Output()
		if ctx.Err() != nil || isBrowserTimeout(err) {
			return "Error: Camoufox timed out while reading the page."
		}
		if err != nil {
			return "Error: Camoufox could not render the page."
		}
		return string(out)
	},
}

func isBrowserTimeout(err error) bool {
	exit, ok := err.(*exec.ExitError)
	return ok && (exit.ExitCode() == 124 || exit.ExitCode() == 137)
}
