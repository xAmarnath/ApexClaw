package core

import "github.com/xAmarnath/gogram/telegram"

// Telegram represents link previews as media too. Only actual uploaded files
// belong in the attachment handler; URLs and their previews remain text.
func hasTelegramAttachment(m *telegram.NewMessage) bool {
	if m == nil || m.Message == nil {
		return false
	}
	switch m.Media().(type) {
	case *telegram.MessageMediaPhoto, *telegram.MessageMediaDocument:
		return true
	default:
		return false
	}
}
