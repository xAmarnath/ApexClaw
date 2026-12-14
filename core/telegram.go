package core

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"apexclaw/model"
	"apexclaw/tools"

	"github.com/joho/godotenv"
	"github.com/xAmarnath/gogram/telegram"
)

type TelegramBot struct {
	client       *telegram.Client
	botUsername  string
	botID        int64
	ingress      *telegramIngress
	pendingFiles telegramPendingFiles
	activeTasks  sync.Map
}

var (
	ctxMu  sync.Mutex
	msgCtx = make(map[string]map[string]any)

	inlineQueryMu sync.Mutex
	inlineQueries = make(map[string]string) // shortID -> full query text

)

func setTelegramContext(userID string, ctx map[string]any) {
	ctxMu.Lock()
	msgCtx[userID] = ctx
	ctxMu.Unlock()
}

func deleteTelegramContext(userID string) {
	ctxMu.Lock()
	delete(msgCtx, userID)
	ctxMu.Unlock()
}

func getTelegramContext(userID string) map[string]any {
	ctxMu.Lock()
	defer ctxMu.Unlock()
	if ctx, ok := msgCtx[userID]; ok {
		return ctx
	}
	return nil
}

// formatTGContext returns a structured "[TG Context: ...]" line prepended to
// every user message that hits the agent. It surfaces everything the model
// might need to act without extra tool calls — chat id, msg id, group id,
// FULL replied-message text, replied sender display name, replied media kind,
// downloaded file path, and (for images) whether the image was already
// auto-attached to the ZAI session for vision.
func formatTGContext(ctx map[string]any) string {
	if len(ctx) == 0 {
		return ""
	}

	header := "TG Context"
	if v, ok := ctx["platform"]; ok && v == "whatsapp" {
		header = "WA Context"
	}

	var sb strings.Builder
	sb.WriteString("[" + header + "]\n")

	emit := func(k string, v any) {
		fmt.Fprintf(&sb, "- %s: %v\n", k, v)
	}
	emitQ := func(k string, v any) {
		// Quoted form for free-form text values (with newline-flattening)
		s := fmt.Sprintf("%v", v)
		s = strings.ReplaceAll(s, "\n", " ⏎ ")
		fmt.Fprintf(&sb, "- %s: %q\n", k, s)
	}

	if v, ok := ctx["sender_id"]; ok {
		emit("sender_id", v)
	}
	if v, ok := ctx["sender_name"]; ok {
		emit("sender_name", v)
	}
	if v, ok := ctx["sender_username"]; ok {
		emit("sender_username", "@"+fmt.Sprintf("%v", v))
	}
	if v, ok := ctx["telegram_id"]; ok {
		emit("chat_id", v)
	}
	if v, ok := ctx["group_id"]; ok {
		emit("group_id", v)
	}
	if v, ok := ctx["chat_type"]; ok {
		emit("chat_type", v)
	}
	if v, ok := ctx["msg_id"]; ok {
		emit("msg_id", v)
	}
	if v, ok := ctx["callback_data"]; ok {
		emit("callback_data", v)
	}

	// Inbound file (user attached a file to THIS message)
	if v, ok := ctx["file_name"]; ok {
		emit("file_name", v)
	}
	if v, ok := ctx["file_path"]; ok {
		emit("file_path", v)
	}

	// Replied-to message context (the meat — what makes "edit this", "what's
	// in this", "summarise that link", etc. work without tool round-trips).
	if v, ok := ctx["reply_id"]; ok {
		emit("reply_id", v)
	}
	if v, ok := ctx["reply_sender_name"]; ok {
		emit("reply_sender_name", v)
	}
	if v, ok := ctx["reply_sender_username"]; ok {
		emit("reply_sender_username", "@"+fmt.Sprintf("%v", v))
	}
	if v, ok := ctx["reply_sender_id"]; ok {
		emit("reply_sender_id", v)
	}
	if v, ok := ctx["reply_sender_is_bot"]; ok && v == true {
		emit("reply_sender_is_bot", true)
	}
	if v, ok := ctx["reply_text"]; ok && v != "" {
		emitQ("reply_text", v)
	}
	if v, ok := ctx["reply_quote"]; ok && v != "" {
		emitQ("reply_quote", v)
	}
	if v, ok := ctx["reply_media_type"]; ok {
		emit("reply_media_type", v)
	}
	if v, ok := ctx["reply_filename"]; ok {
		emit("reply_filename", v)
	}
	if v, ok := ctx["reply_file_path"]; ok {
		emit("reply_file_path", v)
	}
	if v, ok := ctx["reply_image_attached"]; ok && v == true {
		emit("reply_image_attached", "true (image is already loaded into your vision context — you can describe/edit it directly without uploading again)")
	}

	return strings.TrimRight(sb.String(), "\n")
}

// buildMsgContext resolves reply metadata in chats the bot can access.
func buildMsgContext(m *telegram.NewMessage, userID string, extras map[string]any) map[string]any {
	var reply *telegram.NewMessage
	if m.IsReply() {
		reply, _ = m.GetReplyMessage()
	}
	return buildMessageContext(m, userID, extras, reply)
}

// buildMessageContext never fetches messages, so guest queries can supply their references.
func buildMessageContext(m *telegram.NewMessage, userID string, extras map[string]any, reply *telegram.NewMessage) map[string]any {
	ctx := map[string]any{
		"sender_id":        userID,
		"telegram_id":      m.ChatID(),
		"telegram_peer_id": m.ChannelID(),
		"msg_id":           int64(m.ID),
		"is_private_chat":  m.IsPrivate(),
		"chat_type":        "private",
	}
	if !m.IsPrivate() {
		ctx["chat_type"] = "group/channel"
		ctx["group_id"] = m.ChatID()
	}
	if me := m.Sender; me != nil {
		if me.Username != "" {
			ctx["sender_username"] = me.Username
		}
		nm := strings.TrimSpace(me.FirstName + " " + me.LastName)
		if nm != "" {
			ctx["sender_name"] = nm
		}
	}

	if m.IsReply() {
		ctx["reply_id"] = int64(m.ReplyToMsgID())
		if r := reply; r != nil && r.Message != nil {
			ctx["reply_sender_id"] = fmt.Sprintf("%d", r.SenderID())
			if rs := r.Sender; rs != nil {
				if rs.Username != "" {
					ctx["reply_sender_username"] = rs.Username
				}
				nm := strings.TrimSpace(rs.FirstName + " " + rs.LastName)
				if nm != "" {
					ctx["reply_sender_name"] = nm
				}
				ctx["reply_sender_is_bot"] = rs.Bot
			}

			if txt := strings.TrimSpace(r.Text()); txt != "" {
				ctx["reply_text"] = txt
				ctx["reply_has_text"] = true
			}

			if hasTelegramAttachment(r) {
				ctx["reply_has_file"] = true
				ctx["replied_id"] = int64(r.ID)
				if r.File != nil && r.File.Name != "" {
					ctx["reply_filename"] = r.File.Name
				}
				ctx["reply_media_type"] = mediaKind(r)
			}
		}
	}

	if topic, ok := m.TopicID(); ok {
		ctx["topic_id"] = topic
	}
	maps.Copy(ctx, extras)
	return ctx
}

// mediaKind returns a short label for the media type on a message, used to
// teach the model what kind of attachment the user replied to.
func mediaKind(m *telegram.NewMessage) string {
	switch {
	case m.Photo() != nil:
		return "photo"
	case m.Video() != nil:
		return "video"
	case m.Voice() != nil:
		return "voice"
	case m.Audio() != nil:
		return "audio"
	case m.Sticker() != nil:
		return "sticker"
	case m.Document() != nil:
		return "document"
	case m.Animation() != nil:
		return "animation"
	}
	return "file"
}

