package model

import (
	"fmt"
	"regexp"
	"strings"
)

var wrappedCallPrefix = regexp.MustCompile(`(?i)</?tool_calls\b`)
var wrappedCallOpen = regexp.MustCompile(`(?i)^<tool_calls\s*>`)
var wrappedCallClose = regexp.MustCompile(`(?i)^</tool_calls\s*>`)

// The wrapper is XML-like, but its payload is JSON, not XML. Shell operators,
// literal tags inside strings, and embedded newlines must remain untouched.
func parseWrappedCalls(text string) ([]ToolCall, string, error) {
	for _, f := range callFences(text) {
		if wrappedCallPrefix.MatchString(f.body) && strings.HasPrefix(strings.TrimSpace(f.body), "<") {
			if !f.closed {
				return nil, "", fmt.Errorf("incomplete tool-call wrapper fence")
			}
			kind := strings.ToLower(f.kind)
			if kind != "xml" && kind != "" && kind != "tool_calls" && kind != "json" {
				return nil, "", fmt.Errorf("ambiguous tool-call wrapper")
			}
			return parseWrappedCalls(text[:f.start] + f.body + text[f.end:])
		}
	}
	var normalized strings.Builder
	for {
		loc := wrappedCallPrefix.FindStringIndex(text)
		if loc == nil {
			normalized.WriteString(text)
			break
		}
		normalized.WriteString(text[:loc[0]])
		text = text[loc[0]:]
		open := wrappedCallOpen.FindStringIndex(text)
		if open == nil {
			return nil, "", fmt.Errorf("invalid or incomplete tool_calls opening tag")
		}
		text = text[open[1]:]
		inString, escape, end, closeLen := false, false, -1, 0
		for i := 0; i < len(text); i++ {
			c := text[i]
			if inString {
				if escape {
					escape = false
					continue
				}
				if c == '\\' {
					escape = true
					continue
				}
				if c == '"' {
					inString = false
				}
				continue
			}
			if c == '"' {
				inString = true
				continue
			}
			if c == '<' {
				if m := wrappedCallClose.FindStringIndex(text[i:]); m != nil {
					end = i
					closeLen = m[1]
					break
				}
			}
		}
		if end < 0 {
			return nil, "", fmt.Errorf("incomplete tool_calls wrapper; emit the full batch")
		}
		body := text[:end]
		// Choose a fence longer than any literal backtick run in the JSON.
		longest, run := 2, 0
		for _, r := range body {
			if r == '`' {
				run++
				if run > longest {
					longest = run
				}
			} else {
				run = 0
			}
		}
		fence := strings.Repeat("`", longest+1)
		normalized.WriteString("\n" + fence + "tool_calls\n" + body + "\n" + fence + "\n")
		text = text[end+closeLen:]
	}
	calls, prose, err := parseJSONToolCalls(normalized.String())
	if err != nil {
		return nil, "", err
	}
	if dsmlPrefix.MatchString(prose) || wrappedCallPrefix.MatchString(prose) {
		return nil, "", fmt.Errorf("mixed or malformed tool-call protocols")
	}
	return calls, prose, nil
}
