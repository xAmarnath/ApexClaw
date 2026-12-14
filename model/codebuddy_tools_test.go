package model

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestCodeBuddyNativeToolRoundTrip(t *testing.T) {
	stream := strings.Join([]string{
		`data: {"choices":[{"delta":{"content":"Checking."}}]}`,
		`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"cb_1","type":"function","function":{"name":"lookup","arguments":"{\"city\":\""}}]}}]}`,
		`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"Pune\"}"}}]},"finish_reason":"tool_calls"}]}`,
		"data: [DONE]",
	}, "\n")
	response, err := collectCodeBuddyStream(strings.NewReader(stream))
	if err != nil {
		t.Fatal(err)
	}
	calls, commentary, err := ParseToolCallsDetailed(response)
	if err != nil || len(calls) != 1 || calls[0].ID != "cb_1" || calls[0].Args["city"] != "Pune" || commentary != "Checking." {
		t.Fatalf("unexpected native call: %#v %q %v", calls, commentary, err)
	}
	results := BuildToolResultsMessage([]ToolResult{{ID: "cb_1", Name: "lookup", Ok: true, Output: "Found."}})
	messages := []Message{{Role: "user", Content: "Look up Pune."}, {Role: "assistant", Content: response}, {Role: "user", Content: results}}
	wire := codeBuddyMessages(toOpenAIMessages(messages, []string{"https://example.invalid/image.png"}, true))
	if len(wire) != 3 || wire[2]["role"] != "tool" || wire[2]["tool_call_id"] != "cb_1" || wire[1]["content"] != "Checking." {
		t.Fatalf("unexpected tool history: %#v", wire)
	}
	if _, ok := wire[0]["content"].([]map[string]any); !ok {
		t.Fatal("image did not stay on the user message")
	}
	callsOnWire, ok := wire[1]["tool_calls"].([]openAICall)
	if !ok || len(callsOnWire) != 1 || callsOnWire[0].Function.Name != "lookup" {
		t.Fatalf("missing structured assistant call: %#v", wire[1])
	}
	var result ToolResult
	if err := json.Unmarshal([]byte(wire[2]["content"].(string)), &result); err != nil || result.Output != "Found." {
		t.Fatalf("wrong tool result: %#v, %v", result, err)
	}
}

func TestCodeBuddyRejectsIncompleteNativeCall(t *testing.T) {
	stream := `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"cb_1","function":{"name":"lookup","arguments":"{"}}]},"finish_reason":"tool_calls"}]}`
	if _, err := collectCodeBuddyStream(strings.NewReader(stream)); err == nil {
		t.Fatal("accepted invalid function arguments")
	}
}
