package core

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"apexclaw/model"
	"apexclaw/tools"
	"github.com/xAmarnath/gogram/telegram"
)

func TestTelegramRoutesShareClaimAcrossRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "telegram.sqlite3")
	a, err := openTelegramIngress(path, 50)
	if err != nil {
		t.Fatal(err)
	}
	m := guestTestMessage(&telegram.PeerChannel{ChannelID: 7}, 123, 12, "hello")
	regular := &TelegramBot{ingress: a}
	if !regular.claimTelegramMessage(m, "text") {
		t.Fatal("first delivery was rejected")
	}
	if err := a.db.Close(); err != nil {
		t.Fatal(err)
	}

	b, err := openTelegramIngress(path, 50)
	if err != nil {
		t.Fatal(err)
	}
	defer b.db.Close()
	guest := &TelegramBot{ingress: b}
	if guest.claimTelegramMessage(m, "guest") {
		t.Fatal("guest route replayed the regular request")
	}
	next := guestTestMessage(&telegram.PeerChannel{ChannelID: 7}, 123, 13, "new question")
	if !guest.claimTelegramMessage(next, "guest") || guest.claimTelegramMessage(next, "text") {
		t.Fatal("guest-first routing did not hand out exactly one claim")
	}
	first, err := b.claim("expired", time.Now().Add(-25*time.Hour))
	if err != nil || !first {
		t.Fatal("could not create old claim", err)
	}
	first, err = b.claim("expired", time.Now())
	if err != nil || !first {
		t.Fatal("expired claim was not released", err)
	}
}

func TestTelegramBotOutputIsNotNewUserInput(t *testing.T) {
	const botID = 900
	for _, run := range []struct {
		label  string
		mutate func(*telegram.MessageObj)
	}{
		{"guest result sent on behalf of the owner", func(m *telegram.MessageObj) { m.GuestchatViaFrom = &telegram.PeerUser{UserID: 123} }},
		{"own inline result", func(m *telegram.MessageObj) { m.ViaBotID = botID }},
		{"own message with no cached sender", func(m *telegram.MessageObj) { m.FromID = &telegram.PeerUser{UserID: botID} }},
		{"outgoing update", func(m *telegram.MessageObj) { m.Out = true }},
	} {
		m := guestTestMessage(&telegram.PeerChannel{ChannelID: 9}, 123, 22, "looks like a user query")
		run.mutate(m.Message)
		if !isTelegramGeneratedMessage(m, botID) {
			t.Errorf("%s was accepted as new input", run.label)
		}
	}
	genuine := guestTestMessage(&telegram.PeerChannel{ChannelID: 9}, 123, 23, "what about this?")
	if isTelegramGeneratedMessage(genuine, botID) {
		t.Fatal("filtered a real user")
	}
}

func TestGuestTurnDoesNotSendAnAdditionalTelegramMessage(t *testing.T) {
	sent := false
	agent := testExecutor(&tools.ToolDef{
		Name: "tg_send_message", Execute: func(map[string]any) string { sent = true; return "Sent" },
	})
	const sender = "owner:guest:77"
	setTelegramContext(sender, map[string]any{"guest_chat": true})
	defer deleteTelegramContext(sender)
	results := agent.executeBatch(withTelegramDeliveries(context.Background()), sender,
		[]model.ToolCall{call("a", "tg_send_message", `{}`)}, nil)
	if sent || len(results) != 1 || results[0].Ok {
		t.Fatalf("guest request attempted a second delivery: %+v", results)
	}
}
