package model

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

type ToolCall struct {
	ID, Name  string
	DependsOn []string
	Args      map[string]any
	ArgsJSON  string
}
type ToolResult struct {
	ID     string `json:"id,omitempty"`
	Name   string `json:"name,omitempty"`
	Ok     bool   `json:"ok"`
	Output string `json:"output,omitempty"`
	Error  string `json:"error,omitempty"`
}
type callFence struct {
	start, end int
	kind, body string
	closed     bool
}

var fenceStart = regexp.MustCompile("(?m)^[ \\t]*(`{3,}|~{3,})([^\\r\\n]*)\\r?\\n")

// Close fences only on their own line; embedded backticks in JSON are data.
func callFences(text string) []callFence {
	var result []callFence
	for offset := 0; offset < len(text); {
		m := fenceStart.FindStringSubmatchIndex(text[offset:])
		if m == nil {
			break
		}
		start, bodyStart := offset+m[0], offset+m[1]
		marker := text[offset+m[2] : offset+m[3]]
		kind := strings.TrimSpace(text[offset+m[4] : offset+m[5]])
		end, bodyEnd := len(text), len(text)
		closed := false
		for pos := bodyStart; pos < len(text); {
			n := strings.IndexByte(text[pos:], '\n')
			next := len(text)
			if n >= 0 {
				next = pos + n + 1
			}
			line := strings.TrimSpace(text[pos:next])
			if len(line) >= len(marker) && strings.Trim(line, marker[:1]) == "" {
				bodyEnd, end = pos, next
				closed = true
				break
			}
			pos = next
		}
		body := strings.TrimSuffix(strings.TrimSuffix(text[bodyStart:bodyEnd], "\n"), "\r")
		result = append(result, callFence{start, end, kind, body, closed})
		offset = end
	}
	return result
}
func ParseToolCalls(text string) ([]ToolCall, string) {
	calls, prose, err := ParseToolCallsDetailed(text)
	if err != nil {
		return nil, text
	}
	return calls, prose
}

// Reject an entire malformed batch instead of executing a valid prefix.
func parseJSONToolCalls(text string) ([]ToolCall, string, error) {
	fences := callFences(text)
	bodies := map[string]string{}
	explicit := false
	for _, f := range fences {
		if strings.EqualFold(f.kind, "tool_calls") {
			explicit = true
		}
		if strings.HasPrefix(f.kind, "body:") {
			id := strings.TrimPrefix(f.kind, "body:")
			if !f.closed {
				return nil, "", fmt.Errorf("body %q is incomplete; include its closing fence", id)
			}
			if _, exists := bodies[id]; exists {
				return nil, "", fmt.Errorf("duplicate body ID %q", id)
			}
			bodies[id] = f.body
		}
	}
	var calls []ToolCall
	consumed := map[int]bool{}
	for i, f := range fences {
		isExplicit := strings.EqualFold(f.kind, "tool_calls")
		if !isExplicit && (explicit || (f.kind != "" && !strings.EqualFold(f.kind, "json")) || !looksLikeCalls(f.body)) {
			continue
		}
		if !f.closed {
			return nil, "", fmt.Errorf("incomplete tool-call fence; include the closing fence")
		}
		batch, err := decodeCalls(f.body)
		if err != nil {
			return nil, "", err
		}
		calls = append(calls, batch...)
		consumed[i] = true
	}
	if len(fences) == 0 && looksLikeCalls(text) {
		var err error
		calls, err = decodeCalls(text)
		if err != nil {
			return nil, "", err
		}
		text = ""
	}
	if len(calls) == 0 {
		return nil, text, nil
	}
	if len(calls) > 16 {
		return nil, "", fmt.Errorf("batch contains %d calls; maximum is 16", len(calls))
	}
	ids := map[string]bool{}
	for i := range calls {
		if err := resolveBodies(calls[i].Args, bodies); err != nil {
			return nil, "", err
		}
		if ids[calls[i].ID] {
			return nil, "", fmt.Errorf("duplicate call ID %q", calls[i].ID)
		}
		if calls[i].ID == "" {
			calls[i].ID = fmt.Sprintf("call_%d", i+1)
		}
		for ids[calls[i].ID] {
			calls[i].ID += "_"
		}
		ids[calls[i].ID] = true
		encoded, err := json.Marshal(calls[i].Args)
		if err != nil {
			return nil, "", fmt.Errorf("call %d has invalid arguments", i+1)
		}
		calls[i].ArgsJSON = string(encoded)
	}
	seen := map[string]bool{}
	for _, call := range calls {
		for _, dep := range call.DependsOn {
			if !seen[dep] {
				return nil, "", fmt.Errorf("call %q depends on %q, which must be an earlier call ID", call.ID, dep)
			}
		}
		seen[call.ID] = true
	}
	var prose strings.Builder
	pos := 0
	for i, f := range fences {
		if consumed[i] || strings.HasPrefix(f.kind, "body:") {
			prose.WriteString(text[pos:f.start])
			pos = f.end
		}
	}
	prose.WriteString(text[pos:])
	return calls, strings.TrimSpace(prose.String()), nil
}
func looksLikeCalls(s string) bool {
	t := strings.TrimSpace(s)
	if !strings.HasPrefix(t, "{") && !strings.HasPrefix(t, "[") {
		return false
	}
	return strings.Contains(t, `"tool_calls"`) || strings.Contains(t, `"function"`) ||
		((strings.Contains(t, `"name"`) || strings.Contains(t, `"tool"`)) &&
			(strings.Contains(t, `"args"`) || strings.Contains(t, `"arguments"`) || strings.Contains(t, `"input"`) || strings.Contains(t, `"parameters"`)))
}
func decodeCalls(body string) ([]ToolCall, error) {
	var value any
	if err := json.Unmarshal([]byte(strings.TrimSpace(body)), &value); err != nil {
		if err = json.Unmarshal([]byte(repairCallJSON(body)), &value); err != nil {
			return nil, fmt.Errorf("invalid tool-call JSON: %w", err)
		}
	}
	if obj, ok := value.(map[string]any); ok {
		wrapped := false
		for _, key := range []string{"tool_calls", "calls", "tools"} {
			if v, exists := obj[key]; exists {
				value = v
				wrapped = true
				break
			}
		}
		if !wrapped {
			value = []any{obj}
		}
	}
	arr, ok := value.([]any)
	if !ok || len(arr) == 0 {
		return nil, fmt.Errorf("expected a nonempty tool-call array")
	}
	calls := make([]ToolCall, 0, len(arr))
	for i, entry := range arr {
		obj, ok := entry.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("call %d must be an object", i+1)
		}
		id, _ := obj["id"].(string)
		var deps []string
		if raw, exists := obj["depends_on"]; exists {
			list, ok := raw.([]any)
			if !ok {
				return nil, fmt.Errorf("call %d depends_on must be an array of IDs", i+1)
			}
			for _, v := range list {
				dep, ok := v.(string)
				if !ok || dep == "" {
					return nil, fmt.Errorf("call %d has invalid dependency", i+1)
				}
				deps = append(deps, dep)
			}
		}
		if nested, ok := obj["function"].(map[string]any); ok {
			obj = nested
		}
		name := ""
		for _, key := range []string{"name", "tool", "function"} {
			if v, ok := obj[key].(string); ok && v != "" {
				name = v
				break
			}
		}
		if name == "" {
			return nil, fmt.Errorf("call %d is missing a tool name", i+1)
		}
		args := map[string]any{}
		for _, key := range []string{"args", "arguments", "input", "parameters"} {
			v, exists := obj[key]
			if !exists {
				continue
			}
			if str, ok := v.(string); ok {
				if err := json.Unmarshal([]byte(str), &args); err != nil || args == nil {
					return nil, fmt.Errorf("call %d arguments must encode an object", i+1)
				}
			} else if m, ok := v.(map[string]any); ok {
				args = m
			} else {
				return nil, fmt.Errorf("call %d arguments must be an object", i+1)
			}
			break
		}
		calls = append(calls, ToolCall{ID: id, Name: name, Args: args, DependsOn: deps})
	}
	return calls, nil
}

