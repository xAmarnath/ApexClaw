package model

import (
	"encoding/json"
	"encoding/xml"
	"fmt"
	"regexp"
	"strings"
)

// DeepSeek sometimes emits its native protocol despite the JSON instructions.
// Only tag headers are XML: parameter bodies can contain literal shell/code.
var dsmlPrefix = regexp.MustCompile(`<[/]?[｜|]+DSML`)
var dsmlTag = regexp.MustCompile(`^<(/?)[｜|]+DSML[｜|]+\s+(calls|invoke|parameter)\b([^>]*)>`)
var dsmlParameterEnd = regexp.MustCompile(`</[｜|]+DSML[｜|]+\s+parameter\s*>`)

func ParseToolCallsDetailed(text string) ([]ToolCall, string, error) {
	// A native call may also arrive inside the requested tool_calls fence.
	for _, f := range callFences(text) {
		if strings.EqualFold(f.kind, "tool_calls") && wrappedCallPrefix.MatchString(f.body) && strings.HasPrefix(strings.TrimSpace(f.body), "<") {
			if !f.closed {
				return nil, "", fmt.Errorf("incomplete tool-call wrapper fence")
			}
			return ParseToolCallsDetailed(text[:f.start] + "```xml\n" + f.body + "\n```\n" + text[f.end:])
		}
		if strings.EqualFold(f.kind, "tool_calls") && dsmlPrefix.MatchString(strings.TrimSpace(f.body)) && strings.HasPrefix(strings.TrimSpace(f.body), "<") {
			if !f.closed {
				return nil, "", fmt.Errorf("incomplete DSML fence")
			}
			text = text[:f.start] + "```dsml\n" + f.body + "\n```\n" + text[f.end:]
			return ParseToolCallsDetailed(text)
		}
	}
	calls, prose, err := parseJSONToolCalls(text)
	if len(calls) > 0 || err != nil {
		// Markers inside JSON arguments or body fences remain ordinary data.
		if err == nil && (dsmlPrefix.MatchString(prose) || wrappedCallPrefix.MatchString(prose)) {
			return nil, "", fmt.Errorf("mixed DSML and JSON tool calls; use one complete format")
		}
		return calls, prose, err
	}
	xmlAt, dsmlAt := wrappedCallPrefix.FindStringIndex(text), dsmlPrefix.FindStringIndex(text)
	if xmlAt != nil && (dsmlAt == nil || xmlAt[0] < dsmlAt[0]) {
		return parseWrappedCalls(text)
	}
	if !dsmlPrefix.MatchString(text) {
		return nil, text, nil
	}
	return parseDSMLCalls(text)
}

type dsmlHeader struct {
	kind  string
	close bool
	attrs map[string]string
}

func readDSMLHeader(s string) (dsmlHeader, int, error) {
	m := dsmlTag.FindStringSubmatch(s)
	if m == nil {
		return dsmlHeader{}, 0, fmt.Errorf("incomplete or invalid DSML tag")
	}
	h := dsmlHeader{kind: m[2], close: m[1] != "", attrs: map[string]string{}}
	if h.close {
		if strings.TrimSpace(m[3]) != "" {
			return h, 0, fmt.Errorf("invalid DSML closing tag")
		}
		return h, len(m[0]), nil
	}
	decoder := xml.NewDecoder(strings.NewReader("<tag" + m[3] + ">"))
	token, err := decoder.Token()
	if err != nil {
		return h, 0, fmt.Errorf("invalid DSML attributes: %w", err)
	}
	start, ok := token.(xml.StartElement)
	if !ok {
		return h, 0, fmt.Errorf("invalid DSML header")
	}
	for _, a := range start.Attr {
		if a.Name.Space != "" {
			return h, 0, fmt.Errorf("invalid DSML attribute namespace")
		}
		if _, exists := h.attrs[a.Name.Local]; exists {
			return h, 0, fmt.Errorf("duplicate DSML attribute %q", a.Name.Local)
		}
		allowed := h.kind == "invoke" && a.Name.Local == "name" || h.kind == "parameter" && (a.Name.Local == "name" || a.Name.Local == "string")
		if !allowed {
			return h, 0, fmt.Errorf("unknown DSML attribute %q", a.Name.Local)
		}
		h.attrs[a.Name.Local] = a.Value
	}
	return h, len(m[0]), nil
}

