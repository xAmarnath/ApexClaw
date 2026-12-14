package tools

import (
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

var telegramUsername = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{0,31}$`)

func parseTelegramMessageLink(raw string) (string, int32, int32, error) {
	raw = strings.TrimSpace(raw)
	if strings.HasPrefix(strings.ToLower(raw), "t.me/") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") ||
		(!strings.EqualFold(u.Host, "t.me") && !strings.EqualFold(u.Host, "telegram.me")) {
		return "", 0, 0, fmt.Errorf("use a Telegram message link from t.me")
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if parts[0] == "s" {
		parts = parts[1:]
	}
	if len(parts) < 2 {
		return "", 0, 0, fmt.Errorf("the Telegram link does not identify a message")
	}
	peer := "@" + parts[0]
	if parts[0] == "c" {
		if len(parts) < 3 {
			return "", 0, 0, fmt.Errorf("the private link requires a channel and message ID")
		}
		channel, e := strconv.ParseInt(parts[1], 10, 64)
		if e != nil || channel <= 0 || channel >= 1e12 || strconv.FormatInt(channel, 10) != parts[1] {
			return "", 0, 0, fmt.Errorf("invalid private channel ID")
		}
		peer, parts = strconv.FormatInt(-1000000000000-channel, 10), parts[1:]
	} else if !telegramUsername.MatchString(parts[0]) {
		return "", 0, 0, fmt.Errorf("invalid Telegram username")
	}
	if len(parts) > 3 {
		return "", 0, 0, fmt.Errorf("invalid Telegram message path")
	}
	for _, p := range parts[1:] {
		if n, e := strconv.ParseInt(p, 10, 32); e != nil || n <= 0 {
			return "", 0, 0, fmt.Errorf("invalid Telegram message or topic ID")
		}
	}
	id, _ := strconv.ParseInt(parts[len(parts)-1], 10, 32)
	query, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return "", 0, 0, fmt.Errorf("invalid Telegram link query")
	}
	var comment int64
	if values, ok := query["comment"]; ok {
		if len(values) != 1 {
			return "", 0, 0, fmt.Errorf("invalid Telegram comment ID")
		}
		comment, err = strconv.ParseInt(values[0], 10, 32)
		if err != nil || comment <= 0 {
			return "", 0, 0, fmt.Errorf("invalid Telegram comment ID")
		}
	}
	return peer, int32(id), int32(comment), nil
}

func telegramMessageTarget(args map[string]any, userID, chatKey, idKey string) (string, int32, error) {
	if link := String(args, "message_link"); link != "" {
		peer, id, comment, err := parseTelegramMessageLink(link)
		if err != nil || comment == 0 {
			return peer, id, err
		}
		if TGCommentPeerFn == nil {
			return "", 0, fmt.Errorf("Telegram is not initialized")
		}
		peer, err = TGCommentPeerFn(peer, id)
		return peer, comment, err
	}
	peer := resolveContextPeer(String(args, chatKey), userID)
	if peer == "" {
		return "", 0, fmt.Errorf("no current chat context")
	}
	var id int64
	input := strings.ToLower(String(args, idKey))
	switch input {
	case "", "reply", "target", "this":
		id = int64(resolveContextMessageID(input, userID))
	default:
		id, _ = strconv.ParseInt(input, 10, 32)
	}
	if id <= 0 || id > 2147483647 {
		return "", 0, fmt.Errorf("provide a valid message ID or message link")
	}
	return peer, int32(id), nil
}

// TelegramReplyPeer resolves the destination used by tg_reply_message.
func TelegramReplyPeer(args map[string]any, userID string) (string, error) {
	peer, _, err := telegramMessageTarget(args, userID, "chat_id", "message_id")
	return peer, err
}

var tgMessageLinkArg = ToolArg{Name: "message_link", Type: ArgString, Description: "Telegram t.me message link. Overrides chat_id and message_id."}

var TGCommentPeerFn func(string, int32) (string, error)
var TGGetObservedThreadFn func(string, int32, int, bool) string

var TGReplyMessage = &ToolDef{
	Name:        "tg_reply_message",
	Description: "Send a reply to a Telegram message, using a message link, chat and ID, or the message being replied to in the current context.",
	Secure:      true, Sequential: true,
	Args: []ToolArg{
		tgMessageLinkArg,
		{Name: "chat_id", Type: ArgString, Description: "Chat ID or @username. Defaults to current chat."},
		{Name: "message_id", Type: ArgInt, Description: "Target message ID. Defaults to the current reply target."},
		{Name: "text", Type: ArgString, Required: true, Description: "Reply text (Telegram HTML allowed)."},
		{Name: "quote", Type: ArgString, Description: "Optional exact snippet to quote."},
		{Name: "silent", Type: ArgBool, Description: "Send without a notification."},
	},
	ExecuteWithContext: func(args map[string]any, userID string) string {
		peer, id, err := telegramMessageTarget(args, userID, "chat_id", "message_id")
		if err != nil {
			return "Error: " + err.Error()
		}
		text := String(args, "text")
		if strings.TrimSpace(text) == "" {
			return "Error: reply text is required"
		}
		if SendTGMsgFn == nil {
			return "Error: Telegram is not initialized"
		}
		return SendTGMsgFn(peer, text, id, String(args, "quote"), BoolOr(args, "silent", false), "", 0, "", "", nil)
	},
}

var TGGetReplies = telegramThreadTool("tg_get_replies", "List recent replies ApexClaw has received in the selected message thread.", false)
var TGGetComments = telegramThreadTool("tg_get_comments", "List recent comments ApexClaw has received in the linked discussion group for a channel post. Use the channel post link.", true)

func telegramThreadTool(name, description string, comments bool) *ToolDef {
	return &ToolDef{
		Name: name, Description: description, Secure: true,
		Args: []ToolArg{
			tgMessageLinkArg,
			{Name: "chat_id", Type: ArgString, Description: "Chat ID or @username. Defaults to current chat."},
			{Name: "message_id", Type: ArgInt, Description: "Thread root or channel post message ID."},
			{Name: "limit", Type: ArgInt, Description: "Latest entries to return, 1–30, default 10."},
		},
		ExecuteWithContext: func(args map[string]any, userID string) string {
			if TGGetObservedThreadFn == nil {
				return "Error: Telegram is not initialized"
			}
			if comments {
				if link := String(args, "message_link"); link != "" {
					if _, _, comment, err := parseTelegramMessageLink(link); err != nil || comment != 0 {
						return "Error: use the channel post link without a comment ID"
					}
				}
			}
			peer, id, err := telegramMessageTarget(args, userID, "chat_id", "message_id")
			if err != nil {
				return "Error: " + err.Error()
			}
			limit, _ := Int(args, "limit")
			if limit == 0 {
				limit = 10
			}
			return TGGetObservedThreadFn(peer, id, min(30, max(1, limit)), comments)
		},
	}
}
