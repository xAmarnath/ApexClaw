package core

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"html"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"apexclaw/tools"

	"github.com/xAmarnath/gogram/telegram"
	xhtml "golang.org/x/net/html"
)

// Reply formatting and delivery

var (
	formatFenceStart = regexp.MustCompile("(?m)^[ \\t]*(`{3,}|~{3,})[^\\r\\n]*\\r?\\n")
	formatPreCode    = regexp.MustCompile(`(?is)^\s*<code\b([^>]*)>(.*)</code\s*>\s*$`)
	formatInlineCode = regexp.MustCompile("`([^`\\n]+)`")
	formatPre        = regexp.MustCompile(`(?is)<pre\b[^>]*>(.*?)</pre\s*>`)
	formatCode       = regexp.MustCompile(`(?is)<code\b[^>]*>(.*?)</code\s*>`)
	formatLanguage   = regexp.MustCompile(`^[A-Za-z0-9_+#.-]{1,32}$`)
	formatTag        = regexp.MustCompile(`(?s)</?[A-Za-z][^>]*>`)
)

// Code is protected before Markdown substitutions so underscores, asterisks,
// and HTML examples remain literal. The canonicalizer balances model HTML.
func telegramHTML(input string) string {
	input = strings.ReplaceAll(strings.ToValidUTF8(input, "�"), "\x00", "")
	var protected []string
	protect := func(s string) string {
		protected = append(protected, s)
		return fmt.Sprintf("\x00%d\x00", len(protected)-1)
	}
	input = protectMarkdownFences(input, protect)
	input = formatPre.ReplaceAllStringFunc(input, func(s string) string {
		body := formatPre.FindStringSubmatch(s)[1]
		language := ""
		if match := formatPreCode.FindStringSubmatch(body); match != nil {
			z := xhtml.NewTokenizer(strings.NewReader("<code" + match[1] + ">"))
			z.Next()
			language = telegramCodeLanguage(z.Token())
			body = match[2]
		}
		return protect(telegramPre(html.EscapeString(html.UnescapeString(body)), language))
	})
	input = formatCode.ReplaceAllStringFunc(input, func(s string) string {
		return protect("<code>" + html.EscapeString(html.UnescapeString(formatCode.FindStringSubmatch(s)[1])) + "</code>")
	})
	input = formatInlineCode.ReplaceAllStringFunc(input, func(s string) string {
		return protect("<code>" + html.EscapeString(formatInlineCode.FindStringSubmatch(s)[1]) + "</code>")
	})
	input = formatTag.ReplaceAllStringFunc(input, protect)
	input = reMdBoldStar.ReplaceAllString(input, "<b>$1</b>")
	input = reMdBoldUnder.ReplaceAllString(input, "<b>$1</b>")
	input = reMdItalicStar.ReplaceAllString(input, "<i>$1</i>")
	input = reMdHeading.ReplaceAllString(input, "<b>$1</b>")
	input = reMdLink.ReplaceAllStringFunc(input, func(s string) string {
		m := reMdLink.FindStringSubmatch(s)
		return `<a href="` + html.EscapeString(m[2]) + `">` + m[1] + `</a>`
	})
	for i := len(protected) - 1; i >= 0; i-- {
		input = strings.ReplaceAll(input, fmt.Sprintf("\x00%d\x00", i), protected[i])
	}
	return canonicalTelegramHTML(strings.TrimSpace(input))
}

type telegramTag struct{ name, open string }

func telegramCodeLanguage(t xhtml.Token) string {
	for _, a := range t.Attr {
		if a.Key == "class" {
			for _, class := range strings.Fields(a.Val) {
				if lang, ok := strings.CutPrefix(class, "language-"); ok && formatLanguage.MatchString(lang) {
					return lang
				}
			}
		}
	}
	return ""
}

func telegramPre(body, language string) string {
	if formatLanguage.MatchString(language) {
		return `<pre><code class="language-` + language + `">` + body + "</code></pre>"
	}
	return "<pre>" + body + "</pre>"
}