func NewTelegramBot() (*TelegramBot, error) {
	if Cfg.TelegramAPIID == 0 || Cfg.TelegramAPIHash == "" || Cfg.TelegramBotToken == "" {
		return nil, fmt.Errorf("telegram not configured")
	}
	telegramSession := ""
	if ingress := os.Getenv("APEXCLAW_TELEGRAM_INGRESS_DB"); ingress != "" {
		fingerprint := sha256.Sum256([]byte(Cfg.TelegramBotToken))
		telegramSession = filepath.Join(filepath.Dir(ingress), fmt.Sprintf("telegram-%x.session", fingerprint[:8]))
	}
	client, err := telegram.NewClient(telegram.ClientConfig{
		Session: telegramSession,
		AppID:   int32(Cfg.TelegramAPIID),
		AppHash: Cfg.TelegramAPIHash,
	})
	if err != nil {
		return nil, fmt.Errorf("gogram init: %w", err)
	}
	return &TelegramBot{client: client}, nil
}

func (b *TelegramBot) Start() error {
	log.Printf("[TG] connecting bot...")
	if err := b.client.LoginBot(Cfg.TelegramBotToken); err != nil {
		return fmt.Errorf("bot login: %w", err)
	}
	me, _ := b.client.GetMe()
	if me != nil {
		log.Printf("[TG] logged in as @%s (%d), guest_mode=%t", me.Username, me.ID, me.BotGuestchat)
		b.botUsername = me.Username
		b.botID = me.ID
	}
	if path := os.Getenv("APEXCLAW_TELEGRAM_INGRESS_DB"); path != "" {
		if b.botID == 0 {
			return fmt.Errorf("Telegram bot identity unavailable")
		}
		ingress, err := openTelegramIngress(path, b.botID)
		if err != nil {
			return fmt.Errorf("open Telegram ingress store: %w", err)
		}
		b.ingress = ingress
	}

	StartHeartbeat(b.client)

	b.client.OnCommand("start", b.dedupeTelegramCommand(b.handleStart))
	b.client.OnCommand("reset", b.dedupeTelegramCommand(b.handleReset))
	b.client.OnCommand("status", b.dedupeTelegramCommand(b.handleStatus))
	b.client.OnCommand("parallel", b.handleParallel)
	b.client.OnCommand("queue", b.dedupeTelegramCommand(b.handleQueue))
	b.client.OnCommand("cancel", b.dedupeTelegramCommand(b.handleCancel))
	b.client.OnCommand("clearqueue", b.dedupeTelegramCommand(b.handleClearQueue))
	b.client.OnCommand("skills", b.dedupeTelegramCommand(b.handleSkills))
	b.client.OnCommand("tasks", b.dedupeTelegramCommand(b.handleTasks))
	b.client.OnCommand("tools", b.dedupeTelegramCommand(b.handleTools))
	b.client.OnCommand("addsudo", b.dedupeTelegramCommand(b.handleAddSudo))
	b.client.OnCommand("rmsudo", b.dedupeTelegramCommand(b.handleRmSudo))
	b.client.OnCommand("listsudo", b.dedupeTelegramCommand(b.handleListSudo))
	b.client.OnCommand("settings", b.dedupeTelegramCommand(b.handleSettings))

	b.client.On(telegram.OnMessage, func(m *telegram.NewMessage) error {
		observeTelegramThread(m)
		if isTelegramGeneratedMessage(m, b.botID) {
			return nil
		}
		if hasTelegramAttachment(m) {
			return nil
		}
		text := m.Text()
		if text == "" || strings.HasPrefix(text, "/") {
			return nil
		}
		return b.handleText(m, text)
	})

	b.client.On(telegram.OnMessage, func(m *telegram.NewMessage) error {
		if isTelegramGeneratedMessage(m, b.botID) {
			return nil
		}
		if !hasTelegramAttachment(m) {
			return nil
		}
		if m.Voice() != nil || m.Audio() != nil {
			return b.handleVoice(m)
		}
		return b.handleFile(m)
	}, telegram.HasMedia)

	b.client.OnInlineQuery(string(telegram.OnInline), func(iq *telegram.InlineQuery) error {
		userID := strconv.FormatInt(iq.SenderID, 10)
		if !IsSudo(userID) {
			builder := iq.Builder()
			builder.Article(
				"Ask ApexClaw",
				"You are not authorized to use this bot.",
				"To run your own bot, see the <a href=\"https://github.com/xAmarnath/ApexClaw#quick-start\">ApexClaw setup guide</a>.",
				&telegram.ArticleOptions{ID: "unauthorized", ReplyMarkup: telegram.NewKeyboard().AddRow(telegram.Button.Data("[unauthorized]", "[unauthorized]")).Build()},
			)
			_, err := iq.Answer(builder.Results(), &telegram.InlineSendOptions{CacheTime: 0})
			return err
		}
		query := strings.TrimSpace(iq.Query)
		if query == "" {
			return nil
		}
		shortID := fmt.Sprintf("%d_%d", iq.SenderID, iq.QueryID)
		inlineQueryMu.Lock()
		inlineQueries[shortID] = query
		inlineQueryMu.Unlock()

		builder := iq.Builder()
		builder.Article(
			"Ask ApexClaw",
			query,
			"[processing]",
			&telegram.ArticleOptions{ID: shortID, ReplyMarkup: telegram.NewKeyboard().AddRow(telegram.Button.Data("[PROCESSING]", "[PROCESSING]")).Build()},
		)
		_, err := iq.Answer(builder.Results(), &telegram.InlineSendOptions{CacheTime: 0})
		return err
	})

	b.client.OnChosenInline(func(is *telegram.InlineSend) error {
		userID := strconv.FormatInt(is.SenderID, 10)
		if !IsSudo(userID) {
			return nil
		}
		shortID := is.ID
		inlineQueryMu.Lock()
		query := inlineQueries[shortID]
		delete(inlineQueries, shortID)
		inlineQueryMu.Unlock()
		if query == "" {
			return nil
		}
		log.Printf("[TG] inline send from %s: %q", userID, truncate(query, 80))

		ctx := map[string]any{
			"sender_id":       userID,
			"telegram_id":     is.ChatID(),
			"msg_id":          int64(is.MessageID()),
			"is_private_chat": true,
			"chat_type":       "private",
			"inline_query":    query,
		}
		requestID := fmt.Sprintf("%s:%d:%d", userID, is.ChatID(), is.MessageID())
		setTelegramContext(requestID, ctx)
		defer deleteTelegramContext(requestID)
		ctxPrefix := formatTGContext(ctx)
		fullMsg := query
		if ctxPrefix != "" {
			fullMsg = ctxPrefix + "\n" + query
		}

		timeoutCtx, cancel := context.WithCancel(context.Background())
		defer cancel()

		session := GetOrCreateAgentSession(telegramSessionKey(userID, is.ChatID()))

		result, err := session.runTelegramInput(timeoutCtx, requestID, fullMsg, nil, nil)
		if err != nil {
			log.Printf("[TG] inline agent error for %s: %v", userID, err)
			is.Edit("Error: Something went wrong processing your query.")
			return nil
		}

		result = cleanResultForTelegram(result)
		if result == "" {
			result = "Done."
		}
		_, err = is.Edit(telegramPlain(guestReplyHTML(result)), &telegram.SendOptions{ParseMode: "none"})
		return nil
	})

	b.client.On(telegram.OnCallback, func(c *telegram.CallbackQuery) error {
		if c.Sender == nil {
			return nil
		}
		userID := strconv.FormatInt(c.SenderID, 10)
		if !IsSudo(userID) {
			c.Answer("Access denied", &telegram.CallbackOptions{Alert: true})
			return nil
		}

		if token, ok := strings.CutPrefix(c.DataString(), "task:cancel:"); ok {
			b.cancelTelegramTask(c, userID, token)
			return nil
		}

		if strings.EqualFold(c.DataString(), "[PROCESSING]") {
			c.Answer("Please wait for the previous request to complete.", &telegram.CallbackOptions{Alert: true})
			return nil
		}

		if !b.claimTelegramEvent(fmt.Sprintf("callback:%d", c.QueryID)) {
			return nil
		}
		callbackData := c.DataString()
		log.Printf("[TG] callback from %s: %q", userID, callbackData)

		// Handle /settings inline UI
		if after, ok := strings.CutPrefix(callbackData, "__SET:"); ok {
			b.handleSettingsCallbackData(c, after)
			return nil
		}

		// Handle max-iterations continue/stop buttons
		if callbackData == "__MAX_ITER_STOP__" {
			c.Edit("🛑 Stopped.", &telegram.SendOptions{ParseMode: telegram.HTML})
			c.Answer("Stopped.")
			return nil
		}
		if callbackData == "__MAX_ITER_CONTINUE__" {
			if !b.claimTelegramEvent(fmt.Sprintf("continue:%d:%d", c.ChatID, c.MessageID)) {
				c.Answer("This request already resumed.")
				return nil
			}
			c.Edit("Continuing...", &telegram.SendOptions{ParseMode: telegram.HTML})
			c.Answer("Resuming...")
			session := GetOrCreateAgentSession(telegramSessionKey(userID, c.ChatID))
			requestID := fmt.Sprintf("%s:continue:%d", userID, c.QueryID)
			onChunk, _, done := b.newStreamHandler(c.ChatID, int64(c.MessageID), requestID, session)
			cbCtx, cancel := context.WithCancel(context.Background())
			defer cancel()
			result, err := session.runTelegramTurn(cbCtx, requestID, "Please continue from where you left off and complete the task.", nil, onChunk, func(string) bool { return false })
			finishTelegramTurn(onChunk, done, result, err)
			return nil
		}

		ctx := map[string]any{
			"sender_id":       userID,
			"telegram_id":     c.ChatID,
			"msg_id":          int64(c.MessageID),
			"callback_data":   callbackData,
			"is_private_chat": c.IsPrivate(),
			"chat_type":       "private",
		}
		if !c.IsPrivate() {
			ctx["chat_type"] = "group/channel"
			ctx["group_id"] = c.ChatID
		}
		requestID := fmt.Sprintf("%s:callback:%d", userID, c.QueryID)
		ctx["telegram_peer_id"] = (&telegram.NewMessage{Message: &telegram.MessageObj{PeerID: c.Peer}}).ChannelID()
		setTelegramContext(requestID, ctx)
		defer deleteTelegramContext(requestID)
		cbCtxPrefix := formatTGContext(ctx)
		cbMsg := fmt.Sprintf("[Button clicked: %s]", callbackData)
		if cbCtxPrefix != "" {
			cbMsg = cbCtxPrefix + "\n" + cbMsg
		}

		session := GetOrCreateAgentSession(telegramSessionKey(userID, c.ChatID))
		onChunk, _, done := b.newStreamHandler(c.ChatID, int64(c.MessageID), requestID, session)
		cbCtx, cancel := context.WithCancel(context.Background())
		defer cancel()
		result, err := session.runTelegramInput(cbCtx, requestID, cbMsg, nil, onChunk)
		finishTelegramTurn(onChunk, done, result, err)
		return nil
	})

	// Guest DMs contain peers the bot cannot resolve. Use the update payload
	// directly instead of the normal message packer, which looks up users.
	if os.Getenv("APEXCLAW_GUEST_BOT_API") == "true" {
		go b.pollGuestBotAPI()
	} else {
		b.client.OnRaw(&telegram.UpdateBotGuestChatQuery{}, func(update telegram.Update, client *telegram.Client) error {
			guest, ok := update.(*telegram.UpdateBotGuestChatQuery)
			if !ok {
				return nil
			}
			return b.handleGuestChat(telegramGuestFromUpdate(client, guest))
		})
	}

	return nil
}