// Repairs preserve string values; never invent missing arguments or braces.
func repairCallJSON(s string) string {
	var out strings.Builder
	inString, escape := false, false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if inString {
			if escape {
				out.WriteByte(c)
				escape = false
				continue
			}
			if c == '\\' {
				escape = true
				out.WriteByte(c)
				continue
			}
			if c == '"' {
				inString = false
			}
			if c < 0x20 {
				fmt.Fprintf(&out, `\u%04x`, c)
				continue
			}
		} else {
			if c == '"' {
				inString = true
			}
			if c == ',' {
				j := i + 1
				for j < len(s) && strings.ContainsRune(" \r\n\t", rune(s[j])) {
					j++
				}
				if j < len(s) && (s[j] == ']' || s[j] == '}') {
					continue
				}
			}
		}
		out.WriteByte(c)
	}
	return out.String()
}
func resolveBodies(value any, bodies map[string]string) error {
	replace := func(v any) (any, error) {
		if s, ok := v.(string); ok && strings.HasPrefix(s, "@@BODY:") {
			body, found := bodies[strings.TrimPrefix(s, "@@BODY:")]
			if !found {
				return nil, fmt.Errorf("missing body fence for %q", s)
			}
			return body, nil
		}
		return v, resolveBodies(v, bodies)
	}
	switch v := value.(type) {
	case map[string]any:
		for k, item := range v {
			replacement, err := replace(item)
			if err != nil {
				return err
			}
			v[k] = replacement
		}
	case []any:
		for i, item := range v {
			replacement, err := replace(item)
			if err != nil {
				return err
			}
			v[i] = replacement
		}
	}
	return nil
}

// BuildToolResult creates one result entry from a tool execution.
// content is the tool's output OR error message; isError says which one.
func BuildToolResult(callID, name, content string, isError bool) ToolResult {
	r := ToolResult{ID: callID, Name: name, Ok: !isError}
	if isError {
		r.Error = content
	} else {
		r.Output = content
	}
	return r
}

// BuildToolResultsMessage emits a single ```tool_results``` fenced JSON
// block containing every result in dispatch order. This goes back to the
// model as a user-role message so the model can react to all results in
// one read.
func BuildToolResultsMessage(results []ToolResult) string {
	b, err := json.MarshalIndent(results, "", "  ")
	if err != nil {
		return "```tool_results\n[]\n```"
	}
	return "```tool_results\n" + string(b) + "\n```"
}
