package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	trmsql "github.com/avito-tech/go-transaction-manager/drivers/sql/v2"

	"github.com/danzori-dev/queue-manager/internal/application/queue"
	domain "github.com/danzori-dev/queue-manager/internal/domain/queue"
)

func (r *EntryRepository) EnqueueJoin(ctx context.Context, req queue.NewJoinRequest) error {
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()

	db := trmsql.DefaultCtxGetter.DefaultTrOrDB(ctx, r.db)

	const query = `
		INSERT INTO join_requests (callback_query_id, event_id, user_id, username)
		VALUES (?, ?, ?, ?)
		ON CONFLICT (callback_query_id) DO NOTHING
	`

	_, err := db.ExecContext(ctx, query, req.CallbackQueryID, req.EventID, req.UserID, req.Username)
	if err != nil {
		return fmt.Errorf("insert join request: %w", err)
	}

	return nil
}

func (r *EntryRepository) NextPendingJoin(ctx context.Context, eventID int64) (queue.JoinRequest, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()

	db := trmsql.DefaultCtxGetter.DefaultTrOrDB(ctx, r.db)

	const query = `
		SELECT seq, callback_query_id, event_id, user_id, username
		FROM join_requests
		WHERE event_id = ? AND status = 'pending'
		ORDER BY seq
		LIMIT 1
	`

	var req queue.JoinRequest

	err := db.
		QueryRowContext(ctx, query, eventID).
		Scan(&req.Seq, &req.CallbackQueryID, &req.EventID, &req.UserID, &req.Username)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return queue.JoinRequest{}, false, nil
		}

		return queue.JoinRequest{}, false, fmt.Errorf("query next pending join: %w", err)
	}

	return req, true, nil
}

func (r *EntryRepository) ListPendingJoinEventIDs(ctx context.Context) ([]int64, error) {
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()

	db := trmsql.DefaultCtxGetter.DefaultTrOrDB(ctx, r.db)

	const query = `
		SELECT DISTINCT event_id
		FROM join_requests
		WHERE status = 'pending'
	`

	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("query pending join event IDs: %w", err)
	}

	defer func() {
		_ = rows.Close()
	}()

	var eventIDs []int64

	for rows.Next() {
		var eventID int64

		if err := rows.Scan(&eventID); err != nil {
			return nil, fmt.Errorf("scan pending join event ID: %w", err)
		}

		eventIDs = append(eventIDs, eventID)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate pending join event IDs: %w", err)
	}

	return eventIDs, nil
}

func (r *EntryRepository) ApplyJoinRequest(ctx context.Context, req queue.JoinRequest) (queue.JoinResult, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()

	const query = `
		UPDATE join_requests
		SET status = ?, finished_at = unixepoch()
		WHERE seq = ? AND status = 'pending'
	`

	var (
		result    queue.JoinResult
		rejection error
	)

	err := r.txManager.Do(
		ctx, func(ctx context.Context) error {
			status := domain.JoinRequestApplied

			added, err := r.AddToOpenEvent(ctx, req.EventID, req.UserID, req.Username)
			if err != nil {
				if !errors.Is(err, domain.ErrEventClosed) && !errors.Is(err, domain.ErrEventNotFound) {
					return err
				}

				status = domain.JoinRequestFailed
				rejection = err
			} else {
				position, err := r.Position(ctx, req.EventID, req.UserID)
				if err != nil {
					return err
				}

				result = queue.JoinResult{
					Position: position,
					Already:  !added,
				}
			}

			db := trmsql.DefaultCtxGetter.DefaultTrOrDB(ctx, r.db)

			update, err := db.ExecContext(ctx, query, status, req.Seq)
			if err != nil {
				return fmt.Errorf("finish join request: %w", err)
			}

			affected, err := update.RowsAffected()
			if err != nil {
				return fmt.Errorf("check finished join request: %w", err)
			}

			if affected == 0 {
				return domain.ErrJoinRequestNotPending
			}

			return nil
		},
	)
	if err != nil {
		return queue.JoinResult{}, false, fmt.Errorf("apply join request: %w", err)
	}

	return result, true, rejection
}

func (r *EntryRepository) FailJoinRequest(ctx context.Context, seq int64) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()

	db := trmsql.DefaultCtxGetter.DefaultTrOrDB(ctx, r.db)

	const query = `
		UPDATE join_requests
		SET status = 'failed', finished_at = unixepoch()
		WHERE seq = ? AND status = 'pending'
	`

	result, err := db.ExecContext(ctx, query, seq)
	if err != nil {
		return false, fmt.Errorf("fail join request: %w", err)
	}

	affected, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("check failed join request: %w", err)
	}

	return affected == 1, nil
}

func (r *EntryRepository) JoinRequestStatus(ctx context.Context, seq int64) (domain.JoinRequestStatus, error) {
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()

	db := trmsql.DefaultCtxGetter.DefaultTrOrDB(ctx, r.db)

	const query = `
		SELECT status
		FROM join_requests
		WHERE seq = ?
	`

	var status domain.JoinRequestStatus
	if err := db.QueryRowContext(ctx, query, seq).Scan(&status); err != nil {
		return "", fmt.Errorf("query join request status: %w", err)
	}

	return status, nil
}

func (r *EntryRepository) DeleteFinishedJoinRequestsBefore(ctx context.Context, before time.Time) (int64, error) {
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()

	db := trmsql.DefaultCtxGetter.DefaultTrOrDB(ctx, r.db)

	const query = `
		DELETE FROM join_requests
		WHERE status IN ('applied', 'failed') 
		  AND finished_at < ?
	`

	result, err := db.ExecContext(ctx, query, before.Unix())
	if err != nil {
		return 0, fmt.Errorf("delete finished join requests: %w", err)
	}

	deleted, err := result.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("count deleted join requests: %w", err)
	}

	return deleted, nil
}
