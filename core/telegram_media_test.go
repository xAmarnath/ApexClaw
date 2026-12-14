package core

import (
	"github.com/xAmarnath/gogram/telegram"
	"testing"
)

func TestLinkPreviewsRouteAsText(t *testing.T) {
	for _, tc := range []struct {
		name       string
		media      telegram.MessageMedia
		attachment bool
	}{
		{"plain URL", nil, false},
		{"URL preview", &telegram.MessageMediaWebPage{}, false},
		{"empty media", &telegram.MessageMediaEmpty{}, false},
		{"photo", &telegram.MessageMediaPhoto{}, true},
		{"uploaded PDF", &telegram.MessageMediaDocument{}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := &telegram.NewMessage{Message: &telegram.MessageObj{Message: "@apex https://rssb.rajasthan.gov.in/storage/answerkey_item/1747054492.pdf dl and send", Media: tc.media}}
			if got := hasTelegramAttachment(m); got != tc.attachment {
				t.Fatalf("attachment=%v, want %v", got, tc.attachment)
			}
		})
	}
}
