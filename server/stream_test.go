package server

import "testing"

func TestAgentStreamEvent(t *testing.T) {
	event := agentStreamEvent("__TOOL_RESULT:c1\x1fread <file>\x1ferr:missing__\n")
	if event["id"] != "c1" || event["name"] != "read <file>" || event["status"] != "err:missing" {
		t.Fatal(event)
	}
	event = agentStreamEvent("__COMMENTARY:Checking now__\n")
	if event["type"] != "commentary" || event["text"] != "Checking now" {
		t.Fatal(event)
	}
}
