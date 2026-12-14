package core

import (
	"testing"

	"github.com/xAmarnath/gogram/telegram"
)

func TestTelegramPendingFileWaitsForLaterInstruction(t *testing.T) {
	var pending telegramPendingFiles
	file := &telegram.NewMessage{ID: 8}
	pending.remember(12, file)
	pending.remember(12, &telegram.NewMessage{ID: 7})
	pending.forget(12, 7)
	if telegramCanUsePendingFile("Hi!") || telegramCanUsePendingFile("/status") || !telegramCanUsePendingFile("Summarize it") {
		t.Fatal("unexpected classification of attachment follow-up")
	}
	if pending.take(13, 9) != nil || pending.take(12, 7) != nil {
		t.Fatal("a different chat or earlier message consumed the pending upload")
	}
	if pending.take(12, 9) != file || pending.take(12, 10) != nil {
		t.Fatal("the latest upload was not consumed exactly once")
	}
}