var (
	echoOpenerRe = regexp.MustCompile(`(?i)^\s*apexclaw\s*:\s*`)
)

var recentlyHandled = struct {
	sync.Mutex
	ids map[string]time.Time
}{ids: make(map[string]time.Time)}

const recentlyHandledMaxSize = 5000

func alreadyHandledKey(key string, ttl time.Duration) bool {
	recentlyHandled.Lock()
	defer recentlyHandled.Unlock()
	now := time.Now()
	for k, t := range recentlyHandled.ids {
		if !now.Before(t) {
			delete(recentlyHandled.ids, k)
		}
	}
	if len(recentlyHandled.ids) > recentlyHandledMaxSize {
		type kv struct {
			k string
			t time.Time
		}
		all := make([]kv, 0, len(recentlyHandled.ids))
		for k, t := range recentlyHandled.ids {
			all = append(all, kv{k, t})
		}
		slices.SortFunc(all, func(a, b kv) int { return a.t.Compare(b.t) })
		drop := len(all) / 4
		for i := 0; i < drop; i++ {
			delete(recentlyHandled.ids, all[i].k)
		}
	}
	if _, ok := recentlyHandled.ids[key]; ok {
		return true
	}
	recentlyHandled.ids[key] = now.Add(ttl)
	return false
}

func looksLikeBotEcho(text string) bool {
	t := strings.TrimSpace(text)
	if t == "" {
		return false
	}
	return echoOpenerRe.MatchString(t)
}

func (b *TelegramBot) handleText(m *telegram.NewMessage, text string) error {
	return b.handleTextRequest(m, text, false)
}

