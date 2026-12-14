package core

import (
	"net/url"
	"regexp"
	"strings"
)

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
