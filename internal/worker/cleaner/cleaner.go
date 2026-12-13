package cleaner

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/danzori-dev/queue-manager/internal/infrastructure/observability/logctx"
)

const firstRunDelay = time.Minute

type Config struct {
	Retention time.Duration
	Interval  time.Duration
}

type Cleaner interface {
	CleanupClosedEvents(ctx context.Context, olderThan time.Duration) (int, error)
	CleanupFinishedJoinRequests(ctx context.Context, olderThan time.Duration) (int64, error)
}

type Worker struct {
	cfg Config
	log *slog.Logger
}

func New(cfg Config, log *slog.Logger) *Worker {
	return &Worker{
		cfg: cfg,
		log: log,
	}
}

func (w *Worker) Run(ctx context.Context, c Cleaner) error {
	timer := time.NewTimer(firstRunDelay)
	defer timer.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil

		case <-timer.C:
			w.cleanup(ctx, c)
			timer.Reset(w.cfg.Interval)
		}
	}
}

func (w *Worker) cleanup(ctx context.Context, c Cleaner) {
	ctx = logctx.WithOp(ctx, "cleanup")

	deletedEvents, eventsErr := c.CleanupClosedEvents(ctx, w.cfg.Retention)
	if ctx.Err() != nil {
		return
	}

	deletedRequests, requestsErr := c.CleanupFinishedJoinRequests(ctx, w.cfg.Retention)
	if ctx.Err() != nil {
		return
	}

	if err := errors.Join(eventsErr, requestsErr); err != nil {
		w.log.ErrorContext(
			ctx, "cleanup failed",
			slog.Any("err", err),
		)

		return
	}

	w.log.InfoContext(
		ctx, "cleanup done",
		slog.Int("deleted_events", deletedEvents),
		slog.Int64("deleted_requests", deletedRequests),
	)
}