func (b *TelegramBot) handleTextRequest(m *telegram.NewMessage, text string, parallel bool) error {
	userID := strconv.FormatInt(m.SenderID(), 10)
	if !IsSudo(userID) {
		return nil
	}

	if !m.IsPrivate() && !parallel {
		mentioned := b.isBotMentioned(text)
		if !mentioned && m.IsReply() {
			if b.isReplyToBot(m) {
				mentioned = true
			}
		}
		if !mentioned {
			return nil
		}
	}

	var mentioned bool
	text, mentioned = b.stripBotMention(text, true)
	if mentioned {
		if handler, command := b.mentionedCommand(text); handler != nil {
			copyMsg, copyBody := *m, *m.Message
			copyBody.Message = command
			copyBody.Entities = nil
			copyMsg.Message = &copyBody
			if strings.Fields(command)[0] == "/parallel" {
				return handler(&copyMsg)
			}
			return b.dedupeTelegramCommand(handler)(&copyMsg)
		}
		if text == "" {
			if !b.claimTelegramMessage(m, "mention") {
				return nil
			}
			_, err := m.Reply("Send a question after the mention, or use /status.")
			return err
		}
	}

	if !parallel && isTelegramAcknowledgment(text) {
		return nil
	}
	if looksLikeBotEcho(text) {
		log.Printf("[TG] ignoring message that appears to be a quote of bot output: %q", truncate(text, 80))
		return nil
	}

	if !b.claimTelegramMessage(m, "text") {
		return nil
	}

	log.Printf("[TG] msg from %s (chat %d, msg %d)", userID, m.ChatID(), m.ID)
	requestID := fmt.Sprintf("%s:%d:%d", userID, m.ChatID(), m.ID)
	msgCtxData := b.taskInputContext(m, userID, nil)

	timeoutCtx, cancel := context.WithCancel(context.Background())
	defer cancel()

	session := GetOrCreateAgentSession(telegramMessageSessionKey(userID, m))
	if parallel {
		session = NewAgentSession(GlobalRegistry, Cfg.DefaultModel, "telegram")
	}
	var attachments []model.ZAIFile
	msgCtxData["explicit_followup"] = hasTelegramFollowupPrefix(text)

	var media *telegram.NewMessage
	if msgCtxData["reply_has_file"] == true {
		media, _ = m.GetReplyMessage()
	} else if m.IsPrivate() && !m.IsReply() && !parallel && telegramCanUsePendingFile(text) {
		media = b.pendingFiles.take(m.ChatID(), m.ID)
	}
	if media != nil {
		if m.IsPrivate() && m.IsReply() {
			b.pendingFiles.forget(m.ChatID(), media.ID)
		}
		dir, err := os.MkdirTemp("", "apexclaw-telegram-")
		if err != nil {
			b.safeSendText(m.ChatID(), int64(m.ID), "I couldn't prepare the attachment. Please resend it and try again.")
			return nil
		}
		defer os.RemoveAll(dir)
		name := "attachment"
		if media.File != nil && media.File.Name != "" {
			name = filepath.Base(strings.ReplaceAll(media.File.Name, "\\", "/"))
			if !filepath.IsLocal(name) || name == "." {
				name = "attachment"
			}
		}
		path, err := media.Download(&telegram.DownloadOptions{FileName: filepath.Join(dir, name)})
		if err != nil || path == "" {
			log.Printf("[TG] requested attachment download failed chat=%d msg=%d: %v", m.ChatID(), media.ID, err)
			b.safeSendText(m.ChatID(), int64(m.ID), "I couldn't download that attachment. Please resend it with your instructions in the caption.")
			return nil
		}
		if m.IsReply() {
			msgCtxData["reply_file_path"] = path
		} else {
			msgCtxData["file_path"], msgCtxData["file_name"] = path, name
		}
		if isImageFile(path) {
			upCtx, upCancel := context.WithTimeout(timeoutCtx, 30*time.Second)
			zf, err := model.ZAIUpload(upCtx, path)
			upCancel()
			if err == nil && zf != nil {
				attachments = append(attachments, *zf)
				if m.IsReply() {
					msgCtxData["reply_image_attached"] = true
				}
			} else if err != nil {
				log.Printf("[TG] attachment image upload failed: %v", err)
			}
		}
	}

	setTelegramContext(requestID, msgCtxData)
	defer deleteTelegramContext(requestID)

	ctxPrefix := formatTGContext(msgCtxData)
	if ctxPrefix != "" {
		text = ctxPrefix + "\n" + text
	}

	onChunk, _, done := b.newStreamHandler(m.ChannelID(), int64(m.ID), requestID, session)
	result, err := session.runTelegramInput(timeoutCtx, requestID, text, attachments, onChunk)

	finishTelegramTurn(onChunk, done, result, err)
	return nil
}

func telegramStepLimitButtons() *telegram.ReplyInlineMarkup {
	kb := telegram.NewKeyboard()
	kb.AddRow(
		telegram.KeyboardInlineButton{Text: "Continue", Type: &telegram.InlineButtonTypeCallback{Data: []byte("__MAX_ITER_CONTINUE__")}, Style: &telegram.KeyboardButtonStyle{BgSuccess: true}},
		telegram.KeyboardInlineButton{Text: "Stop", Type: &telegram.InlineButtonTypeCallback{Data: []byte("__MAX_ITER_STOP__")}, Style: &telegram.KeyboardButtonStyle{BgDanger: true}},
	)
	return kb.Build()
}

func (b *TelegramBot) handleVoice(m *telegram.NewMessage) error {
	userID := strconv.FormatInt(m.SenderID(), 10)
	if !IsSudo(userID) {
		return nil
	}
	if !m.IsPrivate() && !b.isBotMentioned(m.Text()) && !b.isReplyToBot(m) {
		return nil
	}
	if !b.claimTelegramMessage(m, "voice") {
		return nil
	}

	log.Printf("[TG] voice from %s (chat %d)", userID, m.ChatID())
	b.sendTyping(m)

	audioPath, err := m.Download()
	if err != nil {
		log.Printf("[TG] voice download error: %v", err)
		_, _ = m.Reply("Error: Failed to download voice message.")
		return nil
	}
	defer os.Remove(audioPath)

	transcribed, err := transcribeAudio(audioPath)
	if err != nil {
		log.Printf("[TG] transcription error: %v", err)
		_, _ = m.Reply("Error: Could not transcribe voice message. Try typing your message.")
		return nil
	}

	log.Printf("[TG] transcribed: %q", transcribed)
	voiceMsgCtx := b.taskInputContext(m, userID, map[string]any{"explicit_followup": hasTelegramFollowupPrefix(transcribed)})
	requestID := fmt.Sprintf("%s:%d:%d", userID, m.ChatID(), m.ID)
	setTelegramContext(requestID, voiceMsgCtx)
	defer deleteTelegramContext(requestID)
	voiceCtxPrefix := formatTGContext(voiceMsgCtx)
	if voiceCtxPrefix != "" {
		transcribed = voiceCtxPrefix + "\n" + transcribed
	}

	timeoutCtx, cancel := context.WithCancel(context.Background())
	defer cancel()

	session := GetOrCreateAgentSession(telegramMessageSessionKey(userID, m))
	onChunk, _, done := b.newStreamHandler(m.ChannelID(), int64(m.ID), requestID, session)
	result, err := session.runTelegramInput(timeoutCtx, requestID, transcribed, nil, onChunk)
	finishTelegramTurn(onChunk, done, result, err)
	return nil
}

