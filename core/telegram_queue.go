package core

import (
	"fmt"
	"strconv"
	"strings"

	"apexclaw/tools"
	"github.com/xAmarnath/gogram/telegram"
)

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
	user := strconv.FormatInt(m.SenderID(), 10)
	if !IsSudo(user) {
		return nil
	}
	active, pending := false, 0
	if s := tryGetAgentSession(telegramSessionKey(user, m.ChatID())); s != nil {
		active, pending = s.turnMu.State()
	}
	status := "Ready"
	if active {
		status = "Working"
	}
	_, err := m.Reply(fmt.Sprintf("%s. %d waiting requests. New messages get their own reply. To change the active task, reply to its original message or start with Follow-up:. Use /parallel to run an independent task now.", status, pending))
	return err
}

func (b *TelegramBot) handleClearQueue(m *telegram.NewMessage) error {
	user := strconv.FormatInt(m.SenderID(), 10)
	if !IsSudo(user) {
		return nil
	}
	n := 0
	if s := tryGetAgentSession(telegramSessionKey(user, m.ChatID())); s != nil {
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
