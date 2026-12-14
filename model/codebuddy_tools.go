package model

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

type openAIFunction struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type openAICall struct {
	ID       string         `json:"id"`
	Type     string         `json:"type"`
	Function openAIFunction `json:"function"`
}

type codeBuddyToolsKey struct{}

// WithCodeBuddyTools supplies schemas to the CodeBuddy adapter while leaving
// the shared agent transcript usable by providers that only accept text.
func WithCodeBuddyTools(ctx context.Context, schemas []map[string]any) context.Context {
	return context.WithValue(ctx, codeBuddyToolsKey{}, schemas)
}

func codeBuddyMessages(messages []map[string]any) []map[string]any {
	out := make([]map[string]any, 0, len(messages))
	for i := 0; i < len(messages); i++ {
		m := messages[i]
		if m["role"] != "assistant" || i+1 == len(messages) || messages[i+1]["role"] != "user" {
			out = append(out, m)
			continue
		}
		text, _ := m["content"].(string)
		result, _ := messages[i+1]["content"].(string)
		payload := strings.TrimSuffix(strings.TrimPrefix(result, "```tool_results\n"), "\n```")
		var results []ToolResult
		if result == payload || json.Unmarshal([]byte(payload), &results) != nil {
			out = append(out, m)
			continue
		}
		calls, prose, err := ParseToolCallsDetailed(text)
		if err != nil || len(calls) == 0 || len(calls) != len(results) {
			out = append(out, m)
			continue
		}
		native := make([]openAICall, len(calls))
		parts := make([]map[string]any, len(calls))
		matched := true
		for j, call := range calls {
			if call.ID != results[j].ID {
				matched = false
				break
			}
			native[j] = openAICall{ID: call.ID, Type: "function", Function: openAIFunction{Name: call.Name, Arguments: call.ArgsJSON}}
			data, _ := json.Marshal(results[j])
			parts[j] = map[string]any{"role": "tool", "tool_call_id": call.ID, "content": string(data)}
		}
		if !matched {
			out = append(out, m)
			continue
		}
		m["content"] = prose
		m["tool_calls"] = native
		out = append(out, m)
		out = append(out, parts...)
		i++
	}
	return out
}

func encodeCodeBuddyCalls(prose string, calls map[int]openAICall) (string, error) {
	batch := make([]map[string]any, len(calls))
	ids := make(map[string]bool, len(calls))
	for i := range batch {
		call := calls[i]
		var args map[string]any
		if call.ID == "" || ids[call.ID] || call.Function.Name == "" ||
			json.Unmarshal([]byte(call.Function.Arguments), &args) != nil || args == nil {
			return "", fmt.Errorf("CODEBUDDY: incomplete or invalid tool call at index %d", i)
		}
		ids[call.ID] = true
		batch[i] = map[string]any{"id": call.ID, "name": call.Function.Name, "args": json.RawMessage(call.Function.Arguments)}
	}
	body, err := json.Marshal(batch)
	if err != nil {
		return "", err
	}
	return prose + "\n```tool_calls\n" + string(body) + "\n```", nil
}
