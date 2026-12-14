package core

import (
	"html"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/xAmarnath/gogram/telegram"
)

func guestTestMessage(peer telegram.Peer, sender int64, id int32, text string) *telegram.NewMessage {
	return &telegram.NewMessage{ID: id, Message: &telegram.MessageObj{ID: id, PeerID: peer, FromID: &telegram.PeerUser{UserID: sender}, Message: text}}
}

func TestTelegramMentions(t *testing.T) {
	b := &TelegramBot{botUsername: "ApexClawBot"}
	for _, tc := range []struct {
		input, want  string
		alias, match bool
	}{
		{"@apex hi", "hi", true, true},
		{"@APEXCLAWBOT /status", "/status", true, true},
		{"question for @apex", "question for", true, true},
		{"(@apex) hello", "() hello", true, true},
		{"@apexclawbot_extra hi", "@apexclawbot_extra hi", true, false},
		{"person@apex hi", "person@apex hi", true, false},
		{"apex is a word", "apex is a word", true, false},
		{"@apex hi", "@apex hi", false, false},
		{"@apexclawbot hi", "hi", false, true},
		{"/status@apexclawbot", "/status@apexclawbot", true, false},
	} {
		got, match := b.stripBotMention(tc.input, tc.alias)
		if got != tc.want || match != tc.match {
			t.Errorf("%q: got %q/%t", tc.input, got, match)
		}
	}
	for _, input := range []string{"/status", "/STATUS@APEXCLAWBOT", "/status@apex"} {
		h, command := b.mentionedCommand(input)
		if h == nil || command != "/status" {
			t.Errorf("command %q not normalized", input)
		}
	}
	if h, _ := b.mentionedCommand("/status@otherbot"); h != nil {
		t.Fatal("accepted another bot's command")
	}
	if h, command := b.mentionedCommand("/addsudo 456"); h == nil || command != "/addsudo 456" {
		t.Fatal("lost command arguments")
	}
}

func TestGuestOwnerAuthorization(t *testing.T) {
	m := guestTestMessage(&telegram.PeerChannel{ChannelID: 7}, 123, 1, "")
	if user, ok := guestOwner(m, "123"); !ok || user != "123" {
		t.Fatal("owner without sender cache was rejected")
	}
	m.Sender = &telegram.UserObj{ID: 456}
	if _, ok := guestOwner(m, "123"); !ok {
		t.Fatal("cached sender overrode authoritative sender")
	}
	m.Message.FromID = &telegram.PeerChannel{ChannelID: 123}
	if _, ok := guestOwner(m, "123"); ok {
		t.Fatal("anonymous/channel sender authorized")
	}
	m.Message.FromID = &telegram.PeerUser{UserID: 456}
	if _, ok := guestOwner(m, "123"); ok {
		t.Fatal("non-owner authorized")
	}
	if _, ok := guestOwner(nil, "123"); ok {
		t.Fatal("nil sender authorized")
	}
	m.Message.FromID = nil
	m.Sender = &telegram.UserObj{ID: 123}
	if _, ok := guestOwner(m, "123"); ok {
		t.Fatal("a cached DM peer granted access to owner tools")
	}
}

func TestGuestReplyContextAndIsolation(t *testing.T) {
	m := guestTestMessage(&telegram.PeerChannel{ChannelID: 7}, 123, 2, "summarize")
	m.Message.ReplyTo = &telegram.MessageReplyHeaderObj{ReplyToMsgID: 1, QuoteText: "quoted fallback"}
	wrong := guestTestMessage(&telegram.PeerChat{ChatID: 7}, 456, 1, "wrong peer")
	longText := strings.Repeat("日本語 café ", 100)
	right := guestTestMessage(&telegram.PeerChannel{ChannelID: 7}, 456, 1, longText)
	g := &telegram.GuestChatQuery{Message: m, ReferenceMessages: []*telegram.NewMessage{nil, wrong, right}}
	ctx := buildGuestContext(g, "123") // No client: guest context must never fetch messages.
	if ctx["reply_text"] != strings.TrimSpace(longText) {
		t.Fatal("wrong or truncated reference")
	}
	if !strings.Contains(formatTGContext(ctx), strings.TrimSpace(longText)) {
		t.Fatal("formatted context truncated reply")
	}
	g.ReferenceMessages = []*telegram.NewMessage{wrong}
	if ctx := buildGuestContext(g, "123"); ctx["reply_text"] != "quoted fallback" {
		t.Fatal("missing quote fallback")
	}
	header := m.Message.ReplyTo.(*telegram.MessageReplyHeaderObj)
	header.ReplyToPeerID = &telegram.PeerChat{ChatID: 7}
	if ctx := buildGuestContext(g, "123"); ctx["reply_text"] != "wrong peer" {
		t.Fatal("explicit cross-peer reply not matched")
	}
	k1 := guestSessionKey(m, "123")
	m.Message.PeerID = &telegram.PeerChat{ChatID: 7}
	if k1 == guestSessionKey(m, "123") {
		t.Fatal("chat/channel histories collide")
	}
	k2 := guestSessionKey(m, "123")
	header.ForumTopic = true
	header.ReplyToTopID = 99
	if k2 == guestSessionKey(m, "123") {
		t.Fatal("topic histories collide")
	}
}

func TestGuestReplyUnicodeAndEscaping(t *testing.T) {
	input := "<b>Result</b> &lt;script&gt; &amp; " + strings.Repeat("𐐀日本", 2000)
	output := guestReplyHTML(input)
	plain := html.UnescapeString(output)
	if !utf8.ValidString(output) || len(utf16.Encode([]rune(plain))) > 4000 {
		t.Fatal("invalid or oversized Telegram output")
	}
	if strings.Contains(output, "<") || !strings.HasPrefix(plain, "Result <script> & ") {
		t.Fatal("unsafe escaping or lost text")
	}
	if guestReplyHTML("") != "Done." {
		t.Fatal("empty answer")
	}
}

func TestGuestDuplicateConcurrentAndExpiry(t *testing.T) {
	key := "guest:test:" + t.Name()
	var first atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 25; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if !alreadyHandledKey(key, time.Minute) {
				first.Add(1)
			}
		}()
	}
	wg.Wait()
	if first.Load() != 1 {
		t.Fatalf("accepted %d duplicate queries", first.Load())
	}
	recentlyHandled.Lock()
	recentlyHandled.ids[key] = time.Now().Add(-time.Second)
	recentlyHandled.Unlock()
	if alreadyHandledKey(key, time.Minute) {
		t.Fatal("expired query not evicted")
	}
}
