package core

import (
	"database/sql"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/xAmarnath/gogram/telegram"
)

type telegramIngress struct {
	db    *sql.DB
	botID int64
}

const telegramClaimTTL = 24 * time.Hour

func openTelegramIngress(path string, botID int64) (*telegramIngress, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`PRAGMA busy_timeout=5000;
CREATE TABLE IF NOT EXISTS telegram_ingress (
    bot_id INTEGER NOT NULL,
    delivery_key TEXT NOT NULL,
    expires INTEGER NOT NULL,
    PRIMARY KEY (bot_id, delivery_key)
);
CREATE INDEX IF NOT EXISTS telegram_ingress_expiry ON telegram_ingress(expires);`)
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	return &telegramIngress{db, botID}, nil
}

func (s *telegramIngress) claim(key string, now time.Time) (bool, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	if _, err := tx.Exec("DELETE FROM telegram_ingress WHERE expires <= ?", now.Unix()); err != nil {
		return false, err
	}
	result, err := tx.Exec("INSERT OR IGNORE INTO telegram_ingress VALUES (?, ?, ?)",
		s.botID, key, now.Add(telegramClaimTTL).Unix())
	if err != nil {
		return false, err
	}
	added, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	return added == 1, tx.Commit()
}

func (b *TelegramBot) claimTelegramEvent(key string) bool {
	if b.ingress == nil {
		return !alreadyHandledKey(key, 15*time.Minute)
	}
	accepted, err := b.ingress.claim(key, time.Now())
	if err != nil {
		log.Printf("[TG] could not claim update: %v", err)
		return false
	}
	return accepted
}

func (b *TelegramBot) claimTelegramMessage(m *telegram.NewMessage, route string) bool {
	peer := m.ChannelID()
	if peer == 0 || m.ID <= 0 {
		return false
	}
	if !b.claimTelegramEvent(fmt.Sprintf("message:%d:%d", peer, m.ID)) {
		log.Printf("[TG] duplicate input route=%s peer=%d msg=%d", route, peer, m.ID)
		return false
	}
	log.Printf("[TG] accepted input route=%s peer=%d msg=%d", route, peer, m.ID)
	return true
}

func isTelegramGeneratedMessage(m *telegram.NewMessage, botID int64) bool {
	if m == nil || m.Message == nil || m.IsOutgoing() || m.Message.GuestchatViaFrom != nil {
		return true
	}
	return (m.Sender != nil && m.Sender.Bot) ||
		(botID != 0 && (m.SenderID() == botID || m.Message.ViaBotID == botID))
}