func (b *TelegramBot) handleFile(m *telegram.NewMessage) error {
	userID := strconv.FormatInt(m.SenderID(), 10)
	if !IsSudo(userID) {
		return nil
	}
	if !m.IsPrivate() && !b.isBotMentioned(m.Text()) && !b.isReplyToBot(m) {
		return nil
	}
	if !b.claimTelegramMessage(m, "file") {
		return nil
	}

	caption, _ := b.stripBotMention(m.Text(), true)
	if strings.TrimSpace(caption) == "" && m.IsPrivate() {
		b.pendingFiles.remember(m.ChatID(), m)
		return nil
	}

	fileName := "attachment"
	if m.File != nil && m.File.Name != "" {
		fileName = m.File.Name
	}
	b.sendTyping(m)

	filePath, err := m.Download()
	if err != nil {
		log.Printf("[TG] attachment download failed chat=%d msg=%d: %v", m.ChatID(), m.ID, err)
		b.safeSendText(m.ChatID(), int64(m.ID), "I couldn't download that attachment from Telegram. Please resend it or share its download link.")
		return nil
	}
	defer os.Remove(filePath)

	if caption == "" {
		caption = fmt.Sprintf("Process this file: %s", fileName)
	}

	fileMsgCtx := b.taskInputContext(m, userID, map[string]any{
		"file_name":         fileName,
		"file_path":         filePath,
		"explicit_followup": hasTelegramFollowupPrefix(caption),
	})
	requestID := fmt.Sprintf("%s:%d:%d", userID, m.ChatID(), m.ID)
	setTelegramContext(requestID, fileMsgCtx)
	defer deleteTelegramContext(requestID)
	fileCtxPrefix := formatTGContext(fileMsgCtx)
	if fileCtxPrefix != "" {
		caption = fileCtxPrefix + "\n" + caption
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	session := GetOrCreateAgentSession(telegramMessageSessionKey(userID, m))

	var attachments []model.ZAIFile
	if isImageFile(filePath) {
		upCtx, upCancel := context.WithTimeout(ctx, 30*time.Second)
		zf, uerr := model.ZAIUpload(upCtx, filePath)
		upCancel()
		if uerr == nil && zf != nil {
			attachments = append(attachments, *zf)
			log.Printf("[TG] attached %s to zai session (file_id=%s)", fileName, zf.FileID)
		} else if uerr != nil {
			log.Printf("[TG] zai upload failed for %s: %v", fileName, uerr)
		}
	}

	onChunk, _, done := b.newStreamHandler(m.ChannelID(), int64(m.ID), requestID, session)
	result, err := session.runTelegramInput(ctx, requestID, caption, attachments, onChunk)
	finishTelegramTurn(onChunk, done, result, err)
	return nil
}

func isImageFile(path string) bool {
	ext := strings.ToLower(filepath.Ext(path))
	switch ext {
	case ".jpg", ".jpeg", ".png", ".gif", ".webp", ".bmp":
		return true
	}
	return false
}

func friendlyErrorMessage(err error) string {
	if err == nil {
		return "Something went wrong. Please try again."
	}
	s := strings.ToLower(err.Error())
	switch {
	case strings.Contains(s, "zai: content blocked"):
		return "⚠️ The AI service rejected this content (safety filter). Try rephrasing."
	case strings.Contains(s, "zai: empty response"):
		return "⚠️ The AI returned an empty response — the conversation has been reset. Try again."
	case strings.Contains(s, "zai: unauthorized"):
		return "⚠️ The AI session expired. Try again."
	case strings.Contains(s, "upstream 429"):
		return "⚠️ Rate-limited by the AI service. Wait a few seconds and retry."
	case strings.Contains(s, "upstream 5"):
		return "⚠️ The AI service is having issues. Try again in a moment."
	case strings.Contains(s, "context deadline exceeded"), strings.Contains(s, "timeout"):
		return "⏱️ The request timed out. Try a shorter prompt or retry."
	case strings.Contains(s, "max_iterations"):
		return "⚠️ Hit the iteration limit. The task may need to be broken down."
	}
	return "Something went wrong. Please try again."
}

func cleanResultForTelegram(result string) string {
	for {
		start := strings.Index(result, "\x00PROGRESS:")
		if start == -1 {
			break
		}
		end := strings.Index(result[start+1:], "\x00")
		if end == -1 {
			result = result[:start]
			break
		}
		result = result[:start] + result[start+1+end+1:]
	}
	result = reMermaidBlock.ReplaceAllString(result, "")
	result = reCitationMarker.ReplaceAllString(result, "")
	result = reEmoji.ReplaceAllString(result, "")

	return strings.TrimSpace(result)
}

var (
	reMermaidBlock   = regexp.MustCompile(`(?s)` + "```" + `(?:mermaid|timeline|gantt|sequenceDiagram|flowchart|graph|classDiagram|stateDiagram|erDiagram|journey|pie|gitGraph)\b.*?` + "```")
	reCitationMarker = regexp.MustCompile(`【[^】]*】`)
	reEmoji          = regexp.MustCompile(`[\x{1F000}-\x{1FFFF}\x{2600}-\x{27BF}\x{2300}-\x{23FF}\x{2700}-\x{27BF}\x{1F300}-\x{1F9FF}\x{1FA00}-\x{1FAFF}\x{2B00}-\x{2BFF}\x{25A0}-\x{25FF}\x{2190}-\x{21FF}\x{FE0F}]`)
	reMdBoldStar     = regexp.MustCompile(`(?s)\*\*(.*?)\*\*`)
	reMdBoldUnder    = regexp.MustCompile(`(?s)__(.*?)__`)
	reMdItalicStar   = regexp.MustCompile(`(?s)\*(.*?)\*`)
	reMdHeading      = regexp.MustCompile(`(?m)^#+\s+(.*)$`)
	reMdLink         = regexp.MustCompile(`(?:\[([^\]]+)\])\(([^)]+)\)`)
)

func (b *TelegramBot) safeSend(m *telegram.NewMessage, text string) {
	b.safeSendText(m.ChatID(), int64(m.ID), text)
}

func (b *TelegramBot) sendTyping(m *telegram.NewMessage) {
	b.client.SendAction(m.ChatID(), "typing")
}

func (b *TelegramBot) safeSendText(chatID int64, replyToMsgID int64, text string) {
	if strings.TrimSpace(text) == "" {
		return
	}
	if _, err := sendTelegramText(b.client, chatID, text, &telegram.SendOptions{ReplyID: int32(replyToMsgID)}); err != nil {
		log.Printf("[TG] reply delivery failed: %v", err)
	}
}

// isTGSendTool returns true for tool names that directly deliver a message to
// the Telegram chat. When one of these succeeds, the agent's final text
// response is suppressed to prevent a redundant second message.
var tgSendTools = map[string]bool{
	"tg_send_message":         true,
	"tg_send_file":            true,
	"tg_send_photo":           true,
	"tg_send_photo_url":       true,
	"tg_send_album":           true,
	"tg_broadcast":            true,
	"tg_send_message_buttons": true,
	"tg_send_location":        true,
	"tg_send_rich":            true,
	"tg_reply_message":        true,
	"tg_forward":              true,
}

func isTGSendTool(label string) bool {
	// label may be "tool_name" or "tool_name(args...)" — check prefix
	for name := range tgSendTools {
		if label == name || strings.HasPrefix(label, name+"(") {
			return true
		}
	}
	return false
}

// The status message becomes the first part of the final reply. If a tool
// already delivered the answer, remove the status instead.
func (b *TelegramBot) newStreamHandler(chatID int64, replyToMsgID int64, senderID string, session *AgentSession) (func(string), func(), func()) {
	var mu sync.Mutex
	var final string
	var sent, closed bool
	var statusID int32
	opts := &telegram.SendOptions{ReplyID: int32(replyToMsgID), RandomID: telegramReplyRandomID(senderID, chatID, replyToMsgID)}
	mayAlreadyHaveReply := getTelegramContext(senderID)["callback_data"] == nil
	owner, _, _ := strings.Cut(senderID, ":")
	sum := sha256.Sum256([]byte(senderID))
	token := fmt.Sprintf("%x", sum[:12])
	b.activeTasks.Store(token, telegramTaskControl{session: session, requestID: senderID, owner: owner, chatID: chatID})
	statusOptions := *opts
	statusOptions.ReplyMarkup = telegram.NewKeyboard().AddRow(telegram.Button.Data("Cancel task", "task:cancel:"+token)).Build()
	progress := newTelegramProgress(700*time.Millisecond, telegramProgressInterval, func(stage string) error {
		if statusID != 0 {
			return editTelegramText(b.client, chatID, statusID, stage, &statusOptions)
		}
		if mayAlreadyHaveReply {
			if existing, err := b.existingTelegramReply(chatID, int32(replyToMsgID)); err == nil && existing != 0 {
				return fmt.Errorf("the request already has a reply")
			}
		}
		msg, err := sendTelegramChunk(b.client, chatID, telegramHTML(stage), &statusOptions)
		if err == nil && msg != nil {
			statusID = msg.ID
		}
		return err
	})
	onChunk := func(chunk string) {
		switch chunk {
		case telegramTaskStarted:
			progress.startTask()
		case telegramTaskSteered:
			progress.redirect()
		case "__FOLLOWUP__\n":
			b.safeSendText(chatID, replyToMsgID, "Follow-up received. Applying it to the current task.")
		default:
			progress.observe(chunk)
		}
		mu.Lock()
		defer mu.Unlock()
		if closed {
			return
		}
		switch {
		case chunk == telegramDeliveryEvent:
			sent = true
		case chunk == telegramTaskSteered:
			sent, final = false, ""
		case chunk == telegramTaskStarted:
		case chunk == "__FOLLOWUP__\n", chunk == "__DEQUEUED__\n",
			strings.HasPrefix(chunk, "__QUEUED:"), strings.HasPrefix(chunk, "__COMMENTARY:"),
			strings.HasPrefix(chunk, "__TOOL_CALL:"), strings.HasPrefix(chunk, "__TOOL_RESULT:"):
		default:
			final = chunk
		}
	}
	var once sync.Once
	done := func() {
		once.Do(func() {
			b.activeTasks.Delete(token)
			progress.finish()
			mu.Lock()
			closed = true
			delivered, text := sent, cleanResultForTelegram(final)
			mu.Unlock()
			clearProgressMsg(senderID)
			if (delivered && text != telegramCanceledText) || text == "" {
				if statusID != 0 {
					_, _ = b.client.DeleteMessages(chatID, []int32{statusID})
				}
				return
			}
			if mayAlreadyHaveReply && statusID == 0 {
				if existing, err := b.existingTelegramReply(chatID, int32(replyToMsgID)); err == nil && existing != 0 {
					log.Printf("[TG] suppressed second reply peer=%d parent=%d existing=%d", chatID, replyToMsgID, existing)
					return
				}
			}
			if statusID != 0 {
				opts.ReplyMarkup = &telegram.ReplyInlineMarkup{}
			}
			if explanation, ok := strings.CutPrefix(text, "[MAX_ITERATIONS]"); ok {
				text = strings.TrimSpace(explanation) + "\n\n<i>Reached the step limit. Would you like to continue?</i>"
				opts.ReplyMarkup = telegramStepLimitButtons()
			}
			chunks := splitTelegramHTML(telegramHTML(text), 3800)
			err := deliverTelegramReply(chunks, statusID, opts,
				func(id int32, chunk string, part *telegram.SendOptions) error {
					if part != nil && part.ReplyMarkup == nil {
						part.ReplyMarkup = &telegram.ReplyInlineMarkup{}
					}
					return editTelegramChunk(b.client, chatID, id, chunk, part)
				},
				func(chunk string, part *telegram.SendOptions) error {
					_, err := sendTelegramChunk(b.client, chatID, chunk, part)
					return err
				})
			if err != nil {
				log.Printf("[TG] final delivery failed peer=%d msg=%d: %v", chatID, replyToMsgID, err)
			} else {
				log.Printf("[TG] delivered final peer=%d msg=%d parts=%d", chatID, replyToMsgID, len(chunks))
			}
		})
	}
	return onChunk, func() {}, done
}

func finishTelegramTurn(onChunk func(string), done func(), result string, err error) {
	defer done()
	if err == nil {
		if result != "" {
			onChunk(result)
		}
		return
	}
	if errors.Is(err, errTelegramTaskCanceled) {
		onChunk(telegramCanceledText)
	} else if !errors.Is(err, context.Canceled) {
		log.Printf("[TG] agent error: %v", err)
		onChunk(friendlyErrorMessage(err))
	}
}

func transcribeAudio(filePath string) (string, error) {
	apiKey := strings.TrimSpace(os.Getenv("GOOGLE_SPEECH_API_KEY"))
	if apiKey == "" {
		return "", errors.New("GOOGLE_SPEECH_API_KEY is required for audio transcription")
	}

	flacPath := filePath + ".flac"
	cmd := exec.Command("ffmpeg", "-y", "-i", filePath, "-ar", "16000", "-ac", "1", "-c:a", "flac", flacPath)
	if out, err := cmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("ffmpeg conversion failed: %v\nOutput: %s", err, string(out))
	}
	defer os.Remove(flacPath)

	flacBytes, err := os.ReadFile(flacPath)
	if err != nil {
		return "", fmt.Errorf("failed to read flac file: %w", err)
	}

	endpoint := "https://www.google.com/speech-api/v2/recognize?client=chromium&lang=en-US&key=" + url.QueryEscape(apiKey)
	req, err := http.NewRequest("POST", endpoint, bytes.NewReader(flacBytes))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "audio/x-flac; rate=16000")

	client := &http.Client{Timeout: 60 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			err = urlErr.Err
		}
		return "", fmt.Errorf("google stt request: %w", err)
	}
	defer resp.Body.Close()

	bodyBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}

	lines := strings.SplitSeq(string(bodyBytes), "\n")
	for line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var result struct {
			Result []struct {
				Alternative []struct {
					Transcript string `json:"transcript"`
				} `json:"alternative"`
			} `json:"result"`
		}
		if err := json.Unmarshal([]byte(line), &result); err == nil {
			if len(result.Result) > 0 && len(result.Result[0].Alternative) > 0 {
				return result.Result[0].Alternative[0].Transcript, nil
			}
		}
	}
	return "", fmt.Errorf("no transcript found in response: %s", string(bodyBytes))
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}

