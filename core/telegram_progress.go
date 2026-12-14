package core

import (
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/xAmarnath/gogram/telegram"
)

// Tool activity labels

var progressFileName = regexp.MustCompile(`^[\pL\pN][\pL\pN._ -]{0,63}$`)

// Use action categories and short filenames, never raw commands, code, URL
// credentials, query strings, or tool errors in public progress messages.
func detailedToolLabel(name, argsJSON string) string {
	var args map[string]any
	_ = json.Unmarshal([]byte(argsJSON), &args)
	str := func(key string) string { s, _ := args[key].(string); return s }
	file := progressFile(str("path"))
	switch name {
	case "exec", "exec_chain":
		cmd := str("cmd")
		if commands, ok := args["commands"].([]any); ok {
			for _, command := range commands {
				if line, ok := command.(string); ok {
					if label := commandActivity(line); label != genericCommandActivity {
						return label
					}
				}
			}
		}
		return commandActivity(cmd)
	case "run_python":
		return "Running a Python script to process the results."
	case "read_file", "github_read_file":
		if file != "" {
			return "Reading " + file + "."
		}
		return "Reading the relevant file contents."
	case "read_tool_output":
		return "Reading the remaining command output."
	case "grep_file", "search_files":
		if file != "" {
			return "Searching " + file + " for matches."
		}
		return "Searching the workspace for relevant files and matches."
	case "list_dir":
		if file != "" {
			return "Checking the contents of " + file + "."
		}
		return "Checking the directory contents."
	case "git_status", "git_diff", "git_log", "git_pull":
		repo := progressFile(str("cwd"))
		if repo != "" {
			switch name {
			case "git_status":
				return "Checking the working tree for " + repo + "."
			case "git_diff":
				return "Checking the changes in " + repo + "."
			case "git_log":
				return "Checking the commit history for " + repo + "."
			case "git_pull":
				return "Updating the " + repo + " checkout."
			}
		}
	case "write_file", "append_file", "edit_file":
		if file != "" {
			return "Updating " + file + "."
		}
		return "Updating the relevant file contents."
	case "camoufox_read":
		if u, err := url.Parse(str("url")); err == nil {
			if host := progressHost(u); host != "" {
				return "Reading " + host + " in Firefox."
			}
		}
		return "Reading the requested page in Firefox."
	case "web_fetch", "http_request", "tavily_extract":
		if u, err := url.Parse(str("url")); err == nil && (u.Scheme == "https" || u.Scheme == "http") {
			host := progressHost(u)
			if file := progressArtifact(u); file != "" && host != "" && len(file)+len(host) < 77 {
				return "Reading " + file + " from " + host + "."
			}
			if host != "" {
				return "Reading information from " + host + "."
			}
		}
		return "Reading the source page for relevant details."
	case "web_search", "tavily_search":
		return "Searching the web for relevant sources."
	case "datetime":
		return "Checking the current date and time."
	case "skill_list":
		return "Checking the saved workflows available for this task."
	case "skill_load":
		if name := progressFile(str("name")); name != "" {
			return "Loading the " + name + " workflow."
		}
		return "Loading the relevant saved workflow."
	case "skill_save":
		return "Saving this workflow for future requests."
	case "skill_delete":
		return "Removing the saved workflow."
	case "system_info":
		return "Checking CPU, memory, and system details."
	case "process_list":
		return "Checking which processes are running."
	}
	return ""
}

var progressCredential = regexp.MustCompile(`(?i)(?:^|[/_])(?:tvly-|sk-|gh[pousr]_|github_pat_|xox[baprs]-|eyJ[a-z0-9_-]{8})|[a-f0-9]{24,}|[a-z0-9_-]{30,}`)
var progressArtifactSuffix = regexp.MustCompile(`(?i)\.(?:apk|aab|zip|tar|gz|xz|bz2|zst|7z|rar|deb|rpm|whl|jar|pdf|csv|rss|xml|html|md|json|png|jpe?g|webp|mp4|mp3)$`)

func progressHost(u *url.URL) string {
	if u.Scheme != "https" && u.Scheme != "http" {
		return ""
	}
	if host := u.Hostname(); progressFileName.MatchString(host) && !progressCredential.MatchString(host) {
		return host
	}
	return ""
}

func progressArtifact(u *url.URL) string {
	// Signed or private links can contain credentials in their paths.
	if u.User != nil || u.RawQuery != "" {
		return ""
	}
	if name := progressFile(u.Path); progressArtifactSuffix.MatchString(name) {
		return name
	}
	return ""
}

