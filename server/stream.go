package server

import "strings"

func agentStreamEvent(chunk string) map[string]string {
	if raw, ok := strings.CutPrefix(chunk, "__QUEUED:"); ok {
		return map[string]string{"type": "queued", "position": strings.TrimSuffix(raw, "__\n")}
	}
	if chunk == "__DEQUEUED__\n" {
		return map[string]string{"type": "started"}
	}
	for _, kind := range []string{"tool_call", "tool_result"} {
		prefix := "__" + strings.ToUpper(kind) + ":"
		if raw, ok := strings.CutPrefix(chunk, prefix); ok {
			parts := strings.SplitN(strings.TrimSuffix(raw, "__\n"), "\x1f", 3)
			event := map[string]string{"type": kind, "id": parts[0], "name": parts[0]}
			if len(parts) > 1 {
				event["name"] = parts[1]
			}
			if len(parts) > 2 {
				event["status"] = parts[2]
			}
			return event
		}
	}
	if raw, ok := strings.CutPrefix(chunk, "__COMMENTARY:"); ok {
		return map[string]string{"type": "commentary", "text": strings.TrimSuffix(raw, "__\n")}
	}
	return map[string]string{"type": "chunk", "chunk": chunk}
}