// ── Bot commands ──────────────────────────────────────────────────────────────

func (b *TelegramBot) handleStart(m *telegram.NewMessage) error {
	userID := strconv.FormatInt(m.SenderID(), 10)
	if !IsSudo(userID) {
		return nil
	}
	msg := "👋 Hey, I'm ApexClaw.\n" +
		"Chat normally — I have tools and I'll use them when needed.\n\n" +
		"/reset — clear history\n" +
		"/status — session info\n" +
		"/tasks — list scheduled tasks\n" +
		"/tools — list tools"
	if userID == Cfg.OwnerID {
		msg += "\n\nSudo Management:\n" +
			"/addsudo — Add a sudo user\n" +
			"/rmsudo — Remove a sudo user\n" +
			"/listsudo — List all sudo users"
	}
	_, err := m.Reply(msg)
	return err
}

func (b *TelegramBot) handleReset(m *telegram.NewMessage) error {
	userID := strconv.FormatInt(m.SenderID(), 10)
	if !IsSudo(userID) {
		return nil
	}
	s := GetOrCreateAgentSession(telegramMessageSessionKey(userID, m))
	if !s.turnMu.TryLock() {
		_, err := m.Reply("Use /clearqueue to remove waiting requests; reset when the active task finishes.")
		return err
	}
	s.Reset()
	s.turnMu.Unlock()
	_, err := m.Reply("Conversation cleared.")
	return err
}

func (b *TelegramBot) handleStatus(m *telegram.NewMessage) error {
	userID := strconv.FormatInt(m.SenderID(), 10)
	if !IsSudo(userID) {
		return nil
	}
	s := GetOrCreateAgentSession(telegramMessageSessionKey(userID, m))
	_, err := m.Reply(fmt.Sprintf(
		"%s\nHistory: %d messages | Model: %s | Tools: %d",
		telegramTaskStatus(s), s.HistoryLen(), s.model, len(GlobalRegistry.List()),
	))
	return err
}

