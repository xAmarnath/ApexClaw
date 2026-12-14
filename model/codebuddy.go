package model

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"runtime"
	"strings"
)

func (c *Client) sendInternalCodeBuddy(ctx context.Context, messages []Message, files []*UpstreamFile) (Message, error) {
	ps := GetProviderSettings("codebuddy")
	a, err := codeBuddy.account(ctx, false)
	if err != nil {
		return Message{}, err
	}
	schemas, _ := ctx.Value(codeBuddyToolsKey{}).([]map[string]any)
	msgs := toOpenAIMessages(messages, collectImageURLs(messages, files), len(schemas) > 0)
	if len(schemas) > 0 {
		msgs = codeBuddyMessages(msgs)
	}
	// The upstream requires a leading system message, including for simple pings.
	if len(msgs) == 0 || msgs[0]["role"] != "system" {
		msgs = append([]map[string]any{{"role": "system", "content": "You are a helpful assistant."}}, msgs...)
	}
	for _, m := range msgs {
		if m["role"] == "assistant" {
			m["reasoning_content"] = ""
		}
	}
	body := map[string]any{"model": CodeBuddyModel, "messages": msgs, "max_tokens": ps.MaxTokens, "temperature": ps.Temperature, "top_p": ps.TopP, "stream": true, "stream_options": map[string]any{"include_usage": true}}
	if len(schemas) > 0 {
		body["tools"] = schemas
		body["tool_choice"] = "auto"
	}
	if ps.ReasoningEffort != "" {
		body["reasoning_effort"] = ps.ReasoningEffort
	}
	encoded, err := json.Marshal(body)
	if err != nil {
		return Message{}, err
	}
	for attempt := 0; attempt < 2; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, codeBuddy.base+"/v2/chat/completions", bytes.NewReader(encoded))
		if err != nil {
			return Message{}, err
		}
		req.Header = codeBuddyHeaders(a)
		codeBuddyChatHeaders(req.Header)
		resp, err := codeBuddy.http.Do(req)
		if err != nil {
			return Message{}, fmt.Errorf("CODEBUDDY: %w", err)
		}
		if resp.StatusCode == http.StatusUnauthorized && attempt == 0 {
			resp.Body.Close()
			a, err = codeBuddy.account(ctx, true)
			if err != nil {
				return Message{}, err
			}
			continue
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			return Message{}, fmt.Errorf("CODEBUDDY upstream %d", resp.StatusCode)
		}
		content, err := collectCodeBuddyStream(resp.Body)
		resp.Body.Close()
		return Message{Role: "assistant", Content: content}, err
	}
	return Message{}, fmt.Errorf("CODEBUDDY: authorization failed")
}

func codeBuddyChatHeaders(h http.Header) {
	h.Set("Accept", "text/event-stream")
	h.Set("X-IDE-Type", "CLI")
	h.Set("X-IDE-Name", "CLI")
	h.Set("X-IDE-Version", "2.109.2")
	h.Set("x-codebuddy-request", "1")
	h.Set("X-Agent-Intent", "craft")
	id := zaiHex32()
	h.Set("X-Conversation-ID", id[:8]+"-"+id[8:12]+"-"+id[12:16]+"-"+id[16:20]+"-"+id[20:])
	h.Set("X-Conversation-Request-ID", zaiHex32())
	h.Set("X-Conversation-Message-ID", zaiHex32())
	h.Set("X-Request-ID", zaiHex32())
	osName := "Linux"
	if runtime.GOOS == "windows" {
		osName = "Windows"
	} else if runtime.GOOS == "darwin" {
		osName = "macOS"
	}
	h.Set("x-stainless-os", osName)
	h.Set("x-stainless-arch", "x64")
	h.Set("x-stainless-lang", "js")
	h.Set("x-stainless-package-version", "5.10.1")
	h.Set("x-stainless-runtime", "node")
	h.Set("x-stainless-runtime-version", "v22.13.1")
	h.Set("x-stainless-retry-count", "0")
}

// An HTTP 200 or partial text is not sufficient: require completion metadata.
func collectCodeBuddyStream(r io.Reader) (string, error) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 4096), 4<<20)
	var result strings.Builder
	finish := ""
	calls := make(map[int]openAICall)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, ":") || strings.HasPrefix(line, "event:") {
			continue
		}
		if !strings.HasPrefix(line, "data:") {
			return "", fmt.Errorf("CODEBUDDY: expected a chat stream; sign-in or model access may be unavailable")
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "[DONE]" {
			break
		}
		var chunk struct {
			Code    json.RawMessage `json:"code"`
			Error   json.RawMessage `json:"error"`
			Choices []struct {
				Delta struct {
					Content   string `json:"content"`
					ToolCalls []struct {
						Index int `json:"index"`
						openAICall
					} `json:"tool_calls"`
				} `json:"delta"`
				FinishReason *string `json:"finish_reason"`
			} `json:"choices"`
		}
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			return "", fmt.Errorf("CODEBUDDY: malformed chat event")
		}
		if (len(chunk.Error) > 0 && string(chunk.Error) != "null") || (len(chunk.Code) > 0 && string(chunk.Code) != "0" && string(chunk.Code) != `"0"` && string(chunk.Code) != "null") {
			return "", fmt.Errorf("CODEBUDDY: upstream rejected the chat request")
		}
		if len(chunk.Choices) > 0 {
			result.WriteString(chunk.Choices[0].Delta.Content)
			for _, delta := range chunk.Choices[0].Delta.ToolCalls {
				if delta.Index < 0 || delta.Index >= 16 || (delta.Type != "" && delta.Type != "function") {
					return "", fmt.Errorf("CODEBUDDY: invalid tool call delta")
				}
				call := calls[delta.Index]
				if delta.ID != "" {
					if call.ID != "" && call.ID != delta.ID {
						return "", fmt.Errorf("CODEBUDDY: tool call ID changed")
					}
					call.ID = delta.ID
				}
				call.Function.Name += delta.Function.Name
				call.Function.Arguments += delta.Function.Arguments
				calls[delta.Index] = call
			}
			if reason := chunk.Choices[0].FinishReason; reason != nil && *reason != "" {
				if *reason != "stop" && *reason != "tool_calls" {
					return "", fmt.Errorf("CODEBUDDY: incomplete reply (%s)", *reason)
				}
				finish = *reason
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return "", err
	}
	if finish == "tool_calls" && len(calls) > 0 {
		return encodeCodeBuddyCalls(result.String(), calls)
	}
	if finish != "stop" || len(calls) > 0 || result.Len() == 0 {
		return "", fmt.Errorf("CODEBUDDY: incomplete or empty reply")
	}
	return result.String(), nil
}