func allowedTelegramTag(t xhtml.Token) (telegramTag, bool) {
	name := strings.ToLower(t.Data)
	switch name {
	case "strong":
		name = "b"
	case "em":
		name = "i"
	case "ins":
		name = "u"
	case "strike", "del":
		name = "s"
	case "tg-spoiler":
		name = "spoiler"
	case "span":
		if t.Type == xhtml.EndTagToken {
			name = "spoiler"
		} else {
			for _, a := range t.Attr {
				if a.Key == "class" && a.Val == "tg-spoiler" {
					name = "spoiler"
				}
			}
		}
	}
	switch name {
	case "code":
		if language := telegramCodeLanguage(t); language != "" {
			return telegramTag{name, `<code class="language-` + language + `">`}, true
		}
		return telegramTag{name, "<code>"}, true
	case "b", "i", "u", "s", "pre", "spoiler":
		return telegramTag{name, "<" + name + ">"}, true
	case "blockquote":
		for _, a := range t.Attr {
			if a.Key == "expandable" {
				return telegramTag{name, "<blockquote expandable>"}, true
			}
		}
		return telegramTag{name, "<blockquote>"}, true
	case "a":
		if t.Type == xhtml.EndTagToken {
			return telegramTag{name, ""}, true
		}
		for _, a := range t.Attr {
			if a.Key != "href" {
				continue
			}
			u, err := url.Parse(a.Val)
			if err == nil && (u.Scheme == "http" || u.Scheme == "https" || u.Scheme == "tg" || u.Scheme == "mailto") {
				return telegramTag{name, `<a href="` + html.EscapeString(a.Val) + `">`}, true
			}
		}
	}
	return telegramTag{}, false
}

func canonicalTelegramHTML(input string) string {
	z := xhtml.NewTokenizer(strings.NewReader(input))
	var out strings.Builder
	var stack []telegramTag
	type list struct {
		kind string
		next int64
	}
	var lists []list
	var spans []bool
	lineText := false
	writeText := func(text string) {
		out.WriteString(html.EscapeString(text))
		if last := strings.LastIndexByte(text, '\n'); last >= 0 {
			lineText = strings.TrimSpace(text[last+1:]) != ""
		} else if strings.TrimSpace(text) != "" {
			lineText = true
		}
	}
	lineBreak := func() {
		if lineText {
			out.WriteByte('\n')
			lineText = false
		}
	}
	closeTo := func(index int) {
		for len(stack) > index {
			tag := stack[len(stack)-1]
			out.WriteString("</" + tag.name + ">")
			stack = stack[:len(stack)-1]
		}
	}
	for {
		typ := z.Next()
		if typ == xhtml.ErrorToken {
			out.WriteString(html.EscapeString(string(z.Raw())))
			break
		}
		raw := string(z.Raw())
		t := z.Token()
		if typ == xhtml.TextToken {
			if len(lists) == 0 || strings.TrimSpace(t.Data) != "" || !strings.Contains(t.Data, "\n") {
				writeText(t.Data)
			}
			continue
		}
		if typ != xhtml.StartTagToken && typ != xhtml.EndTagToken && typ != xhtml.SelfClosingTagToken {
			out.WriteString(html.EscapeString(raw))
			continue
		}
		if t.Data == "br" {
			out.WriteByte('\n')
			lineText = false
			continue
		}
		switch t.Data {
		case "ul", "ol":
			lineBreak()
			if typ == xhtml.EndTagToken {
				for i := len(lists) - 1; i >= 0; i-- {
					if lists[i].kind == t.Data {
						lists = lists[:i]
						break
					}
				}
			} else if typ == xhtml.StartTagToken {
				next := int64(1)
				for _, attr := range t.Attr {
					if attr.Key == "start" {
						if start, err := strconv.ParseInt(attr.Val, 10, 32); err == nil {
							next = start
						}
					}
				}
				lists = append(lists, list{t.Data, next})
			}
			continue
		case "li":
			lineBreak()
			if typ != xhtml.EndTagToken {
				if len(lists) > 1 {
					out.WriteString(strings.Repeat("  ", len(lists)-1))
				}
				if len(lists) > 0 && lists[len(lists)-1].kind == "ol" {
					active := &lists[len(lists)-1]
					fmt.Fprintf(&out, "%d. ", active.next)
					active.next++
				} else {
					out.WriteString("? ")
				}
				lineText = true
			}
			continue
		}
		tag, ok := allowedTelegramTag(t)
		if t.Data == "span" {
			if typ == xhtml.StartTagToken {
				spans = append(spans, ok)
			} else if typ == xhtml.EndTagToken {
				ok = len(spans) > 0 && spans[len(spans)-1]
				if len(spans) > 0 {
					spans = spans[:len(spans)-1]
				}
			}
		}
		if !ok {
			writeText(raw)
			continue
		}
		if typ == xhtml.EndTagToken {
			for i := len(stack) - 1; i >= 0; i-- {
				if stack[i].name == tag.name {
					closeTo(i)
					break
				}
			}
			continue
		}
		// Code/pre entities cannot overlap styling. Avoid nested links and quotes.
		nestedCode := tag.name == "code" && len(stack) == 1 && stack[0].name == "pre"
		if tag.name == "pre" || (tag.name == "code" && !nestedCode) {
			closeTo(0)
		}
		if tag.name == "code" && !nestedCode {
			tag.open = "<code>"
		}
		if !nestedCode && len(stack) > 0 && (stack[len(stack)-1].name == "pre" || stack[len(stack)-1].name == "code") {
			out.WriteString(html.EscapeString(raw))
			continue
		}
		for i, old := range stack {
			if old.name == tag.name || (old.name == "a" && tag.name == "blockquote") || (old.name == "blockquote" && tag.name == "a") {
				closeTo(i)
				break
			}
		}
		out.WriteString(tag.open)
		stack = append(stack, tag)
		if typ == xhtml.SelfClosingTagToken {
			closeTo(len(stack) - 1)
		}
	}
	closeTo(0)
	return strings.TrimSpace(out.String())
}

