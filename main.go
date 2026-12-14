package main

import (
	"log"
	"net/http"
	"os"
	"time"

	"apexclaw/core"
	"apexclaw/model"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "--codebuddy-login" {
		log.Print("[CODEBUDDY] Open http://127.0.0.1:8788/codebuddy to sign in")
		srv := &http.Server{Addr: "127.0.0.1:8788", Handler: http.HandlerFunc(model.LoopbackCodeBuddyHandler), ReadHeaderTimeout: 10 * time.Second}
		log.Fatal(srv.ListenAndServe())
	}
	core.RegisterBuiltinTools(core.GlobalRegistry)
	core.StartConfigWatcher()
	log.Printf("[TOOLS] loaded: %d", len(core.GlobalRegistry.List()))

	log.Printf("[ApexClaw] starting (model: %s)", core.Cfg.DefaultModel)

	if core.Cfg.TelegramBotToken == "" {
		log.Printf("[TG] Set TELEGRAM_BOT_TOKEN in .env to enable Telegram")
	} else {
		bot, err := core.NewTelegramBot()
		if err != nil {
			log.Printf("[TG] bot init failed: %v (continuing without Telegram)", err)
		} else {
			log.Printf("[TG] bot starting...")
			if err := bot.Start(); err != nil {
				log.Printf("[TG] bot stopped: %v", err)
			}
		}
	}

	if core.Cfg.WAOwnerID == "" {
		log.Printf("[WA] WhatsApp not configured (optional) - set WA_OWNER_ID in .env to enable")
	} else {
		waBot, err := core.InitWhatsAppBot()
		if err != nil {
			log.Printf("[WA] bot init failed: %v", err)
		} else {
			log.Printf("[WA] bot starting...")
			go func() {
				if err := waBot.Start(); err != nil {
					log.Printf("[WA] bot stopped: %v", err)
				}
			}()
		}
	}

	idle()
}

func idle() {
	select {}
}