func (b *TelegramBot) handleTasks(m *telegram.NewMessage) error {
	userID := strconv.FormatInt(m.SenderID(), 10)
	if !IsSudo(userID) {
		return nil
	}
	_, err := m.Reply(ListHeartbeatTasks())
	return err
}

func (b *TelegramBot) handleTools(m *telegram.NewMessage) error {
	userID := strconv.FormatInt(m.SenderID(), 10)
	if !IsSudo(userID) {
		return nil
	}
	tools := GlobalRegistry.List()
	if len(tools) == 0 {
		_, err := m.Reply("No tools registered.")
		return err
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "🔧 %d tools:\n\n", len(tools))
	for _, t := range tools {
		fmt.Fprintf(&sb, "%s, ", t.Name)
	}
	_, err := m.Reply(strings.TrimSpace(sb.String()))
	return err
}

func (b *TelegramBot) handleAddSudo(m *telegram.NewMessage) error {
	return b.handleSudoCommands(m, strings.Fields(m.Text()))
}

func (b *TelegramBot) handleRmSudo(m *telegram.NewMessage) error {
	return b.handleSudoCommands(m, strings.Fields(m.Text()))
}

func (b *TelegramBot) handleListSudo(m *telegram.NewMessage) error {
	return b.handleSudoCommands(m, strings.Fields(m.Text()))
}

// ─── /settings command & inline UI ───────────────────────────────────────────

func (b *TelegramBot) handleSettings(m *telegram.NewMessage) error {
	userID := strconv.FormatInt(m.SenderID(), 10)
	if !IsSudo(userID) {
		return nil
	}
	text, kb := buildSettingsMenu()
	_, err := m.Reply(text, &telegram.SendOptions{ParseMode: telegram.HTML, ReplyMarkup: kb})
	return err
}

func buildSettingsMenu() (string, *telegram.ReplyInlineMarkup) {
	provider := model.GetActiveProvider()
	ps := model.GetProviderSettings(provider)
	hasKey := ps.APIKey != ""

	keyStatus := "❌ no key"
	if provider == "zai" {
		keyStatus = "✅ built-in"
	} else if provider == "codebuddy" {
		keyStatus = "❌ run apexclaw --codebuddy-login"
		if model.CodeBuddyConnected() {
			keyStatus = "✅ browser account connected"
		}
	} else if hasKey {
		keyStatus = "✅ set"
	}

	text := fmt.Sprintf(
		"⚙️ <b>Settings</b>\n\n"+
			"Provider: <b>%s</b>\n"+
			"Model: <b>%s</b>\n"+
			"API Key: %s\n"+
			"Max Tokens: <b>%d</b>\n"+
			"Temperature: <b>%.2f</b>",
		model.ProviderLabel(provider), ps.Model, keyStatus, ps.MaxTokens, ps.Temperature,
	)

	kb := telegram.NewKeyboard()
	kb.AddRow(
		telegram.Button.Data("🔌 Provider", "__SET:provider__"),
		telegram.Button.Data("🤖 Model", "__SET:model__"),
	)
	kb.AddRow(
		telegram.Button.Data("📊 Max Tokens", "__SET:maxtokens__"),
		telegram.Button.Data("🌡 Temperature", "__SET:temperature__"),
	)
	kb.AddRow(telegram.Button.Data("❌ Close", "__SET:close__"))
	return text, kb.Build()
}

func (b *TelegramBot) handleSettingsCallbackData(c *telegram.CallbackQuery, raw string) {
	// Strip trailing __ (used in button data to make callbacks unique)
	sub := strings.TrimSuffix(raw, "__")
	provider := model.GetActiveProvider()
	c.Answer("")

	switch {
	case sub == "provider":
		text := "🔌 <b>Select Provider</b>"
		kb := telegram.NewKeyboard()
		var row []telegram.KeyboardInlineButton
		for i, p := range model.KnownProviders {
			label := model.ProviderLabel(p)
			if p == provider {
				label = "✅ " + model.ProviderLabel(p)
			}
			row = append(row, telegram.Button.Data(label, "__SET:setprov:"+p))
			if len(row) == 2 || i == len(model.KnownProviders)-1 {
				kb.AddRow(row...)
				row = nil
			}
		}
		kb.AddRow(telegram.Button.Data("« Back", "__SET:back__"))
		c.Edit(text, &telegram.SendOptions{ParseMode: telegram.HTML, ReplyMarkup: kb.Build()})

	case sub == "model":
		models := model.KnownModels[provider]
		cur := model.GetProviderSettings(provider).Model
		text := fmt.Sprintf("🤖 <b>Select Model</b>\nProvider: <b>%s</b>", provider)
		kb := telegram.NewKeyboard()
		for _, mdl := range models {
			label := mdl
			if mdl == cur {
				label = "✅ " + mdl
			}
			kb.AddRow(telegram.Button.Data(label, "__SET:setmodel:"+mdl))
		}
		kb.AddRow(telegram.Button.Data("« Back", "__SET:back__"))
		c.Edit(text, &telegram.SendOptions{ParseMode: telegram.HTML, ReplyMarkup: kb.Build()})

	case sub == "maxtokens":
		cur := model.GetProviderSettings(provider).MaxTokens
		text := fmt.Sprintf("📊 <b>Max Tokens</b> (current: %d)", cur)
		kb := telegram.NewKeyboard()
		presets := []int{2048, 4096, 8192, 16384, 32768}
		var row []telegram.KeyboardInlineButton
		for i, v := range presets {
			label := fmt.Sprintf("%d", v)
			if v == cur {
				label = "✅ " + label
			}
			row = append(row, telegram.Button.Data(label, fmt.Sprintf("__SET:setmaxtok:%d", v)))
			if len(row) == 3 || i == len(presets)-1 {
				kb.AddRow(row...)
				row = nil
			}
		}
		kb.AddRow(telegram.Button.Data("« Back", "__SET:back__"))
		c.Edit(text, &telegram.SendOptions{ParseMode: telegram.HTML, ReplyMarkup: kb.Build()})

	case sub == "temperature":
		cur := model.GetProviderSettings(provider).Temperature
		text := fmt.Sprintf("🌡 <b>Temperature</b> (current: %.2f)", cur)
		kb := telegram.NewKeyboard()
		presets := []float64{0.0, 0.3, 0.5, 0.7, 1.0, 1.2}
		var row []telegram.KeyboardInlineButton
		for i, v := range presets {
			label := fmt.Sprintf("%.1f", v)
			if v == cur {
				label = "✅ " + label
			}
			row = append(row, telegram.Button.Data(label, fmt.Sprintf("__SET:settemp:%.1f", v)))
			if len(row) == 3 || i == len(presets)-1 {
				kb.AddRow(row...)
				row = nil
			}
		}
		kb.AddRow(telegram.Button.Data("« Back", "__SET:back__"))
		c.Edit(text, &telegram.SendOptions{ParseMode: telegram.HTML, ReplyMarkup: kb.Build()})

	case strings.HasPrefix(sub, "setprov:"):
		newProv := strings.TrimPrefix(sub, "setprov:")
		model.SetProvider(newProv)
		settingsEditMenu(c, sub)

	case strings.HasPrefix(sub, "setmodel:"):
		newModel := strings.TrimPrefix(sub, "setmodel:")
		model.SetProviderModel(provider, newModel)
		Cfg.DefaultModel = newModel
		settingsEditMenu(c, sub)

	case strings.HasPrefix(sub, "setmaxtok:"):
		val, _ := strconv.Atoi(strings.TrimPrefix(sub, "setmaxtok:"))
		if val > 0 {
			model.UpdateProviderSettings(provider, func(ps *model.ProviderSettings) {
				ps.MaxTokens = val
			})
		}
		settingsEditMenu(c, sub)

	case strings.HasPrefix(sub, "settemp:"):
		var val float64
		fmt.Sscanf(strings.TrimPrefix(sub, "settemp:"), "%f", &val)
		model.UpdateProviderSettings(provider, func(ps *model.ProviderSettings) {
			ps.Temperature = val
		})
		settingsEditMenu(c, sub)

	case sub == "back":
		settingsEditMenu(c, sub)

	case sub == "close":
		if _, err := c.Delete(); err != nil {
			log.Printf("[SETTINGS] delete error: %v", err)
		}
	}
}

