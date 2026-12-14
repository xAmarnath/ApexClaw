package core

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestGuestBotAPIRepliesInPlaceEvenIfDMIDMatchesRegularMessage(t *testing.T) {
	var msg botAPIGuestMessage
	if err := json.Unmarshal([]byte(`{"message_id":25,"guest_query_id":"guest-query","chat":{"id":123,"type":"private"},"from":{"id":456},"text":"@ClawRzBot hi"}`), &msg); err != nil {
		t.Fatal(err)
	}
	packed := msg.telegramMessage()
	if !packed.IsPrivate() || guestSender(packed) != "456" {
		t.Fatal("guest sender was confused with the DM ID")
	}
	b := &TelegramBot{botUsername: "ClawRzBot", botID: 900}
	if !b.claimTelegramMessage(packed, "regular-test") {
		t.Fatal("could not claim regular message")
	}
	claims := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		claims++
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		if claims == 1 {
			if r.URL.Path != "/answerGuestQuery" || body["guest_query_id"] != "guest-query" {
				t.Errorf("wrong post: %v", body)
			}
			_, _ = w.Write([]byte(`{"ok":true,"result":{"inline_message_id":"inline-1"}}`))
		} else {
			if r.URL.Path != "/editMessageText" || body["inline_message_id"] != "inline-1" || body["text"] != "Done." {
				t.Errorf("wrong edit: %v", body)
			}
			_, _ = w.Write([]byte(`{"ok":true,"result":true}`))
		}
	}))
	defer server.Close()
	api := guestBotAPI{base: server.URL, client: server.Client()}
	edit, err := api.post(msg.Query)("Thinking…")
	if err != nil {
		t.Fatal(err)
	}
	if err := edit("Done."); err != nil {
		t.Fatal(err)
	}
	if claims != 2 {
		t.Fatalf("expected one post and one edit, got %d requests", claims)
	}
}