func progressFile(path string) string {
	path = strings.ReplaceAll(path, "\\", "/")
	parts := strings.Split(path, "/")
	base := parts[len(parts)-1]
	low := strings.ToLower(base)
	for _, sensitive := range []string{"secret", "token", "password", "credential", "account", "session", ".pem", ".key"} {
		if strings.Contains(low, sensitive) {
			return ""
		}
	}
	if !progressFileName.MatchString(base) || utf8.RuneCountInString(base) > 48 || progressCredential.MatchString(base) {
		return ""
	}
	return base
}

// Labels originate in our templates, not model commentary. Retain their
// context while rejecting markup and protocol/control characters.
const telegramUnknownActivity = "Working on your request."

func telegramToolActivity(label string) string {
	if isTGSendTool(label) {
		return "Sending the result."
	}
	if utf8.RuneCountInString(label) <= 110 && !strings.ContainsAny(label, "<>\x00\x1f\r\n`") && strings.HasSuffix(label, ".") {
		for _, prefix := range []string{"Running ", "Reading ", "Searching ", "Checking ", "Updating ", "Installing ", "Decompiling ", "Unpacking ", "Fetching ", "Building ", "Inspecting ", "Sending ", "Working ", "Downloading ", "Requesting ", "Retrieving ", "Compiling ", "Assembling ", "Starting ", "Waiting ", "Loading ", "Saving ", "Removing "} {
			if strings.HasPrefix(label, prefix) {
				return label
			}
		}
	}
	return telegramUnknownActivity
}

// Command activity labels

var progressWords = regexp.MustCompile(`"[^"\r\n]*"|'[^'\r\n]*'|[^\s'";&|]+`)

const genericCommandActivity = "Running the next step in the workspace."

var progressOutput = regexp.MustCompile(`(?:^|\s)(?:-[fskSLv]*o|--output|-O|--output-document)(?:\s+|=)("[^"]+"|'[^']+'|[^\s;&|]+)`)
var progressTransfer = regexp.MustCompile(`(?i)(?:^|[;&|\n])\s*(?:(?:sudo|env)\s+)?(?:[A-Za-z_][A-Za-z0-9_]*=[^\s]+\s+)*(?:[\w./-]*/)?(?:curl|wget)\s+("[^"\r\n]*"|'[^'\r\n]*'|[^"';&|\r\n])+`)
var progressArchive = regexp.MustCompile(`(?i)(?:\.zip|\.tar(?:\.(?:gz|xz|bz2|zst))?|\.tgz|\.gz|\.7z|\.rar)$`)

func downloadActivity(cmd string) string {
	cmd = progressTransfer.FindString(cmd)
	var file string
	if match := progressOutput.FindStringSubmatch(cmd); match != nil {
		file = progressFile(strings.Trim(match[1], "'\""))
	}
	u, _ := url.Parse(progressURL.FindString(cmd))
	if u == nil {
		if file != "" {
			return "Downloading " + file + "."
		}
		return "Retrieving the requested resource."
	}
	host := progressHost(u)
	if file == "" {
		file = progressArtifact(u)
	}
	switch {
	case file != "" && host != "" && len(file)+len(host) < 77:
		return "Downloading " + file + " from " + host + "."
	case file != "":
		return "Downloading " + file + "."
	case host != "":
		return "Fetching the requested content from " + host + "."
	default:
		return "Retrieving the requested resource."
	}
}

var progressAPK = regexp.MustCompile(`(?i)(?:^|[/\\\s'"])([a-z0-9][a-z0-9._-]{0,63}\.apk)(?:$|[\s'";&|])`)
var progressCommand = regexp.MustCompile(`(?:^|[;&|\n])\s*(?:(?:sudo|env)\s+)?(?:[A-Za-z_][A-Za-z0-9_]*=[^\s]+\s+)*(?:[\w./-]*/)?([\w.+-]+)(?:\s|$)`)
var progressNPMCI = regexp.MustCompile(`\bnpm\s+ci\b`)
var progressTest = regexp.MustCompile(`\b(test|tests|vet)\b`)
var progressURL = regexp.MustCompile(`https?://[^\s'"<>]+`)