// Each part is independently balanced and fits Telegram's UTF-16 limit.
// Escaped entities and UTF-8 sequences are never cut in half.
func splitTelegramHTML(input string, limit int) []string {
	if limit < 2 {
		limit = 2
	}
	z := xhtml.NewTokenizer(strings.NewReader(input))
	var parts []string
	var out strings.Builder
	var stack []telegramTag
	units := 0
	flush := func() {
		if units == 0 {
			return
		}
		for i := len(stack) - 1; i >= 0; i-- {
			out.WriteString("</" + stack[i].name + ">")
		}
		parts = append(parts, out.String())
		out.Reset()
		units = 0
		for _, tag := range stack {
			out.WriteString(tag.open)
		}
	}
	for {
		typ := z.Next()
		if typ == xhtml.ErrorToken {
			break
		}
		t := z.Token()
		switch typ {
		case xhtml.TextToken:
			for _, r := range t.Data {
				n := 1
				if r > 0xffff {
					n = 2
				}
				if units+n > limit {
					flush()
				}
				out.WriteString(html.EscapeString(string(r)))
				units += n
			}
		case xhtml.StartTagToken:
			tag, ok := allowedTelegramTag(t)
			if ok {
				out.WriteString(tag.open)
				stack = append(stack, tag)
			}
		case xhtml.EndTagToken:
			if len(stack) > 0 {
				tag := stack[len(stack)-1]
				out.WriteString("</" + tag.name + ">")
				stack = stack[:len(stack)-1]
			}
		}
	}
	flush()
	return parts
}

func telegramPlain(input string) string {
	z := xhtml.NewTokenizer(strings.NewReader(input))
	var out strings.Builder
	for {
		typ := z.Next()
		if typ == xhtml.ErrorToken {
			break
		}
		if typ == xhtml.TextToken {
			out.Write(z.Text())
		}
	}
	return out.String()
}

