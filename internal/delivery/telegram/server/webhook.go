package server

import (
	"context"
	"crypto/rand"
	"encoding/json/v2"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/mymmrac/telego"

	"github.com/danzori-dev/queue-manager/internal/application/queue"
)

const (
	webhookReadHeaderTimeout = 10 * time.Second
	webhookUpdateBuffer      = 128
)

type WebhookConfig struct {
	URL    string
	Path   string
	Listen string
}

type webhookJoin struct {
	req  queue.NewJoinRequest
	done chan error
}

func (s *Server) runWebhook(parent context.Context) error {
	webhookURL, err := url.JoinPath(s.cfg.Webhook.URL, s.cfg.Webhook.Path)
	if err != nil {
		return fmt.Errorf("build webhook url: %w", err)
	}

	var lc net.ListenConfig

	ln, err := lc.Listen(parent, "tcp", s.cfg.Webhook.Listen)
	if err != nil {
		return fmt.Errorf("listen webhook: %w", err)
	}

	defer func() {
		_ = ln.Close()
	}()

	ctx, cancel := context.WithCancelCause(parent)

	var wg sync.WaitGroup

	defer func() {
		cancel(nil)
		wg.Wait()
	}()

	secret := rand.Text()
	httpSrv := &http.Server{
		ReadHeaderTimeout: webhookReadHeaderTimeout,
		BaseContext: func(net.Listener) context.Context {
			return ctx
		},
	}

	defer func() {
		_ = httpSrv.Close()
	}()

	joins := make(chan webhookJoin)
	ordinary := make(chan telego.Update, webhookUpdateBuffer)
	updates := make(chan telego.Update)

	register := telego.WebhookHTTPServer(httpSrv, s.cfg.Webhook.Path, secret)
	if err := register(s.webhookHandler(joins, ordinary)); err != nil {
		return fmt.Errorf("register webhook handler: %w", err)
	}

	setCtx, cancelSet := context.WithTimeout(parent, s.cfg.APITimeout)
	err = s.bot.SetWebhook(
		setCtx, &telego.SetWebhookParams{
			URL:            webhookURL,
			AllowedUpdates: allowedUpdates(),
			SecretToken:    secret,
		},
	)

	cancelSet()

	if err != nil {
		return fmt.Errorf("set webhook: %w", err)
	}

	wg.Go(
		func() {
			s.saveWebhookJoins(ctx, joins)
		},
	)

	wg.Go(
		func() {
			forwardWebhookUpdates(ctx, ordinary, updates)
		},
	)

	wg.Go(
		func() {
			if err := httpSrv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
				cancel(fmt.Errorf("serve webhook: %w", err))
			}
		},
	)

	s.log.InfoContext(
		ctx, "telegram webhook set",
		slog.String("url", webhookURL),
		slog.String("listen", s.cfg.Webhook.Listen),
	)

	shutdown := func(stopCtx context.Context) {
		cancel(nil)

		if err := httpSrv.Shutdown(stopCtx); err != nil {
			s.log.WarnContext(
				ctx, "shutdown webhook server",
				slog.Any("err", err),
			)

			_ = httpSrv.Close()
		}
	}

	if err := s.serve(ctx, updates, shutdown); err != nil {
		return err
	}

	return context.Cause(ctx)
}

func (s *Server) webhookHandler(joins chan<- webhookJoin, ordinary chan<- telego.Update) telego.WebhookHandler {
	return func(ctx context.Context, data []byte) error {
		var update telego.Update
		if err := json.Unmarshal(data, &update); err != nil {
			return fmt.Errorf("decode webhook update: %w", err)
		}

		if req, ok := s.parseJoin(update); ok {
			return submitWebhookJoin(ctx, joins, req)
		}

		select {
		case <-ctx.Done():
			return ctx.Err()

		case ordinary <- update:
			return nil
		}
	}
}

func (s *Server) saveWebhookJoins(ctx context.Context, joins <-chan webhookJoin) {
	for {
		select {
		case <-ctx.Done():
			return

		case item := <-joins:
			err := s.joins.Enqueue(ctx, item.req)
			if err != nil && ctx.Err() == nil {
				s.log.WarnContext(
					ctx, "save webhook join",
					slog.Int64("event_id", item.req.EventID),
					slog.Int64("user_id", item.req.UserID),
					slog.Any("err", err),
				)
			}

			item.done <- err
		}
	}
}

func submitWebhookJoin(ctx context.Context, joins chan<- webhookJoin, req queue.NewJoinRequest) error {
	item := webhookJoin{
		req:  req,
		done: make(chan error, 1),
	}

	select {
	case <-ctx.Done():
		return ctx.Err()

	case joins <- item:
	}

	select {
	case <-ctx.Done():
		return ctx.Err()

	case err := <-item.done:
		return err
	}
}

func forwardWebhookUpdates(ctx context.Context, ordinary <-chan telego.Update, updates chan<- telego.Update) {
	defer close(updates)

	for {
		select {
		case <-ctx.Done():
			return

		case update := <-ordinary:
			select {
			case <-ctx.Done():
				return

			case updates <- update.WithContext(ctx):
			}
		}
	}
}
