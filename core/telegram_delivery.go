package core

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"apexclaw/tools"

	"github.com/xAmarnath/gogram/telegram"
)

type telegramDeliveryKey struct{}

const telegramDeliveryEvent = "__TG_DELIVERED__"
const telegramOriginDelivery = "origin-delivered"

func withTelegramDeliveries(ctx context.Context) context.Context {
	return context.WithValue(ctx, telegramDeliveryKey{}, make(map[string]string))
}

func isTelegramAcknowledgment(text string) bool {
	normalized := strings.Trim(strings.ToLower(strings.TrimSpace(text)), ".! ")
	switch normalized {
	case "ok", "okay", "thanks", "thank you", "thanks bro", "thank you bro", "got it":
		return true
	default:
		return false
	}
}

func telegramDeliveryForRequest(senderID, name, argsJSON string) bool {
	data := getTelegramContext(senderID)
	source, ok := data["telegram_peer_id"].(int64)
	if !ok || source == 0 {
		return false
	}
	var args map[string]any
	if json.Unmarshal([]byte(argsJSON), &args) != nil || tools.String(args, "schedule_at") != "" {
		return false
	}
	if name == "tg_broadcast" {
		for _, target := range tools.List(args, "chat_ids") {
			if isTelegramOrigin(target, source, data) {
				return true
			}
		}
		return false
	}
	target := tools.String(args, "target")
	switch name {
	case "tg_reply_message":
		resolved, err := tools.TelegramReplyPeer(args, senderID)
		if err != nil {
			return false
		}
		target = resolved
	case "tg_forward":
		target = tools.String(args, "to_chat_id")
	}
	return isTelegramOrigin(target, source, data)
}

func isTelegramOrigin(target string, source int64, data map[string]any) bool {
	switch strings.ToLower(target) {
	case "", "current", "here", "this", "chat", "group":
		return true
	case "me", "sender", "self", "myself":
		target, _ = data["sender_id"].(string)
	case "them", "him", "her", "reply", "replied", "target":
		target, _ = data["reply_sender_id"].(string)
	}
	if target == "" {
		return false
	}
	if id, err := strconv.ParseInt(target, 10, 64); err == nil {
		chat, _ := data["telegram_id"].(int64)
		return id == source || id == chat
	}
	resolved, err := TGResolvePeer(target)
	if err != nil {
		return false
	}
	switch peer := resolved.(type) {
	case *telegram.InputPeerChannel:
		return source == -1000000000000-peer.ChannelID
	case *telegram.InputPeerChat:
		return source == -peer.ChatID
	case *telegram.InputPeerUser:
		return source == peer.UserID
	}
	return false
}

func (b *TelegramBot) dedupeTelegramCommand(handler func(*telegram.NewMessage) error) func(*telegram.NewMessage) error {
	return func(m *telegram.NewMessage) error {
		if isTelegramGeneratedMessage(m, b.botID) || !b.claimTelegramMessage(m, "command") {
			return nil
		}
		return handler(m)
	}
}

func telegramReplyRandomID(requestID string, chatID, replyID int64) int64 {
	sum := sha256.Sum256([]byte(fmt.Sprintf("apexclaw-reply:%d:%d:%s", chatID, replyID, requestID)))
	id := int64(binary.LittleEndian.Uint64(sum[:8]))
	if id == 0 {
		return 1
	}
	return id
}

// Telegram can deliver a request to more than one authorized bot session.
// Check nearby message IDs immediately before a regular reply so an answer
// already posted by another session is not followed by a second answer.
func (b *TelegramBot) existingTelegramReply(peer int64, parent int32) (int32, error) {
	if b.botID == 0 || parent <= 0 {
		return 0, nil
	}
	ids := make([]int32, 0, 24)
	for id := int64(parent) + 1; id <= int64(parent)+24 && id <= 2147483647; id++ {
		ids = append(ids, int32(id))
	}
	if len(ids) == 0 {
		return 0, nil
	}
	messages, err := b.client.GetMessages(peer, &telegram.SearchOption{IDs: ids})
	if err != nil {
		return 0, err
	}
	return findTelegramReply(messages, peer, parent, b.botID), nil
}

func findTelegramReply(messages []telegram.NewMessage, peer int64, parent int32, botID int64) int32 {
	for i := range messages {
		m := &messages[i]
		if m.Message == nil || m.ID <= parent || m.ChannelID() != peer || m.ReplyToMsgID() != parent {
			continue
		}
		from, _ := m.Message.FromID.(*telegram.PeerUser)
		if m.IsOutgoing() || (from != nil && from.UserID == botID) {
			return m.ID
		}
	}
	return 0
}
