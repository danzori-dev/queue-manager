package join

import (
	"context"
	"fmt"
	"log/slog"
	"sync"

	"github.com/danzori-dev/queue-manager/internal/application/queue"
	domain "github.com/danzori-dev/queue-manager/internal/domain/queue"
)

const notifyBuffer = 64

type Repository interface {
	EnqueueJoin(ctx context.Context, req queue.NewJoinRequest) error
	NextPendingJoin(ctx context.Context, eventID int64) (queue.JoinRequest, bool, error)
	ListPendingJoinEventIDs(ctx context.Context) ([]int64, error)
	ApplyJoinRequest(ctx context.Context, req queue.JoinRequest) (queue.JoinResult, bool, error)
	FailJoinRequest(ctx context.Context, seq int64) (bool, error)
	JoinRequestStatus(ctx context.Context, seq int64) (domain.JoinRequestStatus, error)
}

type Deps struct {
	Repo  Repository
	Check func(userID int64) error
	After func(context.Context, queue.JoinRequest, Outcome)
	Log   *slog.Logger
}

type Worker struct {
	repo   Repository
	check  func(userID int64) error
	after  func(context.Context, queue.JoinRequest, Outcome)
	log    *slog.Logger
	notify chan int64

	wg sync.WaitGroup
}

func New(d Deps) *Worker {
	return &Worker{
		repo:   d.Repo,
		check:  d.Check,
		after:  d.After,
		log:    d.Log,
		notify: make(chan int64, notifyBuffer),
	}
}

func (w *Worker) Enqueue(ctx context.Context, req queue.NewJoinRequest) error {
	if err := w.repo.EnqueueJoin(ctx, req); err != nil {
		return fmt.Errorf("enqueue join: %w", err)
	}

	return w.notifyEvent(ctx, req.EventID)
}

func (w *Worker) Run(ctx context.Context) error {
	defer w.wg.Wait()

	finished := make(chan int64)
	active := make(map[int64]bool)

	w.wg.Go(
		func() {
			w.resumePending(ctx)
		},
	)

	for {
		select {
		case <-ctx.Done():
			return nil

		case eventID := <-w.notify:
			if _, running := active[eventID]; running {
				active[eventID] = true

				continue
			}

			active[eventID] = false
			w.startEvent(ctx, eventID, finished)

		case eventID := <-finished:
			if active[eventID] {
				active[eventID] = false
				w.startEvent(ctx, eventID, finished)

				continue
			}

			delete(active, eventID)
		}
	}
}

func (w *Worker) notifyEvent(ctx context.Context, eventID int64) error {
	select {
	case <-ctx.Done():
		return ctx.Err()

	case w.notify <- eventID:
		return nil
	}
}

func (w *Worker) resumePending(ctx context.Context) {
	for ctx.Err() == nil {
		ids, err := w.repo.ListPendingJoinEventIDs(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return
			}

			w.log.ErrorContext(
				ctx, "list pending join events",
				slog.Any("err", err),
			)

			if waitRetry(ctx) != nil {
				return
			}

			continue
		}

		for _, id := range ids {
			if err := w.notifyEvent(ctx, id); err != nil {
				return
			}
		}

		return
	}
}

func (w *Worker) startEvent(ctx context.Context, eventID int64, finished chan<- int64) {
	w.wg.Go(
		func() {
			w.drainEvent(ctx, eventID)

			select {
			case <-ctx.Done():
			case finished <- eventID:
			}
		},
	)
}

func (w *Worker) drainEvent(ctx context.Context, eventID int64) {
	for ctx.Err() == nil {
		req, found, err := w.repo.NextPendingJoin(ctx, eventID)
		if err != nil {
			if ctx.Err() != nil {
				return
			}

			w.log.ErrorContext(
				ctx, "get next pending join",
				slog.Int64("event_id", eventID),
				slog.Any("err", err),
			)

			if waitRetry(ctx) != nil {
				return
			}

			continue
		}

		if !found {
			return
		}

		outcome, err := w.process(ctx, req)
		if err != nil {
			if ctx.Err() != nil {
				return
			}

			w.log.ErrorContext(
				ctx, "process join request",
				slog.Int64("seq", req.Seq),
				slog.Int64("event_id", eventID),
				slog.Any("err", err),
			)

			if waitRetry(ctx) != nil {
				return
			}

			continue
		}

		if outcome.Status == "" {
			continue
		}

		w.wg.Go(
			func() {
				w.after(ctx, req, outcome)
			},
		)
	}
}
