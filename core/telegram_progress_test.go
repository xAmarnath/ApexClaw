package core

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestToolProgressNeverIncludesArguments(t *testing.T) {
	for _, name := range []string{"exec", "exec_chain", "read_file", "write_file", "web_search", "progress", "unknown", "tg_send_file"} {
		label := telegramToolActivity(toolLabel(name, `{"cmd":"SECRET && shell", "path":"SECRET", "query":"SECRET", "message":"SECRET"}`))
		if strings.Contains(label, "SECRET") || strings.Contains(label, name) || len(label) > 110 {
			t.Fatalf("verbose label %q for %s", label, name)
		}
	}
	for _, raw := range []string{"run: dangerous raw command", "err: traceback", "<｜DSML｜ calls>", "<b>raw markup</b>", "unknown_tool: secret"} {
		if got := telegramToolActivity(raw); got != "Working on your request." {
			t.Fatalf("leaked label %q", got)
		}
	}
	if telegramToolActivity("tg_send_file") != "Sending the result." {
		t.Fatal("direct delivery label broken")
	}
}

func TestProgressDescribesTheActivity(t *testing.T) {
	for _, tc := range []struct {
		name string
		args map[string]any
		want string
	}{
		{"exec", map[string]any{"cmd": "/tmp/jadx/bin/jadx -d out Telegram-Beta.apk"}, "Decompiling Telegram-Beta.apk for inspection."},
		{"exec", map[string]any{"cmd": "cd /tmp && sudo apt-get install -y openjdk-17-jre jadx"}, "Installing openjdk-17-jre and jadx."},
		{"exec", map[string]any{"cmd": "DEBIAN_FRONTEND=noninteractive apt-get install -y ffmpeg=7.1 ripgrep"}, "Installing ffmpeg and ripgrep."},
		{"exec", map[string]any{"cmd": "npm install --save-dev @types/node@22"}, "Installing @types/node."},
		{"exec", map[string]any{"cmd": "python3 -m pip install -r 'requirements dev.txt'"}, "Installing Python packages listed in requirements dev.txt."},
		{"exec", map[string]any{"cmd": "uv pip install 'httpx>=0.27' 'pytest==8'"}, "Installing httpx and pytest."},
		{"exec", map[string]any{"cmd": "npm ci"}, "Installing npm dependencies from the lockfile."},
		{"exec", map[string]any{"cmd": "curl -fsSLo jadx.zip 'https://example.com/api/releases?sig=DO_NOT_SHOW'"}, "Downloading jadx.zip from example.com."},
		{"exec", map[string]any{"cmd": "echo https://wrong.example && curl https://downloads.example/release.zip && unzip release.zip"}, "Downloading release.zip from downloads.example."},
		{"exec", map[string]any{"cmd": "curl 'https://example.com/private/file.zip?token=DO_NOT_SHOW'"}, "Fetching the requested content from example.com."},
		{"exec_chain", map[string]any{"commands": []string{"cd /workspace", "curl https://example.com/release.zip", "unzip release.zip"}}, "Downloading release.zip from example.com."},
		{"exec", map[string]any{"cmd": "go build ./cmd/apexclaw"}, "Compiling apexclaw."},
		{"exec", map[string]any{"cmd": "go test ./core"}, "Running the Go tests for core."},
		{"exec", map[string]any{"cmd": "docker compose -f deploy/compose.yaml build apexclaw"}, "Building the container image for apexclaw."},
		{"exec", map[string]any{"cmd": "docker compose up -d --no-build apexclaw"}, "Starting the apexclaw service."},
		{"git_status", map[string]any{"cwd": "/workspace/apexclaw"}, "Checking the working tree for apexclaw."},
		{"web_fetch", map[string]any{"url": "https://example.com/feed.rss"}, "Reading feed.rss from example.com."},
		{"exec", map[string]any{"cmd": "which apktool jadx unzip java python3"}, "Checking which required tools are installed."},
		{"exec", map[string]any{"cmd": "unzip -q jadx.zip -d jadx"}, "Unpacking jadx.zip."},
		{"exec", map[string]any{"cmd": "go test ./..."}, "Running the Go tests."},
		{"exec", map[string]any{"cmd": "go build ./..."}, "Compiling the Go application."},
		{"exec_chain", map[string]any{"commands": []string{"ls -la Telegram-Beta.apk", "sha256sum Telegram-Beta.apk"}}, "Checking Telegram-Beta.apk and its file details."},
		{"read_file", map[string]any{"path": "/workspace/project/main.go"}, "Reading main.go."},
		{"edit_file", map[string]any{"path": `C:\project\main.go`}, "Updating main.go."},
		{"web_fetch", map[string]any{"url": "https://user:SECRET@example.com/private?token=SECRET"}, "Reading information from example.com."},
		{"datetime", map[string]any{}, "Checking the current date and time."},
	} {
		t.Run(tc.name+tc.want, func(t *testing.T) {
			args, _ := json.Marshal(tc.args)
			got := telegramToolActivity(toolLabel(tc.name, string(args)))
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestProgressRejectsUnsafeFileDetails(t *testing.T) {
	for _, path := range []string{"/root/.env", "/private/account-global.json", "x\nraw.txt", "<b>file</b>", "file\x1fraw.txt", "secret.key", "tvly-example-value.txt", "0123456789abcdef0123456789abcdef.json"} {
		args, _ := json.Marshal(map[string]string{"path": path})
		if got := toolLabel("read_file", string(args)); got != "Reading the relevant file contents." {
			t.Fatalf("unsafe filename %q became %q", path, got)
		}
	}
}
