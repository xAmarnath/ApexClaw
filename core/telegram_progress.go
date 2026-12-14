package core

import (
	"encoding/json"
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"
)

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
