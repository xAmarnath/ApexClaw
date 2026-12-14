package core

import (
	"context"
	"strings"
	"testing"

	"apexclaw/model"
	"apexclaw/tools"
)

func TestTelegramRepeatToolCallIsNotSentTwice(t *testing.T) {
	var sends int
	agent := testExecutor(&tools.ToolDef{
		Name:    "tg_send_message",
		Args:    []tools.ToolArg{{Name: "text", Type: tools.ArgString}, {Name: "target", Type: tools.ArgString}},
		Execute: func(map[string]any) string { sends++; return "Sent." },
	})
	sender := "delivery-test"
	setTelegramContext(sender, map[string]any{"telegram_id": int64(123), "telegram_peer_id": int64(-1000000000123)})
	defer deleteTelegramContext(sender)
	ctx := withTelegramDeliveries(context.Background())
	var events int
	onChunk := func(c string) {
		if strings.HasPrefix(c, telegramDeliveryEvent) {
			events++
		}
	}
	for _, tc := range []model.ToolCall{
		call("a", "tg_send_message", `{"target":"current","text":"Same answer"}`),
		call("b", "tg_send_message", `{"text":"Same answer","target":"current"}`),
		call("c", "tg_send_message", `{"target":"1234","text":"Same answer"}`),
		call("d", "tg_send_message", `{"target":"123","text":"An unnecessary follow-up"}`),
	} {
		result := agent.executeBatch(ctx, sender, []model.ToolCall{tc}, onChunk)
		if !result[0].Ok {
			t.Fatal(result)
		}
	}
	if sends != 2 || events != 1 {
		t.Fatalf("sends=%d and current-chat delivery events=%d; want 2 and 1", sends, events)
	}
}

func TestTelegramAcknowledgmentDoesNotDiscardInstructions(t *testing.T) {
	if !isTelegramAcknowledgment("Thanks bro!") || !isTelegramAcknowledgment("Okay.") ||
		isTelegramAcknowledgment("Okay, deploy the change.") || isTelegramAcknowledgment("Yes.") {
		t.Fatal("incorrect standalone acknowledgment classification")
	}
}