var packageInstallCommand = regexp.MustCompile(`(?i)(?:^|[;&|\n])\s*(?:(?:sudo|env)\s+)?(?:[A-Za-z_][A-Za-z0-9_]*=[^\s]+\s+)*(?:[\w./-]*/)?(apt(?:-get)?|apk|dnf|yum|(?:python3?\s+-m\s+)?pip3?|uv\s+pip|npm|pnpm|yarn|brew)\s+(?:install|add)(?:\s+([^;&|\r\n]*))?(?:$|[;&|\r\n])`)
var progressPackageName = regexp.MustCompile(`^(?:@[a-zA-Z0-9][a-zA-Z0-9_-]*/)?[a-zA-Z0-9][a-zA-Z0-9_.+-]{0,39}$`)

func packageInstallLabel(cmd string) string {
	m := packageInstallCommand.FindStringSubmatch(cmd)
	if m == nil {
		return ""
	}
	var names []string
	fields := progressWords.FindAllString(m[2], -1)
	for i, word := range fields {
		field := strings.Trim(word, "'\"")
		switch field {
		case "-r", "--requirement":
			if i+1 < len(fields) {
				if file := progressFile(strings.Trim(fields[i+1], "'\"")); file != "" {
					return "Installing Python packages listed in " + file + "."
				}
			}
		case "-y", "--yes", "--no-install-recommends", "--quiet", "-q", "--no-cache", "--upgrade", "-U", "--global", "-g", "--save-dev", "-D":
			continue
		}
		if strings.HasPrefix(field, "-") {
			break // An unfamiliar option may take a credential or URL as its value.
		}
		if pos := strings.IndexAny(field, "=<>!~"); pos >= 0 {
			field = field[:pos]
		}
		if pos := strings.LastIndex(field, "@"); pos > 0 {
			field = field[:pos]
		}
		if !progressPackageName.MatchString(field) {
			break
		}
		packageName := field[strings.LastIndex(field, "/")+1:]
		if progressFile(packageName) == "" || progressCredential.MatchString(field) {
			break
		}
		names = append(names, field)
		if len(names) == 2 {
			break
		}
	}
	if len(names) > 0 {
		return "Installing " + strings.Join(names, " and ") + "."
	}
	switch strings.ToLower(m[1]) {
	case "apt", "apt-get", "apk", "dnf", "yum", "brew":
		return "Installing system packages."
	case "npm", "pnpm", "yarn":
		return "Installing " + strings.ToLower(m[1]) + " dependencies for the project."
	default:
		return "Installing Python packages."
	}
}

var progressGoTarget = regexp.MustCompile(`(?:^|[;&|\n])\s*go\s+(?:build|test|vet)\s+((?:\./|\.\./)[\w./-]+)`)

func goProgressTarget(cmd string) string {
	if m := progressGoTarget.FindStringSubmatch(cmd); m != nil && !strings.HasSuffix(m[1], "/...") {
		return progressFile(m[1])
	}
	return ""
}

var progressComposeCommand = regexp.MustCompile(`(?:^|[;&|\n])\s*(?:sudo\s+)?(?:docker|podman)\s+compose\s+(?:(?:-f|-p|--file|--project-name)\s+\S+\s+)*(build|up|restart)\b([^;&|\r\n]*)`)

func composeActivity(cmd string) string {
	m := progressComposeCommand.FindStringSubmatch(cmd)
	if m == nil {
		return ""
	}
	service := ""
	for _, arg := range strings.Fields(m[2]) {
		switch arg {
		case "-d", "--detach", "--no-build", "--build", "--no-cache", "--pull":
			continue
		}
		if !strings.HasPrefix(arg, "-") {
			service = progressFile(arg)
		}
		break
	}
	if m[1] == "build" {
		if service != "" {
			return "Building the container image for " + service + "."
		}
		return "Building the Compose images."
	}
	if service != "" {
		return "Starting the " + service + " service."
	}
	return "Starting the Compose services."
}

