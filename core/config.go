package core

import (
	"context"
	"log"
	"net"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"apexclaw/setup"

	"github.com/fsnotify/fsnotify"
	"github.com/joho/godotenv"
)

type Config struct {
	DefaultModel string `json:"default_model"`

	TelegramAPIID    int
	TelegramAPIHash  string
	TelegramBotToken string
	OwnerID          string
	SudoIDs          []string
	MaxIterations    int

	WAOwnerID string

	DNS string
}

const defaultMaxIterations = 60

var Cfg = Config{
	TelegramAPIID:    0,
	TelegramAPIHash:  "",
	TelegramBotToken: "",
	DefaultModel:     "GLM-4.7",
	OwnerID:          "",
	SudoIDs:          []string{},
	MaxIterations:    defaultMaxIterations,
	WAOwnerID:        "",
}

func init() {
	InitLogger()

	if err := godotenv.Load(); err == nil {
		Log.Infof("loaded .env")
	} else {
		Log.Infof(".env file not found")
	}

	if len(os.Args) < 2 || os.Args[1] != "--codebuddy-login" {
		if err := setup.InteractiveSetup(); err != nil {
			Log.Warnf("%v", err)
		}
	}
	if err := godotenv.Load(); err != nil {
		Log.Warnf("Error reloading .env: %v", err)
	}

	apiIdStr := os.Getenv("TELEGRAM_API_ID")
	if id, err := strconv.Atoi(apiIdStr); err == nil {
		Cfg.TelegramAPIID = id
	}

	Cfg.TelegramAPIHash = os.Getenv("TELEGRAM_API_HASH")
	Cfg.TelegramBotToken = os.Getenv("TELEGRAM_BOT_TOKEN")
	Cfg.OwnerID = os.Getenv("OWNER_ID")
	Cfg.SudoIDs = strings.Fields(os.Getenv("SUDO_IDS"))
	Cfg.WAOwnerID = os.Getenv("WA_OWNER_ID")

	if maxIter := os.Getenv("MAX_ITERATIONS"); maxIter != "" {
		if n, err := strconv.Atoi(maxIter); err == nil && n > 0 {
			Cfg.MaxIterations = n
		}
	}

	if model := os.Getenv("DEFAULT_MODEL"); model != "" {
		Cfg.DefaultModel = model
	}

	if dns := os.Getenv("DNS"); dns != "" {
		Cfg.DNS = dns
		UpdateDNSResolver()
		log.Printf("[DNS] Using custom DNS: %s", Cfg.DNS)
	}
}

func IsSudo(userID string) bool {
	if userID == Cfg.OwnerID {
		return true
	}
	return slices.Contains(Cfg.SudoIDs, userID)
}

var lastReloadTime time.Time

const reloadDebounceDur = 500 * time.Millisecond

func reloadSafeConfig() {
	envMap, err := godotenv.Read()
	if err != nil {
		log.Printf("[CONFIG] hot-reload: failed to read .env: %v", err)
		return
	}
	if maxIter, ok := envMap["MAX_ITERATIONS"]; ok {
		if n, err := strconv.Atoi(maxIter); err == nil && n > 0 {
			Cfg.MaxIterations = n
		}
	}
	if model, ok := envMap["DEFAULT_MODEL"]; ok && model != "" {
		Cfg.DefaultModel = model
	}
	if dns, ok := envMap["DNS"]; ok && dns != "" {
		Cfg.DNS = dns
		UpdateDNSResolver()
		log.Printf("[DNS] Updated DNS: %s", Cfg.DNS)
	}
	if sudo, ok := envMap["SUDO_IDS"]; ok {
		Cfg.SudoIDs = strings.Fields(sudo)
	}
	log.Printf("[CONFIG] hot-reload complete: model=%s max_iter=%d sudos=%d", Cfg.DefaultModel, Cfg.MaxIterations, len(Cfg.SudoIDs))
}

func StartConfigWatcher() {
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		log.Printf("[CONFIG] watcher init failed: %v", err)
		return
	}
	if err := watcher.Add(".env"); err != nil {
		log.Printf("[CONFIG] cannot watch .env: %v", err)
		watcher.Close()
		return
	}
	go func() {
		defer watcher.Close()
		for {
			select {
			case event, ok := <-watcher.Events:
				if !ok {
					return
				}
				if event.Has(fsnotify.Write) || event.Has(fsnotify.Create) {
					now := time.Now()
					if now.Sub(lastReloadTime) < reloadDebounceDur {
						continue
					}
					lastReloadTime = now
					log.Printf("[CONFIG] .env changed (%s), reloading safe fields...", event.Op)
					reloadSafeConfig()
				}
			case err, ok := <-watcher.Errors:
				if !ok {
					return
				}
				log.Printf("[CONFIG] watcher error: %v", err)
			}
		}
	}()
	log.Printf("[CONFIG] watching .env for hot-reload")
}

var (
	customDialer *net.Dialer
	dialerMu     sync.RWMutex
)

func GetCustomDialer() *net.Dialer {
	dialerMu.RLock()
	defer dialerMu.RUnlock()
	if customDialer != nil {
		return customDialer
	}
	return &net.Dialer{}
}

func UpdateDNSResolver() {
	dialerMu.Lock()
	defer dialerMu.Unlock()

	if Cfg.DNS == "" {
		customDialer = nil
		return
	}

	resolver := &net.Resolver{
		PreferGo: true,
		Dial: func(ctx context.Context, network, address string) (net.Conn, error) {
			d := &net.Dialer{}
			return d.DialContext(ctx, network, Cfg.DNS+":53")
		},
	}

	customDialer = &net.Dialer{
		Resolver: resolver,
	}

	net.DefaultResolver = resolver
}

func DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	return GetCustomDialer().DialContext(ctx, network, address)
}
