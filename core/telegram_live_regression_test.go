package core

import (
	"testing"

	"github.com/xAmarnath/gogram/telegram"
)

func TestExistingTelegramReplyMatchesBotChatAndParent(t *testing.T) {
	const botID = 900
	peer := &telegram.PeerUser{UserID: 123}
	replies := []telegram.NewMessage{
		*guestTestMessage(peer, 456, 22, "other sender"),
		*guestTestMessage(&telegram.PeerUser{UserID: 999}, botID, 23, "other chat"),
		*guestTestMessage(peer, botID, 24, "different request"),
		*guestTestMessage(peer, botID, 25, "answer from another bot session"),
	}
	for i := range replies {
		replies[i].Message.ReplyTo = &telegram.MessageReplyHeaderObj{ReplyToMsgID: 21}
	}
	replies[2].Message.ReplyTo = &telegram.MessageReplyHeaderObj{ReplyToMsgID: 20}
	if got := findTelegramReply(replies, 123, 21, botID); got != 25 {
		t.Fatalf("matched message %d, want 25", got)
	}
	if got := findTelegramReply(replies[:3], 123, 21, botID); got != 0 {
		t.Fatalf("an unrelated reply suppressed the answer: %d", got)
	}
}

func TestPublicGuestGetsOneInlineMessageAndNoOwnerTools(t *testing.T) {
	fake := &scriptedModel{replies: []string{"ApexClaw live check."}}
	published, edited := 0, 0
	err := runPublicGuest("A test question", fake, func(text string) (func(string) error, error) {
		published++
		if text != "ApexClaw live check." {
			t.Fatalf("unexpected initial text: %q", text)
		}
		return func(string) error {
			edited++
			return nil
		}, nil
	})
	if err != nil || published != 1 || edited != 0 {
		t.Fatalf("published=%d edited=%d err=%v", published, edited, err)
	}
}
