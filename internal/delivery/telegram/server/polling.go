package server

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/mymmrac/telego"
	"golang.org/x/sync/errgroup"

	"github.com/danzori-dev/queue-manager/internal/application/queue"
	"github.com/danzori-dev/queue-manager/internal/delivery/telegram/callback"
)

const pollingOffsetLifetime = 24 * time.Hour

func (s *Server) runPolling(ctx context.Context) error {
	for {
		err := s.pollOnce(ctx)
		if ctx.Err() != nil {
			return err
		}

		s.log.ErrorContext(
			ctx, "polling loop stopped unexpectedly, reconnecting",
			slog.Duration("delay", s.cfg.ReconnectDelay),
			slog.Any("err", err),
		)

		if err := waitPollingRetry(ctx, s.cfg.ReconnectDelay); err != nil {
			return err
		}
	}
}

func (s *Server) pollOnce(parent context.Context) error {
	if err := s.deleteWebhook(parent); err != nil {
		return err
	}

	g, ctx := errgroup.WithContext(parent)
	updates := make(chan telego.Update)

	g.Go(
		func() error {
			return s.serve(ctx, updates, nil)
		},
	)

	g.Go(
		func() error {
			defer close(updates)

			return s.pollUpdates(ctx, updates)
		},
	)

	return g.Wait()
}

func (s *Server) pollUpdates(ctx context.Context, updates chan<- telego.Update) error {
	params := &telego.GetUpdatesParams{
		Timeout:        s.cfg.PollTimeout,
		AllowedUpdates: allowedUpdates(),
	}

	var lastBatch time.Time

	for ctx.Err() == nil {
		if params.Offset != 0 && time.Since(lastBatch) >= pollingOffsetLifetime {
			params.Offset = 0
		}

		batch, err := s.bot.GetUpdates(ctx, params)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}

			s.log.WarnContext(
				ctx, "get updates",
				slog.Any("err", err),
			)

			if err := waitPollingRetry(ctx, s.cfg.RetryTimeout); err != nil {
				return err
			}

			continue
		}

		if len(batch) == 0 {
			params.Offset = 0

			continue
		}

		lastBatch = time.Now()

		for _, update := range batch {
			if err := s.dispatchUpdate(ctx, update, updates); err != nil {
				return err
			}
		}

		params.Offset = batch[len(batch)-1].UpdateID + 1
	}

	return ctx.Err()
}

func (s *Server) dispatchUpdate(ctx context.Context, update telego.Update, updates chan<- telego.Update) error {
	if req, ok := s.parseJoin(update); ok {
		return s.enqueueJoin(ctx, req)
	}

	select {
	case <-ctx.Done():
		return ctx.Err()

	case updates <- update.WithContext(ctx):
		return nil
	}
}

func (s *Server) enqueueJoin(ctx context.Context, req queue.NewJoinRequest) error {
	for ctx.Err() == nil {
		err := s.joins.Enqueue(ctx, req)
		if err == nil {
			return nil
		}

		if ctx.Err() != nil {
			return ctx.Err()
		}

		s.log.WarnContext(
			ctx, "retry enqueue join",
			slog.Int64("event_id", req.EventID),
			slog.Int64("user_id", req.UserID),
			slog.Any("err", err),
		)

		if err := waitPollingRetry(ctx, s.cfg.RetryTimeout); err != nil {
			return err
		}
	}

	return ctx.Err()
}

func (s *Server) parseJoin(update telego.Update) (queue.NewJoinRequest, bool) {
	query := update.CallbackQuery
	if query == nil || query.Message == nil {
		return queue.NewJoinRequest{}, false
	}

	action, err := callback.ParseAction(query.Data)
	if err != nil || action.Kind != callback.ActionJoin {
		return queue.NewJoinRequest{}, false
	}

	return queue.NewJoinRequest{
		CallbackQueryID: query.ID,
		EventID:         action.EventID,
		UserID:          query.From.ID,
		Username:        query.From.Username,
	}, true
}

func (s *Server) deleteWebhook(ctx context.Context) error {
	reqCtx, cancel := context.WithTimeout(ctx, s.cfg.APITimeout)
	defer cancel()

	if err := s.bot.DeleteWebhook(reqCtx, &telego.DeleteWebhookParams{DropPendingUpdates: false}); err != nil {
		return fmt.Errorf("delete webhook: %w", err)
	}

	return nil
}

func waitPollingRetry(ctx context.Context, delay time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()

	case <-time.After(delay):
		return nil
	}
}
