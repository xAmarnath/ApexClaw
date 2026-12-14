package core

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"apexclaw/model"
	"apexclaw/tools"
)

// Concurrency is opt-in. New tools serialize until their side effects have
// been reviewed; Sequential remains an explicit override for registered tools.
var parallelReadTools = map[string]bool{
	"read_file": true, "read_tool_output": true, "grep_file": true,
	"list_dir": true, "search_files": true, "system_info": true,
	"process_list": true, "datetime": true, "web_fetch": true, "web_search": true, "tavily_search": true,
	"git_diff": true, "git_log": true, "git_show": true, "git_branch_list": true,
	"json_query": true, "dns_lookup": true, "arxiv_search": true, "hackernews_top": true,
}

func (s *AgentSession) executeBatch(ctx context.Context, senderID string, calls []model.ToolCall, onChunk func(string)) []model.ToolResult {
	results := make([]model.ToolResult, len(calls))
	defs := make([]*tools.ToolDef, len(calls))
	prepared := append([]model.ToolCall(nil), calls...)
	byID := map[string]int{}
	invalid := ""
	// Preflight the entire batch before the first side effect. This is validation,
	// not a transaction: runtime failures cannot roll back already completed work.
	for i, call := range prepared {
		def, ok := s.registry.Get(call.Name)
		if !ok {
			invalid = fmt.Sprintf("unknown tool %q", call.Name)
			break
		}
		if _, exists := byID[call.ID]; exists || call.ID == "" {
			invalid = "call IDs must be nonempty and unique"
			break
		}
		for _, dep := range call.DependsOn {
			if _, ok := byID[dep]; !ok {
				invalid = fmt.Sprintf("dependency %q must precede call %q", dep, call.ID)
				break
			}
		}
		if invalid != "" {
			break
		}
		var args map[string]any
		if err := json.Unmarshal([]byte(call.ArgsJSON), &args); err != nil || args == nil {
			invalid = fmt.Sprintf("%s arguments must be a JSON object", call.Name)
			break
		}
		if err := tools.ValidateArgs(def, args); err != nil {
			invalid = err.Error()
			break
		}
		data, err := json.Marshal(args)
		if err != nil {
			invalid = err.Error()
			break
		}
		prepared[i].ArgsJSON = string(data)
		defs[i] = def
		byID[call.ID] = i
	}
	if invalid != "" {
		for i, c := range calls {
			results[i] = model.BuildToolResult(c.ID, c.Name, "Error: batch validation failed: "+invalid+". No calls in this batch executed. Correct the batch and retry.", true)
		}
		return results
	}

	// Callbacks are serialized even while reads run concurrently.
	var callbackMu sync.Mutex
	emit := func(v string) {
		if onChunk != nil {
			callbackMu.Lock()
			defer callbackMu.Unlock()
			onChunk(v)
		}
	}
	dispatch := func(i int) {
		c := prepared[i]
		fail := func(reason string) {
			results[i] = model.BuildToolResult(c.ID, c.Name, "Error: "+reason, true)
		}
		if err := ctx.Err(); err != nil {
			fail("not executed: " + err.Error())
			return
		}
		if s.hasPendingFollowups() {
			fail("not executed: a new follow-up arrived; reconsider this step using the latest instruction")
			return
		}
		for _, dep := range c.DependsOn {
			if !results[byID[dep]].Ok {
				fail("not executed because dependency " + dep + " failed")
				return
			}
		}
		label := toolLabel(c.Name, c.ArgsJSON)
		if isTGSendTool(c.Name) {
			label = c.Name
		}
		autoProgress(senderID, c.Name, c.ArgsJSON, "running")
		emit(fmt.Sprintf("__TOOL_CALL:%s\x1f%s__\n", c.ID, label))
		s.mu.Lock()
		s.toolCallCount++
		s.mu.Unlock()
		var result string
		deliveries, _ := ctx.Value(telegramDeliveryKey{}).(map[string]string)
		signature := c.Name + "\x00" + c.ArgsJSON
		previous, repeated := "", false
		sameChat := false
		if deliveries != nil && isTGSendTool(c.Name) {
			context := getTelegramContext(senderID)
			if guest, _ := context["guest_chat"].(bool); guest || context["inline_query"] != nil {
				fail("this Telegram request already has an inline reply; return the answer normally")
				return
			}
			previous, repeated = deliveries[signature]
			sameChat = telegramDeliveryForRequest(senderID, c.Name, c.ArgsJSON)
			if prior, delivered := deliveries[telegramOriginDelivery]; sameChat && delivered {
				previous, repeated = prior, true
			}
		}
		if err := ctx.Err(); err != nil {
			fail("not executed: " + err.Error())
			emit(fmt.Sprintf("__TOOL_RESULT:%s\x1f%s\x1ferr__\n", c.ID, label))
			return
		}
		if repeated {
			result = "This request already delivered a Telegram response to that chat. Do not send another."
			if previous != "" {
				result += " " + previous
			}
		} else {
			result = s.executeTool(ctx, c.Name, c.ArgsJSON, senderID)
		}
		failed := isToolError(result)
		if !repeated && !failed && deliveries != nil && isTGSendTool(c.Name) {
			deliveries[signature] = result
			if sameChat {
				deliveries[telegramOriginDelivery] = result
				emit(telegramDeliveryEvent)
			}
		}
		results[i] = model.BuildToolResult(c.ID, c.Name, result, failed)
		status := "ok"
		if failed {
			autoProgress(senderID, c.Name, c.ArgsJSON, "failure")
			status = "err:" + truncStr(result, 120)
		}
		emit(fmt.Sprintf("__TOOL_RESULT:%s\x1f%s\x1f%s__\n", c.ID, label, status))
	}
	var wg sync.WaitGroup
	sem := make(chan struct{}, MaxParallelTools)
	for i, c := range prepared {
		parallel := parallelReadTools[c.Name] && !defs[i].Sequential && !defs[i].BlocksContext && len(c.DependsOn) == 0
		if !parallel {
			wg.Wait()
			dispatch(i)
			continue
		}
		select {
		case sem <- struct{}{}:
			wg.Add(1)
			go func(i int) { defer wg.Done(); defer func() { <-sem }(); dispatch(i) }(i)
		case <-ctx.Done():
			results[i] = model.BuildToolResult(c.ID, c.Name, "Error: not executed: "+ctx.Err().Error(), true)
		}
	}
	wg.Wait()
	return results
}

// Timed-out legacy tools may still complete in their own goroutine. Their
// result explicitly tells the model to inspect state before repeating actions.
func toolTimeoutMessage(name string, timeout any) string {
	return fmt.Sprintf("Error: tool %q exceeded %v timeout. Execution may still be running; inspect state before retrying to avoid duplicate effects.", strings.TrimSpace(name), timeout)
}
