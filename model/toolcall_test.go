package model

import (
	"strings"
	"testing"
)

func TestToolCallParsing(t *testing.T) {
	tests := []struct {
		name, input string
		want        int
		bad         bool
	}{
		{"ordinary JSON", "```json\n{\"answer\":42}\n```", 0, false},
		{"native function", `{"tool_calls":[{"id":"a","function":{"name":"read_file","arguments":"{\"path\":\"x\"}"}}]}`, 1, false},
		{"bare calls", `[{"name":"datetime","args":{}}]`, 1, false},
		{"trailing commas", "```tool_calls\n[{\"name\":\"x\",\"args\":{\"text\":\",}\",},},]\n```", 1, false},
		{"backticks in string", "```tool_calls\n[{\"name\":\"x\",\"args\":{\"text\":\"```\"}}]\n```", 1, false},
		{"truncated batch", "```tool_calls\n[{\"name\":\"x\",\"args\":{}},{\"name\":", 0, true},
		{"invalid arguments", "```tool_calls\n[{\"name\":\"x\",\"args\":\"oops\"}]\n```", 0, true},
		{"null arguments", "```tool_calls\n[{\"name\":\"x\",\"args\":null}]\n```", 0, true},
		{"incomplete body", "```tool_calls\n[{\"name\":\"x\",\"args\":{\"text\":\"@@BODY:b\"}}]\n```\n```body:b\npartial", 0, true},
		{"missing body", "```tool_calls\n[{\"name\":\"x\",\"args\":{\"text\":\"@@BODY:missing\"}}]\n```", 0, true},
		{"duplicate IDs", `[{"id":"a","name":"x","args":{}},{"id":"a","name":"y","args":{}}]`, 0, true},
		{"forward dependency", `[{"id":"a","name":"x","args":{},"depends_on":["b"]},{"id":"b","name":"y","args":{}}]`, 0, true},
		{"valid dependency", `[{"id":"a","name":"x","args":{}},{"id":"b","name":"y","args":{},"depends_on":["a"]}]`, 2, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			calls, _, err := ParseToolCallsDetailed(tt.input)
			if (err != nil) != tt.bad || len(calls) != tt.want {
				t.Fatalf("calls=%v err=%v", calls, err)
			}
		})
	}
}

func TestBodyPreservation(t *testing.T) {
	body := "  line one\n```go\nx := `literal`\n```\n\n  line two  "
	input := "Before\n```tool_calls\n[{\"name\":\"write_file\",\"args\":{\"content\":\"@@BODY:b\"}}]\n```\n````body:b\n" + body + "\n````\nAfter"
	calls, prose, err := ParseToolCallsDetailed(input)
	if err != nil || len(calls) != 1 {
		t.Fatal(calls, err)
	}
	if calls[0].Args["content"] != body {
		t.Fatalf("body changed: %q", calls[0].Args["content"])
	}
	if !strings.Contains(prose, "Before") || !strings.Contains(prose, "After") || strings.Contains(prose, "body:") {
		t.Fatal(prose)
	}
}

func TestRepairPreservesStrings(t *testing.T) {
	calls, _, err := ParseToolCallsDetailed("```tool_calls\n[{\"name\":\"x\",\"args\":{\"s\":\",} and ,] \\\"hi\\\"\",},},]\n```")
	if err != nil {
		t.Fatal(err)
	}
	if calls[0].Args["s"] != `,} and ,] "hi"` {
		t.Fatal(calls[0].Args)
	}
}
