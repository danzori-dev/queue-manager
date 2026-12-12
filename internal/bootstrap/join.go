package bootstrap

import (
	"context"
	"log/slog"

	"github.com/danzori-dev/queue-manager/internal/application/queue"
	"github.com/danzori-dev/queue-manager/internal/delivery/telegram/handler"
	"github.com/danzori-dev/queue-manager/internal/delivery/telegram/server/middleware"
	"github.com/danzori-dev/queue-manager/internal/domain/access"
	domain "github.com/danzori-dev/queue-manager/internal/domain/queue"
	"github.com/danzori-dev/queue-manager/internal/worker/join"
)

type joinDeps struct {
	Repo      join.Repository
	Queues    *queue.Service
	Handlers  handler.Handlers
	Roles     middleware.RoleResolver
	Students  middleware.StudentLookup
	Limiter   *middleware.Limiter
	Scheduler queue.RenderScheduler
	Log       *slog.Logger
}

func newJoinWorker(d joinDeps) *join.Worker {
	check := func(userID int64) error {
		role := middleware.ResolveRole(d.Roles, d.Students, userID)
		if !role.AtLeast(access.RoleStudent) {
			return access.ErrNotWhitelisted
		}

		if !d.Limiter.Allow(userID, role) {
			return access.ErrRateLimited
		}

		return nil
	}

	after := func(ctx context.Context, req queue.JoinRequest, outcome join.Outcome) {
		if outcome.Status == domain.JoinRequestApplied {
			switch {
			case outcome.Result == nil:
				d.Scheduler.Schedule(req.EventID)

			case !outcome.Result.Already:
				d.Queues.OnParticipantJoined(ctx, req.EventID, req.UserID, outcome.Result.Position)

			default:
			}
		}

		err := d.Handlers.Queue.AnswerJoin(ctx, req.CallbackQueryID, outcome.Result, outcome.Reason)
		if err != nil && ctx.Err() == nil {
			d.Log.WarnContext(
				ctx, "answer join callback",
				slog.Int64("seq", req.Seq),
				slog.Int64("event_id", req.EventID),
				slog.Any("err", err),
			)
		}
	}

	return join.New(
		join.Deps{
			Repo:  d.Repo,
			Check: check,
			After: after,
			Log:   d.Log,
		},
	)
}