func commandActivity(cmd string) string {
	commands := map[string]bool{}
	for _, m := range progressCommand.FindAllStringSubmatch(cmd, -1) {
		commands[strings.ToLower(m[1])] = true
	}
	has := func(names ...string) bool {
		for _, n := range names {
			if commands[n] {
				return true
			}
		}
		return false
	}
	lower := strings.ToLower(cmd)
	if has("npm") && progressNPMCI.MatchString(lower) {
		return "Installing npm dependencies from the lockfile."
	}
	if label := packageInstallLabel(cmd); label != "" {
		return label
	}

	target := "the APK"
	if m := progressAPK.FindStringSubmatch(cmd); m != nil {
		if f := progressFile(m[1]); f != "" {
			target = f
		}
	}
	if has("jadx", "apktool", "d2j-dex2jar", "baksmali") {
		if strings.Contains(lower, "--version") {
			return "Checking the APK analysis tool versions."
		}
		return "Decompiling " + target + " for inspection."
	}
	if has("wget", "curl") {
		return downloadActivity(cmd)
	}
	if has("unzip", "tar", "7z") {
		for _, word := range progressWords.FindAllString(cmd, -1) {
			name := progressFile(strings.Trim(word, "'\""))
			if progressArchive.MatchString(name) {
				return "Unpacking " + name + "."
			}
		}
		return "Unpacking the archive for inspection."
	}
	if has("sha256sum", "sha1sum", "md5sum") {
		if target != "the APK" {
			return "Checking the file checksum of " + target + "."
		}
		return "Checking the file checksum and identity."
	}
	if label := composeActivity(cmd); label != "" {
		return label
	}
	if has("docker", "podman") && strings.Contains(lower, "build") {
		return "Building the container image."
	}
	if has("go", "pytest", "jest", "cargo", "npm", "gradle", "gradlew") && (progressTest.MatchString(lower) || has("pytest", "jest")) {
		switch {
		case has("go"):
			if target := goProgressTarget(cmd); target != "" {
				return "Running the Go tests for " + target + "."
			}
			return "Running the Go tests."
		case has("pytest"):
			return "Running the Python tests."
		case has("jest", "npm"):
			return "Running the JavaScript tests."
		default:
			return "Running the project tests."
		}
	}
	if has("gradle", "gradlew") && strings.Contains(lower, "assemble") {
		return "Assembling the Android app."
	}
	if has("go", "cargo", "make", "cmake", "gcc", "npm") && (strings.Contains(lower, "build") || has("make", "gcc")) {
		switch {
		case has("go"):
			if target := goProgressTarget(cmd); target != "" {
				return "Compiling " + target + "."
			}
			return "Compiling the Go application."
		case has("cargo"):
			return "Compiling the Rust application."
		case has("npm"):
			return "Building the JavaScript application."
		default:
			return "Compiling the project."
		}
	}
	if has("grep", "rg", "find", "strings") {
		return "Searching files for relevant code and text."
	}
	if has("which", "command") {
		return "Checking which required tools are installed."
	}
	if has("ls", "stat", "file") {
		if target != "the APK" {
			return "Checking " + target + " and its file details."
		}
		return "Checking the available files and their details."
	}
	if has("cat", "head", "tail", "sed") {
		return "Reading file contents for the next step."
	}
	if has("sleep") {
		return "Waiting before checking again."
	}
	if has("python", "python3") {
		return "Running a Python script to process the results."
	}
	if has("java") && strings.Contains(lower, "version") {
		return "Checking the installed Java version."
	}
	return genericCommandActivity
}

// Progress messages and timing

const (
	telegramProgressInterval  = 4 * time.Second
	telegramHeartbeatInterval = 20 * time.Second
)

type telegramProgressStep struct {
	id, label, phase string
	since            time.Time
}

// Progress owns an optional editable message. Finish waits for any edit
// already in flight, so a late timer can never overwrite the final answer.
type telegramProgress struct {
	mu                                  sync.Mutex
	timer                               *time.Timer
	writing                             chan struct{}
	closed, shown                       bool
	live                                bool
	stage                               string
	stageAt                             time.Time
	ackAt, earliest                     time.Time
	startedAt, scheduledAt, heartbeatAt time.Time
	heartbeatInterval                   time.Duration
	firstDelay, interval                time.Duration
	write                               func(string) error
	running                             []telegramProgressStep
	completed                           int
	shownLabels                         map[string]bool
}

func newTelegramProgress(firstDelay, interval time.Duration, write func(string) error) *telegramProgress {
	return &telegramProgress{
		firstDelay: firstDelay, interval: interval, write: write,
		startedAt: time.Now(), heartbeatInterval: telegramHeartbeatInterval,
		shownLabels: make(map[string]bool),
	}
}

func (p *telegramProgress) startAfter(delay time.Duration) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.ackAt = time.Now().Add(delay)
	p.schedule()
}

func (p *telegramProgress) queue() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.stage = "Queued for this conversation."
	p.stageAt = time.Now().Add(2 * time.Second)
	p.schedule()
}

func (p *telegramProgress) startTask() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.live = true
	p.startedAt = time.Now()
	if p.shown || p.writing != nil {
		p.stage, p.stageAt = "Preparing a reply...", p.startedAt
	} else {
		p.stage = ""
	}
	p.ackAt = time.Now().Add(2 * time.Second)
	p.schedule()
}