func telegramFormatError(err error) bool {
	if err == nil {
		return false
	}
	s := strings.ToUpper(err.Error())
	return strings.Contains(s, "ENTITY_BOUNDS_INVALID") || strings.Contains(s, "ENTITIES_TOO_LONG") || strings.Contains(s, "ENTITY_TEXT_URL_INVALID") || strings.Contains(s, "CAN'T PARSE ENTITIES") || strings.Contains(s, "TAG_INVALID")
}

// Only a definite formatting rejection permits a retry. Network errors may
// mean a message was already delivered, so blindly resending would duplicate it.
func sendTelegramChunk(client *telegram.Client, peer any, chunk string, opts *telegram.SendOptions) (*telegram.NewMessage, error) {
	copyOpts := telegram.SendOptions{}
	if opts != nil {
		copyOpts = *opts
	}
	copyOpts.ParseMode = telegram.HTML
	copyOpts.Entities = nil
	m, err := client.SendMessage(peer, chunk, &copyOpts)
	if telegramFormatError(err) {
		copyOpts.ParseMode = "none"
		m, err = client.SendMessage(peer, telegramPlain(chunk), &copyOpts)
	}
	return m, err
}

// Each part has its own stable random ID. Reusing an ID would cause Telegram
// to treat later parts as retries of the first message.
func telegramTextPartOptions(opts *telegram.SendOptions, index, count int) *telegram.SendOptions {
	if opts == nil {
		return nil
	}
	part := *opts
	if index > 0 && part.RandomID != 0 {
		part.RandomID = telegramReplyRandomID("part", part.RandomID, int64(index))
	}
	if index < count-1 {
		part.ReplyMarkup = nil
	}
	return &part
}

func sendTelegramText(client *telegram.Client, peer any, text string, opts *telegram.SendOptions) ([]*telegram.NewMessage, error) {
	chunks := splitTelegramHTML(telegramHTML(text), 3800)
	if len(chunks) == 0 {
		return nil, fmt.Errorf("message is empty")
	}
	var sent []*telegram.NewMessage
	for i, chunk := range chunks {
		m, err := sendTelegramChunk(client, peer, chunk, telegramTextPartOptions(opts, i, len(chunks)))
		if err != nil {
			return sent, fmt.Errorf("delivered %d of %d message parts: %w; do not resend completed parts", len(sent), len(chunks), err)
		}
		sent = append(sent, m)
	}
	return sent, nil
}

// Only explicit Telegram rejections allow a new send after a failed edit.
func telegramRejectedFinalEdit(err error) bool {
	if telegramFormatError(err) {
		return true
	}
	message := strings.ToUpper(err.Error())
	for _, code := range []string{"REPLY_MARKUP_INVALID", "MESSAGE_ID_INVALID", "MESSAGE_EDIT_TIME_EXPIRED", "MESSAGE_AUTHOR_REQUIRED", "MESSAGE_EMPTY"} {
		if strings.Contains(message, code) {
			return true
		}
	}
	return false
}

func deliverTelegramReply(chunks []string, progressID int32, opts *telegram.SendOptions,
	edit func(int32, string, *telegram.SendOptions) error,
	send func(string, *telegram.SendOptions) error) (replaced bool, err error) {
	for i, chunk := range chunks {
		part := telegramTextPartOptions(opts, i, len(chunks))
		if i == 0 && progressID != 0 {
			if err := edit(progressID, chunk, part); err == nil {
				continue
			} else if !telegramRejectedFinalEdit(err) {
				return false, err
			}
		}
		err := send(chunk, part)
		if err != nil && part != nil && part.ReplyMarkup != nil && strings.Contains(strings.ToUpper(err.Error()), "REPLY_MARKUP_INVALID") {
			// A rejected keyboard should never cost the answer text.
			plain := *part
			plain.ReplyMarkup = nil
			err = send(chunk, &plain)
		}
		if err != nil {
			return replaced, err
		}
		if i == 0 && progressID != 0 {
			replaced = true
		}
	}
	return replaced, nil
}