func parseDSMLCalls(text string) ([]ToolCall, string, error) {
	// Unwrap a complete protocol fence. Incomplete fences must be repaired.
	for _, f := range callFences(text) {
		if !dsmlPrefix.MatchString(f.body) {
			continue
		}
		if !f.closed {
			return nil, "", fmt.Errorf("incomplete DSML fence")
		}
		kind := strings.ToLower(f.kind)
		if kind != "" && kind != "xml" && kind != "dsml" && kind != "tool_calls" {
			return nil, "", fmt.Errorf("DSML in an ambiguous code fence; re-emit tool calls")
		}
		text = text[:f.start] + f.body + text[f.end:]
		return parseDSMLCalls(text)
	}
	var wire []map[string]any
	var prose strings.Builder
	for {
		loc := dsmlPrefix.FindStringIndex(text)
		if loc == nil {
			prose.WriteString(text)
			break
		}
		prose.WriteString(text[:loc[0]])
		text = text[loc[0]:]
		h, n, err := readDSMLHeader(text)
		if err != nil {
			return nil, "", err
		}
		if h.close || h.kind != "calls" {
			return nil, "", fmt.Errorf("expected DSML calls wrapper")
		}
		text = text[n:]
		batchSize := 0
		for {
			text = strings.TrimLeft(text, " \t\r\n")
			h, n, err = readDSMLHeader(text)
			if err != nil {
				return nil, "", err
			}
			text = text[n:]
			if h.close && h.kind == "calls" {
				break
			}
			if h.close || h.kind != "invoke" || strings.TrimSpace(h.attrs["name"]) == "" {
				return nil, "", fmt.Errorf("expected named DSML invoke")
			}
			name, args := h.attrs["name"], map[string]any{}
			for {
				text = strings.TrimLeft(text, " \t\r\n")
				h, n, err = readDSMLHeader(text)
				if err != nil {
					return nil, "", err
				}
				text = text[n:]
				if h.close && h.kind == "invoke" {
					break
				}
				key, typed := h.attrs["name"], h.attrs["string"]
				if h.close || h.kind != "parameter" || strings.TrimSpace(key) == "" || (typed != "true" && typed != "false") {
					return nil, "", fmt.Errorf("expected named DSML parameter with string=true or false")
				}
				if _, exists := args[key]; exists {
					return nil, "", fmt.Errorf("duplicate DSML parameter %q", key)
				}
				end := dsmlParameterEnd.FindStringIndex(text)
				if end == nil {
					return nil, "", fmt.Errorf("incomplete DSML parameter %q", key)
				}
				body := text[:end[0]]
				if dsmlPrefix.MatchString(body) {
					return nil, "", fmt.Errorf("nested DSML marker in parameter %q; use JSON to encode literal markers", key)
				}
				if typed == "true" {
					args[key] = body
				} else {
					var value any
					if err := json.Unmarshal([]byte(body), &value); err != nil {
						return nil, "", fmt.Errorf("invalid JSON value for DSML parameter %q", key)
					}
					args[key] = value
				}
				text = text[end[1]:]
			}
			wire = append(wire, map[string]any{"name": name, "args": args})
			batchSize++
			if len(wire) > 16 {
				return nil, "", fmt.Errorf("maximum is 16 tool calls per batch")
			}
		}
		if batchSize == 0 {
			return nil, "", fmt.Errorf("empty DSML calls batch")
		}
	}
	encoded, err := json.Marshal(wire)
	if err != nil {
		return nil, "", err
	}
	calls, _, err := parseJSONToolCalls(string(encoded))
	if err != nil {
		return nil, "", err
	}
	if wrappedCallPrefix.MatchString(prose.String()) {
		return nil, "", fmt.Errorf("mixed tool-call protocols")
	}
	return calls, strings.TrimSpace(prose.String()), nil
}