func (p *telegramProgress) redirect() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.running = nil
	clear(p.shownLabels)
	p.stage, p.stageAt = "Applying your follow-up...", time.Now()
	p.schedule()
}

func (p *telegramProgress) acknowledge() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.shown = true
	p.recordUpdate()
	p.schedule()
}

func (p *telegramProgress) observe(chunk string) {
	id, label, started, ok := telegramProgressEvent(chunk)
	if !ok {
		return
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return
	}

	if started {
		phase := telegramProgressPhase(label)
		if phase == "" && !p.live && (isTGSendTool(label) || telegramToolActivity(label) == telegramUnknownActivity) {
			return
		}
		if p.heartbeatAt.IsZero() {
			p.heartbeatAt = time.Now().Add(p.heartbeatInterval)
		}
		p.running = append(p.running, telegramProgressStep{id: id, label: telegramToolActivity(label), phase: phase, since: time.Now()})
	} else {
		before := len(p.running)
		p.running = slices.DeleteFunc(p.running, func(step telegramProgressStep) bool { return step.id == id })
		if len(p.running) == before {
			return
		}
		p.completed++
		if len(p.running) == 0 {
			if !p.shown {
				p.heartbeatAt = time.Time{}
			} else if p.live && p.stage == "" {
				p.stage, p.stageAt = "Thinking through the results...", time.Now()
			}
		}
	}
	p.schedule()
}

func telegramProgressEvent(chunk string) (id, label string, started, ok bool) {
	raw, started := strings.CutPrefix(chunk, "__TOOL_CALL:")
	if !started {
		var finished bool
		raw, finished = strings.CutPrefix(chunk, "__TOOL_RESULT:")
		if !finished {
			return "", "", false, false
		}
	}
	id, label, ok = telegramToolProgressEvent(raw)
	return id, label, started, ok
}

func telegramActivityLine(label string, running int) string {
	if running > 1 {
		return fmt.Sprintf("%s %d tools running.", label, running)
	}
	return label
}

func telegramActivityTiming(started time.Time, completed int) string {
	elapsed := max(time.Second, time.Since(started).Truncate(time.Second))
	line := fmt.Sprintf("%s elapsed", elapsed)
	if completed == 1 {
		return line + " / 1 tool step finished"
	}
	if completed > 1 {
		return fmt.Sprintf("%s / %d tool steps finished", line, completed)
	}
	return line
}

func telegramToolProgressEvent(raw string) (id, label string, ok bool) {
	raw = strings.TrimSuffix(raw, "__\n")
	delimiter := "\x1f"
	if !strings.Contains(raw, delimiter) {
		delimiter = "|"
	}
	id, rest, ok := strings.Cut(raw, delimiter)
	label, _, _ = strings.Cut(rest, delimiter)
	return id, label, ok && id != ""
}

// Only the opening update can describe routine investigation. Distinct
// targets in a substantive phase can each become a milestone.
func telegramProgressPhase(label string) string {
	if telegramToolActivity(label) == telegramUnknownActivity {
		return ""
	}
	switch {
	case strings.HasPrefix(label, "Installing "):
		return "install"
	case strings.HasPrefix(label, "Building "), strings.HasPrefix(label, "Compiling "), strings.HasPrefix(label, "Assembling "):
		return "build"
	case strings.HasPrefix(label, "Running ") && (strings.HasSuffix(label, " tests.") || strings.Contains(label, " tests for ")):
		return "test"
	case strings.HasPrefix(label, "Starting "):
		return "deploy"
	case strings.HasPrefix(label, "Downloading "), strings.HasPrefix(label, "Fetching "):
		return "download"
	case strings.HasPrefix(label, "Decompiling "), strings.HasPrefix(label, "Unpacking "):
		return "extract"
	case strings.HasPrefix(label, "Updating "):
		return "edit"
	case strings.HasPrefix(label, "Checking the file checksum"):
		return "verify"
	case strings.HasPrefix(label, "Reading "), strings.HasPrefix(label, "Searching "), strings.HasPrefix(label, "Checking "), strings.HasPrefix(label, "Inspecting "):
		return "inspect"
	default:
		return ""
	}
}

