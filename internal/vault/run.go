package vault

import (
	"context"
	"errors"
	"fmt"
	"github.com/go-telegram/bot"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"televault/internal/proxy"
	"time"
)

func (c Config) Run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		args = []string{"serve"}
	}
	if args[0] != "serve" && args[0] != "login" {
		var stop context.CancelFunc
		ctx, stop = context.WithTimeout(ctx, 6*time.Minute)
		defer stop()
	}
	if args[0] == "check" {
		fmt.Println("configuration valid")
		return nil
	}
	v, e := c.Version(ctx)
	if e != nil {
		return e
	}
	if args[0] == "version" {
		fmt.Println("tdl", v)
		return nil
	}
	if args[0] == "login" || args[0] == "serve" {
		if e = os.MkdirAll(c.Data, 0700); e != nil {
			return e
		}
		f, err := lock(c.Data)
		if err != nil {
			return errors.New("cannot lock data directory, stop other sessions first")
		}
		defer f.Close()
		if args[0] == "login" {
			if len(args) != 2 {
				return invalid
			}
			key, err := secret(c.APISecret)
			if err != nil || proxy.New(c.WebAPI, key).Check(ctx, c.Socks) != nil || probe(ctx, c.httpClient()) != nil {
				return errors.New("SOCKS5 probe failed")
			}
			return c.Login(ctx, args[1])
		}
	}
	credential, e := secret(c.APISecret)
	if e != nil {
		return e
	}
	s := &service{Config: c, http: c.httpClient(), api: proxy.New(c.WebAPI, credential)}
	switch args[0] {
	case "subscribe":
		if len(args) != 2 {
			return errors.New("subscribe requires private URL file")
		}
		u, e := secret(args[1])
		if e != nil {
			return e
		}
		if !strings.HasPrefix(u, "https://") || s.api.Subscribe(ctx, u) != nil {
			return errors.New("subscription failed")
		}
		if s.health(ctx) != nil {
			return errors.New("subscription imported; select and verify a node")
		}
		return nil
	case "nodes":
		v, e := s.nodes(ctx)
		if e != nil {
			return errors.New("query failed")
		}
		fmt.Println(v)
		return nil
	case "switch":
		if len(args) != 2 || s.api.Switch(ctx, args[1]) != nil {
			return errors.New("node switch failed")
		}
		if s.health(ctx) != nil {
			return errors.New("node verification failed")
		}
		return nil
	case "health":
		if s.health(ctx) != nil {
			return errors.New("WebAPI or Telegram proxy unavailable")
		}
		fmt.Println("WebAPI and proxied Telegram reachable")
		return nil
	case "serve":
	default:
		return invalid
	}
	token, e := secret(c.BotSecret)
	if e != nil {
		return e
	}
	if e = os.MkdirAll(c.Stage, 0700); e != nil {
		return e
	}
	s.q, e = openDB(filepath.Join(c.Data, "tasks.db"))
	if e != nil {
		return e
	}
	defer s.q.Close()
	stopDelivery := s.watchArchiveDeliveries(ctx)
	defer stopDelivery()
	if err := s.prepareBot(token); err != nil {
		return err
	}
	return s.runBot(ctx, v, func(string) {})
}

// Block new Bot API requests while the monitor has revoked connectivity.
type verifiedBotClient struct{ s *service }

func (c verifiedBotClient) Do(r *http.Request) (*http.Response, error) {
	if !c.s.online.Load() {
		wait(r.Context(), time.Second)
		return nil, errors.New("proxy offline")
	}
	return c.s.http.Do(r)
}
func (s *service) prepareBot(token string) error {
	b, e := bot.New(token, bot.WithSkipGetMe(), bot.WithHTTPClient(30*time.Second, verifiedBotClient{s}), bot.WithNotAsyncHandlers(), bot.WithDefaultHandler(s.handle), bot.WithErrorsHandler(func(error) { slog.Warn("bot polling failed"); s.eventsLog.limited("bot_error", "") }))
	if e != nil {
		return errors.New("bot initialization failed")
	}
	s.bot = b
	return nil
}
func (s *service) runBot(ctx context.Context, v string, ready func(string)) error {
	b := s.bot
	ctx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	defer func() { cancel(); wg.Wait() }()
	wg.Go(func() { s.archives(ctx) })
	wg.Go(func() { s.monitor(ctx) })
	for ctx.Err() == nil {
		if s.online.Load() {
			me, err := b.GetMe(ctx)
			if err == nil {
				s.username = me.Username
				ready(me.Username)
				s.eventsLog.emit("bot_ready", "")
				break
			}
			slog.Warn("check bot token or proxy")
			s.eventsLog.limited("bot_error", "")
		}
		wait(ctx, 5*time.Second)
	}
	if ctx.Err() != nil {
		return nil
	}
	wg.Go(func() { s.downloads(ctx) })
	wg.Go(func() { s.archivePromptLoop(ctx) })
	slog.Info("TeleVault ready", "tdl", v)
	b.Start(ctx)
	return nil
}
