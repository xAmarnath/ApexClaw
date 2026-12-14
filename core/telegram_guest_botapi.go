package core

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"time"

	"github.com/xAmarnath/gogram/telegram"
)

type botAPIGuestMessage struct {
	ID      int32  `json:"message_id"`
	Date    int64  `json:"date"`
	Query   string `json:"guest_query_id"`
	Text    string `json:"text"`
	Caption string `json:"caption"`
	Chat    struct {
		ID   int64  `json:"id"`
		Type string `json:"type"`
	} `json:"chat"`
	From struct {
		ID  int64 `json:"id"`
		Bot bool  `json:"is_bot"`
	} `json:"from"`
	Reply *botAPIGuestMessage `json:"reply_to_message"`
}

func (m *botAPIGuestMessage) telegramMessage() *telegram.NewMessage {
	var peer telegram.Peer
	switch m.Chat.Type {
	case "private":
		peer = &telegram.PeerUser{UserID: m.Chat.ID}
	case "group":
		peer = &telegram.PeerChat{ChatID: -m.Chat.ID}
	case "supergroup", "channel":
		peer = &telegram.PeerChannel{ChannelID: -1000000000000 - m.Chat.ID}
	default:
		return nil
	}
	msg := &telegram.MessageObj{ID: m.ID, PeerID: peer, Message: m.Text}
	if msg.Message == "" {
		msg.Message = m.Caption
	}
	if m.From.ID > 0 {
		msg.FromID = &telegram.PeerUser{UserID: m.From.ID}
	}
	if m.Reply != nil {
		msg.ReplyTo = &telegram.MessageReplyHeaderObj{ReplyToMsgID: m.Reply.ID}
	}
	return &telegram.NewMessage{ID: m.ID, Message: msg}
}

type guestBotAPI struct {
	base   string
	client *http.Client
}

func (a guestBotAPI) call(ctx context.Context, method string, request any, result any) error {
	data, err := json.Marshal(request)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.base+"/"+method, bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("invalid Telegram request")
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := a.client.Do(req)
	if err != nil {
		// net/url errors can include the token-bearing URL.
		return fmt.Errorf("Telegram %s request failed", method)
	}
	defer resp.Body.Close()
	var envelope struct {
		OK     bool            `json:"ok"`
		Result json.RawMessage `json:"result"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&envelope); err != nil {
		return fmt.Errorf("Telegram %s returned invalid JSON (HTTP %d)", method, resp.StatusCode)
	}
	if !envelope.OK {
		return fmt.Errorf("Telegram %s rejected the request (HTTP %d)", method, resp.StatusCode)
	}
	if result != nil {
		return json.Unmarshal(envelope.Result, result)
	}
	return nil
}

func (a guestBotAPI) post(query string) guestPost {
	return func(text string) (func(string) error, error) {
		var receipt struct {
			ID string `json:"inline_message_id"`
		}
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		err := a.call(ctx, "answerGuestQuery", map[string]any{"guest_query_id": query, "result": map[string]any{
			"type": "article", "id": "apexclaw", "title": "ApexClaw", "input_message_content": map[string]any{
				"message_text": guestReplyHTML(text), "parse_mode": "HTML",
			},
		}}, &receipt)
		if err != nil {
			return nil, err
		}
		if receipt.ID == "" {
			return nil, fmt.Errorf("Telegram returned no inline message ID")
		}
		return func(reply string) error {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			return a.call(ctx, "editMessageText", map[string]any{"inline_message_id": receipt.ID, "text": guestReplyHTML(reply), "parse_mode": "HTML"}, nil)
		}, nil
	}
}

func (b *TelegramBot) pollGuestBotAPI() {
	api := guestBotAPI{base: "https://api.telegram.org/bot" + Cfg.TelegramBotToken, client: &http.Client{
		Timeout: 32 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
	var offset int64
	workers := make(chan struct{}, 8)
	log.Print("[TG] guest Bot API polling enabled")
	for {
		var updates []struct {
			ID    int64               `json:"update_id"`
			Guest *botAPIGuestMessage `json:"guest_message"`
		}
		err := api.call(context.Background(), "getUpdates", map[string]any{"offset": offset, "timeout": 23, "allowed_updates": []string{"guest_message"}}, &updates)
		if err != nil {
			log.Printf("[TG] guest polling: %v", err)
			time.Sleep(5 * time.Second)
			continue
		}
		for _, update := range updates {
			if update.ID >= offset {
				offset = update.ID + 1
			}
			m := update.Guest
			if m == nil || m.Query == "" || m.From.Bot || m.Date < time.Now().Add(-time.Minute).Unix() {
				continue
			}
			msg := m.telegramMessage()
			if msg == nil {
				continue
			}
			guest := &telegram.GuestChatQuery{QueryID: update.ID, Message: msg}
			if m.Reply != nil {
				if ref := m.Reply.telegramMessage(); ref != nil {
					guest.ReferenceMessages = []*telegram.NewMessage{ref}
				}
			}
			select {
			case workers <- struct{}{}:
				go func() {
					defer func() { <-workers }()
					if err := b.handleGuestRequest(guest, fmt.Sprintf("botapi-guest:%d", update.ID), api.post(m.Query)); err != nil {
						log.Printf("[TG] guest Bot API update %d: %v", update.ID, err)
					}
				}()
			default:
				// Claim before replying so a repeated update can't publish twice.
				if b.claimTelegramEvent(fmt.Sprintf("botapi-guest:%d", update.ID)) {
					_, _ = api.post(m.Query)("I’m busy right now. Try again in a moment.")
				}
			}
		}
	}
}