func (p *telegramProgress) next() (telegramProgressStep, time.Time) {
	if p.stage != "" {
		return telegramProgressStep{label: p.stage}, maxTime(p.earliest, p.stageAt)
	}
	for _, step := range p.running {
		if step.phase == "" || p.shownLabels[step.label] || (step.phase == "inspect" && len(p.shownLabels) > 0) {
			continue
		}
		return step, maxTime(p.earliest, step.since.Add(p.firstDelay))
	}
	if !p.shown && !p.ackAt.IsZero() && (p.heartbeatAt.IsZero() || p.ackAt.Before(p.heartbeatAt)) {
		label := "Thinking..."
		if p.live {
			label = "Preparing a reply..."
			if len(p.running) > 0 {
				label = p.running[0].label
			}
		}
		return telegramProgressStep{label: label}, p.ackAt
	}
	if !p.heartbeatAt.IsZero() && (p.shown || len(p.running) > 0) {
		label := "Still working on your request."
		if len(p.running) > 0 {
			label = p.running[0].label
		}
		if p.live {
			return telegramProgressStep{label: label}, p.heartbeatAt
		}
		elapsed := time.Since(p.startedAt).Truncate(time.Second)
		return telegramProgressStep{label: fmt.Sprintf("%s Elapsed: %s.", label, elapsed)}, p.heartbeatAt
	}
	return telegramProgressStep{}, time.Time{}
}

func maxTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

// Call with p.mu held. A new milestone may move a pending heartbeat earlier.
func (p *telegramProgress) schedule() {
	if p.closed || p.writing != nil {
		return
	}
	_, at := p.next()
	if at.IsZero() {
		return
	}
	if p.timer == nil {
		p.scheduledAt = at
		p.timer = time.AfterFunc(time.Until(at), p.flush)
	} else if at.Before(p.scheduledAt) && p.timer.Stop() {
		p.scheduledAt = at
		p.timer.Reset(time.Until(at))
	}
}

func (p *telegramProgress) recordUpdate() {
	now := time.Now()
	p.earliest = now.Add(p.interval)
	p.heartbeatAt = maxTime(p.earliest, now.Add(p.heartbeatInterval))
}

func (p *telegramProgress) flush() {
	p.mu.Lock()
	p.timer = nil
	if p.closed {
		p.mu.Unlock()
		return
	}
	step, at := p.next()
	if at.IsZero() || time.Until(at) > 0 {
		p.schedule()
		p.mu.Unlock()
		return
	}
	if step.label == p.stage {
		p.stage = ""
	}
	if step.phase != "" {
		p.shownLabels[step.label] = true
	}
	text := step.label
	if p.live {
		text = telegramActivityLine(text, len(p.running)) + "\n" + telegramActivityTiming(p.startedAt, p.completed)
	}
	written := make(chan struct{})
	p.writing = written
	p.mu.Unlock()

	// Telegram I/O must not block tool callbacks or follow-up input.
	err := p.write(text)

	p.mu.Lock()
	defer p.mu.Unlock()
	close(written)
	p.writing = nil
	if err != nil {
		// A failed progress request may already have reached Telegram.
		p.closed = true
		return
	}
	p.shown = true
	p.recordUpdate()
	p.schedule()
}

func (p *telegramProgress) finish() {
	p.mu.Lock()
	p.closed = true
	if p.timer != nil {
		p.timer.Stop()
	}
	written := p.writing
	p.mu.Unlock()
	// A final reply can now edit the status without being overwritten.
	if written != nil {
		<-written
	}
}

const telegramCanceledText = "Task canceled."

func (b *TelegramBot) handleCancel(m *telegram.NewMessage) error {
	user := strconv.FormatInt(m.SenderID(), 10)
	if !IsSudo(user) {
		return nil
	}
	session := tryGetAgentSession(telegramMessageSessionKey(user, m))
	result := "No active task in this conversation."
	if session != nil && session.cancelTelegramTurn("") {
		result = "Canceling the active task..."
	}
	_, err := m.Reply(result)
	return err
}

func telegramTaskStatus(s *AgentSession) string {
	if s == nil {
		return "Ready"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	turn := s.activeTurn
	status := "Ready."
	if turn != nil {
		switch {
		case turn.canceled:
			status = "Canceling the current task."
		case !turn.accepting:
			status = "Finishing the current task."
		case len(turn.pending) > 0:
			status = "Follow-up received. Updating the task."
		case len(turn.running) > 0:
			status = telegramActivityLine(turn.running[0].label, len(turn.running))
		case turn.completed > 0:
			status = "Reviewing the results."
		default:
			status = "Preparing a reply."
		}
		status += "\n" + telegramActivityTiming(turn.startedAt, turn.completed)
	}
	if _, queued := s.turnMu.State(); queued > 0 {
		status += fmt.Sprintf("\n%d queued", queued)
	}
	return status
}
