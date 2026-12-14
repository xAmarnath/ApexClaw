package core

import (
	"fmt"
	"strings"
	"sync"

	"github.com/xAmarnath/gogram/telegram"
)

type telegramThreadRef struct {
	peer int64
	id   int32
}

type telegramThreadEvent struct {
	key          telegramThreadRef
	parent, root int32
	origin       telegramThreadRef
	sender       int64
	text         string
}

const observedTelegramLimit = 2048

var observedTelegram = struct {
	sync.RWMutex
	next   int
	events [observedTelegramLimit]telegramThreadEvent
}{}

func observeTelegramThread(m *telegram.NewMessage) {
	if m == nil || m.Message == nil || m.IsPrivate() {
		return
	}
	event := telegramThreadEvent{key: telegramThreadRef{m.ChannelID(), m.ID}}
	if h, ok := m.Message.ReplyTo.(*telegram.MessageReplyHeaderObj); ok && h.ReplyToPeerID == nil {
		event.parent, event.root = h.ReplyToMsgID, h.ReplyToTopID
	}
	if fwd := m.Message.FwdFrom; fwd != nil && fwd.ChannelPost > 0 {
		source, ok := fwd.FromID.(*telegram.PeerChannel)
		sender, senderOK := m.Message.FromID.(*telegram.PeerChannel)
		if ok && senderOK && source.ChannelID == sender.ChannelID && event.key.peer != -1000000000000-source.ChannelID {
			event.origin = telegramThreadRef{-1000000000000 - source.ChannelID, fwd.ChannelPost}
		}
	}
	if event.parent == 0 && event.root == 0 && event.origin.id == 0 {
		return
	}
	event.sender = m.SenderID()
	event.text = truncate(m.Text(), 500)
	if event.text == "" && m.IsMedia() {
		event.text = "[media]"
	}
	observedTelegram.Lock()
	observedTelegram.events[observedTelegram.next] = event
	observedTelegram.next = (observedTelegram.next + 1) % observedTelegramLimit
	observedTelegram.Unlock()
}

func observedTelegramRef(peer string, id int32) (telegramThreadRef, error) {
	if heartbeatTGClient == nil {
		return telegramThreadRef{}, fmt.Errorf("Telegram is not initialized")
	}
	resolved, err := heartbeatTGClient.ResolvePeer(peer)
	if err != nil {
		return telegramThreadRef{}, fmt.Errorf("resolve Telegram chat: %w", err)
	}
	switch p := resolved.(type) {
	case *telegram.InputPeerChannel:
		return telegramThreadRef{-1000000000000 - p.ChannelID, id}, nil
	case *telegram.InputPeerChat:
		return telegramThreadRef{-p.ChatID, id}, nil
	default:
		return telegramThreadRef{}, fmt.Errorf("observed threads are available in groups and channels")
	}
}

func observedDiscussion(post telegramThreadRef) (telegramThreadRef, bool) {
	for i := 1; i <= observedTelegramLimit; i++ {
		event := observedTelegram.events[(observedTelegram.next+observedTelegramLimit-i)%observedTelegramLimit]
		if event.origin == post {
			return event.key, true
		}
	}
	return telegramThreadRef{}, false
}

func telegramObservedCommentPeer(peer string, postID int32) (string, error) {
	post, err := observedTelegramRef(peer, postID)
	if err != nil {
		return "", err
	}
	observedTelegram.RLock()
	root, ok := observedDiscussion(post)
	observedTelegram.RUnlock()
	if !ok {
		return "", fmt.Errorf("the bot has not seen the post in its linked discussion group")
	}
	return fmt.Sprint(root.peer), nil
}

func telegramObservedThread(peer string, messageID int32, limit int, comments bool) string {
	root, err := observedTelegramRef(peer, messageID)
	if err != nil {
		return "Error: " + err.Error()
	}
	observedTelegram.RLock()
	defer observedTelegram.RUnlock()
	if comments {
		var ok bool
		root, ok = observedDiscussion(root)
		if !ok {
			return "No discussion post observed. The bot needs access to the linked discussion group and only sees updates Telegram delivers to it."
		}
	}
	var out strings.Builder
	seen := make(map[int32]bool, limit)
	for i := 1; i <= observedTelegramLimit && len(seen) < limit; i++ {
		event := observedTelegram.events[(observedTelegram.next+observedTelegramLimit-i)%observedTelegramLimit]
		if event.key.peer != root.peer || (event.parent != root.id && event.root != root.id) || seen[event.key.id] {
			continue
		}
		seen[event.key.id] = true
		fmt.Fprintf(&out, "Message %d (chat %d, sender %d): %s\n", event.key.id, event.key.peer, event.sender, event.text)
	}
	if len(seen) == 0 {
		return "No replies observed by the bot for that thread."
	}
	return "Recent messages observed by the bot (newest first; may be incomplete):\n" + out.String()
}
