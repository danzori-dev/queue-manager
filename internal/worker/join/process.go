package join

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"time"

	"github.com/avito-tech/go-transaction-manager/trm/v2"

	"github.com/danzori-dev/queue-manager/internal/application/queue"
	domain "github.com/danzori-dev/queue-manager/internal/domain/queue"
)

const retryDelay = time.Second

type Outcome struct {
	Status domain.JoinRequestStatus
	Result *queue.JoinResult
	Reason error
}

func (w *Worker) process(ctx context.Context, req queue.JoinRequest) (Outcome, error) {
	if err := w.check(req.UserID); err != nil {
		return w.fail(ctx, req.Seq, err)
	}

	for ctx.Err() == nil {
		result, finalized, err := w.repo.ApplyJoinRequest(ctx, req)
		if finalized {
			if err != nil {
				//nolint:nilerr // A committed rejection is reported through Outcome.Reason.
				return Outcome{
					Status: domain.JoinRequestFailed,
					Reason: err,
				}, nil
			}

			return Outcome{
				Status: domain.JoinRequestApplied,
				Result: &result,
			}, nil
		}

		if ctx.Err() != nil {
			return Outcome{}, ctx.Err()
		}

		if errors.Is(err, trm.ErrBegin) {
			w.log.WarnContext(
				ctx, "retry begin join transaction",
				slog.Int64("seq", req.Seq),
				slog.Any("err", err),
			)

			if err := waitRetry(ctx); err != nil {
				return Outcome{}, err
			}

			continue
		}

		w.log.WarnContext(
			ctx, "join transaction failed",
			slog.Int64("seq", req.Seq),
			slog.Any("err", err),
		)

		if needsStatusCheck(err) {
			return w.resolve(ctx, req.Seq, err)
		}

		if errors.Is(err, domain.ErrJoinRequestNotPending) {
			return Outcome{}, nil
		}

		return w.fail(ctx, req.Seq, err)
	}

	return Outcome{}, ctx.Err()
}

func (w *Worker) fail(ctx context.Context, seq int64, cause error) (Outcome, error) {
	changed, err := w.repo.FailJoinRequest(ctx, seq)
	if err == nil && changed {
		return Outcome{
			Status: domain.JoinRequestFailed,
			Reason: cause,
		}, nil
	}

	if ctx.Err() != nil {
		return Outcome{}, ctx.Err()
	}

	if err != nil {
		w.log.WarnContext(
			ctx, "fail join request",
			slog.Int64("seq", seq),
			slog.Any("err", err),
		)
	}

	return w.resolve(ctx, seq, cause)
}

func (w *Worker) resolve(ctx context.Context, seq int64, cause error) (Outcome, error) {
	for ctx.Err() == nil {
		status, err := w.repo.JoinRequestStatus(ctx, seq)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				w.log.WarnContext(
					ctx, "join request no longer exists",
					slog.Int64("seq", seq),
				)

				return Outcome{}, nil
			}
		} else {
			switch status {
			case domain.JoinRequestApplied, domain.JoinRequestFailed:
				return Outcome{
					Status: status,
				}, nil

			case domain.JoinRequestPending:
				var changed bool

				changed, err = w.repo.FailJoinRequest(ctx, seq)
				if err == nil && changed {
					return Outcome{
						Status: domain.JoinRequestFailed,
						Reason: cause,
					}, nil
				}

			default:
			}
		}

		if err != nil && ctx.Err() == nil {
			w.log.WarnContext(
				ctx, "retry join request reconciliation",
				slog.Int64("seq", seq),
				slog.Any("err", err),
			)
		}

		if err := waitRetry(ctx); err != nil {
			return Outcome{}, err
		}
	}

	return Outcome{}, ctx.Err()
}

func needsStatusCheck(err error) bool {
	return errors.Is(err, trm.ErrCommit) ||
		errors.Is(err, trm.ErrRollback) ||
		errors.Is(err, trm.ErrAlreadyClosed) ||
		errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, context.Canceled)
}

func waitRetry(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()

	case <-time.After(retryDelay):
		return nil
	}
}