func settingsEdit(c *telegram.CallbackQuery, action, text string, kb *telegram.ReplyInlineMarkup) {
	_, err := c.Edit(text, &telegram.SendOptions{ParseMode: telegram.HTML, ReplyMarkup: kb})
	if err != nil {
		log.Printf("[SETTINGS] edit(%s) error: %v (chatID=%d msgID=%d)", action, err, c.ChatID, c.MessageID)
	}
}

func settingsEditMenu(c *telegram.CallbackQuery, action string) {
	text, kb := buildSettingsMenu()
	settingsEdit(c, action, text, kb)
}

func (b *TelegramBot) handleSudoCommands(m *telegram.NewMessage, parts []string) error {
	userID := strconv.FormatInt(m.SenderID(), 10)
	if userID != Cfg.OwnerID {
		return nil
	}

	cmd := parts[0]
	if strings.Contains(cmd, "listsudo") {
		if len(Cfg.SudoIDs) == 0 {
			_, err := m.Reply("No sudo users added.")
			return err
		}
		var sb strings.Builder
		fmt.Fprintf(&sb, "👑 <b>Owner:</b> <code>%s</code>\n", Cfg.OwnerID)
		fmt.Fprintf(&sb, "<b>Sudo Users (%d):</b>\n", len(Cfg.SudoIDs))
		for _, id := range Cfg.SudoIDs {
			fmt.Fprintf(&sb, "• <code>%s</code>\n", id)
		}
		_, err := m.Reply(sb.String(), &telegram.SendOptions{ParseMode: telegram.HTML})
		return err
	}

	var targetID string
	if m.IsReply() {
		r, _ := m.GetReplyMessage()
		if r != nil {
			targetID = strconv.FormatInt(r.SenderID(), 10)
		}
	} else if len(parts) > 1 {
		arg := parts[1]
		if _, err := strconv.ParseInt(arg, 10, 64); err == nil {
			targetID = arg
		} else {
			peer, err := TGResolvePeer(arg)
			if err == nil {
				if u, ok := peer.(*telegram.UserObj); ok {
					targetID = strconv.FormatInt(u.ID, 10)
				}
			}
		}
	}

	if targetID == "" {
		_, err := m.Reply(fmt.Sprintf("Usage: %s <id/username> or reply to a message", cmd))
		return err
	}
	if targetID == Cfg.OwnerID {
		_, err := m.Reply("Error: That's the owner!")
		return err
	}

	envMap, _ := godotenv.Read()
	if envMap == nil {
		envMap = make(map[string]string)
	}

	currentSudos := Cfg.SudoIDs
	newSudos := []string{}

	if strings.Contains(cmd, "addsudo") {
		if slices.Contains(currentSudos, targetID) {
			_, err := m.Reply(fmt.Sprintf("User <code>%s</code> is already a sudo user.", targetID), &telegram.SendOptions{ParseMode: telegram.HTML})
			return err
		}
		newSudos = append(currentSudos, targetID)
		_, _ = m.Reply(fmt.Sprintf("Added <code>%s</code> to sudo users.", targetID), &telegram.SendOptions{ParseMode: telegram.HTML})
	} else if strings.Contains(cmd, "rmsudo") {
		found := false
		for _, s := range currentSudos {
			if s != targetID {
				newSudos = append(newSudos, s)
			} else {
				found = true
			}
		}
		if !found {
			_, err := m.Reply(fmt.Sprintf("Error: User <code>%s</code> is not a sudo user.", targetID), &telegram.SendOptions{ParseMode: telegram.HTML})
			return err
		}
		_, _ = m.Reply(fmt.Sprintf("Removed <code>%s</code> from sudo users.", targetID), &telegram.SendOptions{ParseMode: telegram.HTML})
	}

	Cfg.SudoIDs = newSudos
	envMap["SUDO_IDS"] = strings.Join(newSudos, " ")
	godotenv.Write(envMap, ".env")
	return nil
}

// Queue and skill commands

func telegramSessionKey(user string, chatID int64) string {
	if strconv.FormatInt(chatID, 10) == user {
		return user
	}
	return fmt.Sprintf("tg:%s:%d", user, chatID)
}

func (b *TelegramBot) handleParallel(m *telegram.NewMessage) error {
	if !IsSudo(strconv.FormatInt(m.SenderID(), 10)) {
		return nil
	}
	text := strings.TrimSpace(m.Text())
	if parts := strings.Fields(text); len(parts) > 0 {
		text = strings.TrimSpace(text[len(parts[0]):])
	}
	if text == "" {
		if !b.claimTelegramMessage(m, "parallel-help") {
			return nil
		}
		_, err := m.Reply("Use /parallel followed by an independent question or task.")
		return err
	}
	return b.handleTextRequest(m, text, true)
}

func (b *TelegramBot) handleQueue(m *telegram.NewMessage) error {
	userID := strconv.FormatInt(m.SenderID(), 10)
	if !IsSudo(userID) {
		return nil
	}
	status := telegramTaskStatus(tryGetAgentSession(telegramMessageSessionKey(userID, m)))
	_, err := m.Reply(status + "\nSend a follow-up to steer the task, /cancel to stop it, or /parallel for an independent task.")
	return err
}

func (b *TelegramBot) handleClearQueue(m *telegram.NewMessage) error {
	user := strconv.FormatInt(m.SenderID(), 10)
	if !IsSudo(user) {
		return nil
	}
	n := 0
	if s := tryGetAgentSession(telegramMessageSessionKey(user, m)); s != nil {
		n = s.turnMu.Clear()
	}
	_, err := m.Reply(fmt.Sprintf("Removed %d waiting requests. The current task continues.", n))
	return err
}

func (b *TelegramBot) handleSkills(m *telegram.NewMessage) error {
	if !IsSudo(strconv.FormatInt(m.SenderID(), 10)) {
		return nil
	}
	b.safeSendText(m.ChatID(), int64(m.ID), savedSkillsSummary())
	return nil
}

func savedSkillsSummary() string {
	list, err := tools.ListSkills()
	if err != nil {
		return "Could not read saved skills."
	}
	if len(list) == 0 {
		return "No saved skills yet. Ask me to save a workflow as a skill. Use $skill-name to load one explicitly."
	}
	var lines []string
	for _, s := range list {
		lines = append(lines, s.Name+": "+strings.Join(strings.Fields(s.Description), " "))
	}
	return "Saved skills (loaded when relevant):\n" + strings.Join(lines, "\n") + "\n\nUse $skill-name to load one explicitly."
}
