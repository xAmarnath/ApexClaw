package core

import (
	"strings"
	"sync"
	"time"

	"github.com/xAmarnath/gogram/telegram"
)

const telegramPendingFileTTL = 10 * time.Minute

type telegramPendingFile struct {
	message *telegram.NewMessage
	expires time.Time
}

// Only direct-message handlers use this buffer, so chat ID identifies one sender.
type telegramPendingFiles struct {
	mu    sync.Mutex
	files map[int64]telegramPendingFile
}

func (p *telegramPendingFiles) remember(chatID int64, message *telegram.NewMessage) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.files == nil {
		p.files = make(map[int64]telegramPendingFile)
	}
	now := time.Now()
	for id, file := range p.files {
		if !now.Before(file.expires) {
			delete(p.files, id)
		}
	}
	if current, ok := p.files[chatID]; !ok || message.ID > current.message.ID {
		p.files[chatID] = telegramPendingFile{message, now.Add(telegramPendingFileTTL)}
	}
}

func (p *telegramPendingFiles) take(chatID int64, requestID int32) *telegram.NewMessage {
	p.mu.Lock()
	defer p.mu.Unlock()
	file, ok := p.files[chatID]
	if !ok || requestID <= file.message.ID {
		return nil
	}
	delete(p.files, chatID)
	if !time.Now().Before(file.expires) {
		return nil
	}
	return file.message
}

func (p *telegramPendingFiles) forget(chatID int64, messageID int32) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if file, ok := p.files[chatID]; ok && file.message.ID == messageID {
		delete(p.files, chatID)
	}
}

func telegramCanUsePendingFile(text string) bool {
	normalized := strings.Trim(strings.ToLower(strings.TrimSpace(text)), " .!?")
	if normalized == "" || strings.HasPrefix(normalized, "/") || isTelegramAcknowledgment(text) {
		return false
	}
	switch normalized {
	case "hi", "hey", "hello", "hlo", "yo", "how are you", "what's up", "good morning", "good evening":
		return false
	}
	return true
}