func editTelegramText(client *telegram.Client, peer any, id int32, text string, opts *telegram.SendOptions) error {
	chunks := splitTelegramHTML(telegramHTML(text), 3800)
	if len(chunks) != 1 {
		return fmt.Errorf("edit requires one nonempty message of at most 3800 UTF-16 units")
	}
	return editTelegramChunk(client, peer, id, chunks[0], opts)
}

func editTelegramChunk(client *telegram.Client, peer any, id int32, chunk string, opts *telegram.SendOptions) error {
	copyOpts := telegram.SendOptions{}
	if opts != nil {
		copyOpts = *opts
	}
	copyOpts.ParseMode = telegram.HTML
	copyOpts.Entities = nil
	_, err := client.EditMessage(peer, id, chunk, &copyOpts)
	if telegramFormatError(err) {
		copyOpts.ParseMode = "none"
		_, err = client.EditMessage(peer, id, telegramPlain(chunk), &copyOpts)
	}
	if err != nil && strings.Contains(err.Error(), "MESSAGE_NOT_MODIFIED") {
		return nil
	}
	return err
}

// Captions use plain text deliberately: entity parsing must never prevent a file upload.
// Reject oversize captions before uploading instead of silently truncating content.
func prepareTelegramCaption(caption string) (string, error) {
	plain := telegramPlain(telegramHTML(caption))
	n := 0
	for _, r := range plain {
		n++
		if r > 0xffff {
			n++
		}
	}
	if n > 1024 {
		return "", fmt.Errorf("caption exceeds 1024 UTF-16 units; send the text separately")
	}
	return plain, nil
}

// Fence boundaries must be whole lines. Four-backtick or tilde fences can
// contain triple-backtick examples without prematurely ending the code block.
func protectMarkdownFences(input string, protect func(string) string) string {
	var out strings.Builder
	for len(input) > 0 {
		m := formatFenceStart.FindStringSubmatchIndex(input)
		if m == nil {
			out.WriteString(input)
			break
		}
		out.WriteString(input[:m[0]])
		marker := input[m[2]:m[3]]
		bodyEnd, end := len(input), len(input)
		for pos := m[1]; pos < len(input); {
			next := len(input)
			if n := strings.IndexByte(input[pos:], '\n'); n >= 0 {
				next = pos + n + 1
			}
			line := strings.TrimSpace(input[pos:next])
			if len(line) >= len(marker) && strings.Trim(line, marker[:1]) == "" {
				bodyEnd, end = pos, next
				break
			}
			pos = next
		}
		info := strings.Fields(input[m[3]:m[1]])
		language := ""
		if len(info) > 0 {
			language = info[0]
		}
		out.WriteString(protect(telegramPre(html.EscapeString(input[m[1]:bodyEnd]), language)))
		if end < len(input) {
			out.WriteByte('\n')
		}
		input = input[end:]
	}
	return out.String()
}

// Tool delivery tracking and reply deduplication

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
func (b *TelegramBot) existingTelegramReply(peer int64, parent int32) (*telegram.NewMessage, error) {
	if b.botID == 0 || parent <= 0 {
		return nil, nil
	}
	ids := make([]int32, 0, 24)
	for id := int64(parent) + 1; id <= int64(parent)+24 && id <= 2147483647; id++ {
		ids = append(ids, int32(id))
	}
	if len(ids) == 0 {
		return nil, nil
	}
	messages, err := b.client.GetMessages(peer, &telegram.SearchOption{IDs: ids})
	if err != nil {
		return nil, err
	}
	return findTelegramReply(messages, peer, parent, b.botID), nil
}

func findTelegramReply(messages []telegram.NewMessage, peer int64, parent int32, botID int64) *telegram.NewMessage {
	for i := range messages {
		m := &messages[i]
		if m.Message == nil || m.ID <= parent || m.ChannelID() != peer || m.ReplyToMsgID() != parent {
			continue
		}
		from, _ := m.Message.FromID.(*telegram.PeerUser)
		if m.IsOutgoing() || (from != nil && from.UserID == botID) {
			return m
		}
	}
	return nil
}
