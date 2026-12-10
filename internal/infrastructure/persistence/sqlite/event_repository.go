package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	trmsql "github.com/avito-tech/go-transaction-manager/drivers/sql/v2"
	"github.com/avito-tech/go-transaction-manager/trm/v2"

	domain "github.com/danzori-dev/queue-manager/internal/domain/queue"
)

type EventRepository struct {
	db        *sql.DB
	txManager trm.Manager
	timeout   time.Duration
}

func NewEventRepository(db *sql.DB, txManager trm.Manager, timeout time.Duration) *EventRepository {
	return &EventRepository{
		db:        db,
		txManager: txManager,
		timeout:   timeout,
	}
}

func (r *EventRepository) Create(ctx context.Context, event domain.Event) (int64, error) {
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()

	db := trmsql.DefaultCtxGetter.DefaultTrOrDB(ctx, r.db)

	const query = `
		INSERT INTO events (chat_id, thread_id, title, status)
		VALUES (?, ?, ?, ?)
		RETURNING id
	`

	var id int64

	err := db.QueryRowContext(ctx, query, event.ChatID, event.ThreadID, event.Title, string(event.Status)).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("insert event: %w", err)
	}

	return id, nil
}

func (r *EventRepository) CreateWithCarry(ctx context.Context, event domain.Event, selection domain.CarrySelection) (
	int64, []domain.Entry, error,
) {
	if selection.FromPos < 1 || len(selection.Places) == 0 {
		return 0, nil, domain.ErrCarryPosition
	}

	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()

	const (
		insertEvent = `
			INSERT INTO events (chat_id, thread_id, title, status)
			VALUES (?, ?, ?, ?)
			RETURNING id
		`

		insertEntry = `
			INSERT INTO queue_entries (event_id, user_id, username, sort_key)
			VALUES (?, ?, ?, ?)
		`
	)

	var (
		id     int64
		copied []domain.Entry
	)

	err := r.txManager.Do(
		ctx, func(ctx context.Context) error {
			db := trmsql.DefaultCtxGetter.DefaultTrOrDB(ctx, r.db)

			source, err := carryEventInTx(ctx, db, selection.FromID)
			if err != nil {
				return err
			}

			if source.Status != domain.StatusClosed {
				return domain.ErrCarrySourceOpen
			}

			entries, err := carryEntriesInTx(ctx, db, selection.FromID)
			if err != nil {
				return err
			}

			places := domain.Places(entries)
			if selection.FromPos > len(places) {
				return domain.ErrCarryPosition
			}

			selected := places[selection.FromPos-1:]
			if !sameCarryPlaces(selected, selection.Places) {
				return domain.ErrCarryChanged
			}

			err = db.
				QueryRowContext(ctx, insertEvent, event.ChatID, event.ThreadID, event.Title, string(event.Status)).
				Scan(&id)
			if err != nil {
				return fmt.Errorf("insert event: %w", err)
			}

			for i, place := range selected {
				for _, entry := range place {
					entry.SortKey = int64(i + 1)

					_, err := db.ExecContext(ctx, insertEntry, id, entry.UserID, entry.Username, entry.SortKey)
					if err != nil {
						return fmt.Errorf("insert carried entry: %w", err)
					}

					copied = append(copied, entry)
				}
			}

			return nil
		},
	)
	if err != nil {
		return 0, nil, err
	}

	return id, copied, nil
}

func (r *EventRepository) Get(ctx context.Context, eventID int64) (domain.Event, error) {
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()

	db := trmsql.DefaultCtxGetter.DefaultTrOrDB(ctx, r.db)

	const query = `
		SELECT id, chat_id, thread_id, message_id, title, status
		FROM events
		WHERE id = ?
	`

	event, err := scanEvent(db.QueryRowContext(ctx, query, eventID))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return domain.Event{}, domain.ErrEventNotFound
		}

		return domain.Event{}, fmt.Errorf("query event: %w", err)
	}

	return event, nil
}

func (r *EventRepository) List(ctx context.Context) ([]domain.Event, error) {
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()

	const query = `
		SELECT id, chat_id, thread_id, message_id, title, status
		FROM events
		ORDER BY id DESC
	`

	events, err := r.queryEvents(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("query events: %w", err)
	}

	return events, nil
}

func (r *EventRepository) ListOpenIDs(ctx context.Context) ([]int64, error) {
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()

	db := trmsql.DefaultCtxGetter.DefaultTrOrDB(ctx, r.db)

	const query = `
		SELECT id
		FROM events
		WHERE status = 'open' AND message_id IS NOT NULL
		ORDER BY id
	`

	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("query open events: %w", err)
	}

	defer func() {
		_ = rows.Close()
	}()

	var ids []int64

	for rows.Next() {
		var id int64

		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scan event id: %w", err)
		}

		ids = append(ids, id)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate open events: %w", err)
	}

	return ids, nil
}

func (r *EventRepository) ListOpenWithUser(ctx context.Context, userID int64) ([]domain.Event, error) {
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()

	const query = `
		SELECT e.id, e.chat_id, e.thread_id, e.message_id, e.title, e.status
		FROM events AS e
		JOIN queue_entries AS q
		    ON q.event_id = e.id
		WHERE e.status = 'open' AND e.message_id IS NOT NULL AND q.user_id = ?
		ORDER BY e.id
	`

	events, err := r.queryEvents(ctx, query, userID)
	if err != nil {
		return nil, fmt.Errorf("query open events with user: %w", err)
	}

	return events, nil
}

func (r *EventRepository) SetMessageID(ctx context.Context, eventID int64, messageID int) error {
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()

	db := trmsql.DefaultCtxGetter.DefaultTrOrDB(ctx, r.db)

	const query = `
		UPDATE events
		SET message_id = ?
		WHERE id = ?
	`

	result, err := db.ExecContext(ctx, query, messageID, eventID)
	if err != nil {
		return fmt.Errorf("update event message id: %w", err)
	}

	count, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("read affected rows: %w", err)
	}

	if count == 0 {
		return domain.ErrEventNotFound
	}

	return nil
}

func (r *EventRepository) SetStatus(ctx context.Context, eventID int64, status domain.Status) error {
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()

	db := trmsql.DefaultCtxGetter.DefaultTrOrDB(ctx, r.db)

	const query = `
		UPDATE events
		SET status = ?,
		    closed_at = CASE WHEN ? = 'closed' THEN unixepoch() END
		WHERE id = ?
	`

	if _, err := db.ExecContext(ctx, query, string(status), string(status), eventID); err != nil {
		return fmt.Errorf("update event status: %w", err)
	}

	return nil
}

func (r *EventRepository) SetTitle(ctx context.Context, eventID int64, title string) error {
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()

	db := trmsql.DefaultCtxGetter.DefaultTrOrDB(ctx, r.db)

	const query = `
		UPDATE events
		SET title = ?
		WHERE id = ?
	`

	if _, err := db.ExecContext(ctx, query, title, eventID); err != nil {
		return fmt.Errorf("update event title: %w", err)
	}

	return nil
}

func (r *EventRepository) Delete(ctx context.Context, eventID int64) error {
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()

	const (
		deleteEntriesQuery = `
			DELETE FROM queue_entries
			WHERE event_id = ?
		`

		deleteEventQuery = `
			DELETE FROM events
			WHERE id = ?
		`
	)

	return r.txManager.Do(
		ctx, func(ctx context.Context) error {
			db := trmsql.DefaultCtxGetter.DefaultTrOrDB(ctx, r.db)

			if _, err := db.ExecContext(ctx, deleteEntriesQuery, eventID); err != nil {
				return fmt.Errorf("delete entries: %w", err)
			}

			if _, err := db.ExecContext(ctx, deleteEventQuery, eventID); err != nil {
				return fmt.Errorf("delete event: %w", err)
			}

			return nil
		},
	)
}

func (r *EventRepository) DeleteClosedBefore(ctx context.Context, before time.Time) ([]domain.Event, error) {
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()

	const (
		deleteEntriesQuery = `
			DELETE FROM queue_entries
			WHERE event_id IN (SELECT id FROM events WHERE status = 'closed' AND closed_at < ?)
		`

		deleteEventsQuery = `
			DELETE FROM events
			WHERE status = 'closed' AND closed_at < ?
			RETURNING id, title
		`
	)

	cutoff := before.Unix()

	var events []domain.Event

	err := r.txManager.Do(
		ctx, func(ctx context.Context) error {
			db := trmsql.DefaultCtxGetter.DefaultTrOrDB(ctx, r.db)

			if _, err := db.ExecContext(ctx, deleteEntriesQuery, cutoff); err != nil {
				return fmt.Errorf("delete entries: %w", err)
			}

			rows, err := db.QueryContext(ctx, deleteEventsQuery, cutoff)
			if err != nil {
				return fmt.Errorf("delete events: %w", err)
			}
			defer rows.Close()

			for rows.Next() {
				var (
					eventID int64
					title   string
				)

				if err := rows.Scan(&eventID, &title); err != nil {
					return fmt.Errorf("scan row: %w", err)
				}

				events = append(
					events, domain.Event{
						ID:    eventID,
						Title: title,
					},
				)
			}

			if err := rows.Err(); err != nil {
				return fmt.Errorf("iterate rows: %w", err)
			}

			return nil
		},
	)
	if err != nil {
		return nil, err
	}

	return events, nil
}

func (r *EventRepository) queryEvents(ctx context.Context, query string, args ...any) ([]domain.Event, error) {
	db := trmsql.DefaultCtxGetter.DefaultTrOrDB(ctx, r.db)

	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}

	defer func() {
		_ = rows.Close()
	}()

	var events []domain.Event

	for rows.Next() {
		event, err := scanEvent(rows)
		if err != nil {
			return nil, fmt.Errorf("scan event: %w", err)
		}

		events = append(events, event)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate events: %w", err)
	}

	return events, nil
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanEvent(row rowScanner) (domain.Event, error) {
	var (
		event     domain.Event
		messageID sql.NullInt64
		status    string
	)

	if err := row.Scan(&event.ID, &event.ChatID, &event.ThreadID, &messageID, &event.Title, &status); err != nil {
		return domain.Event{}, err
	}

	event.MessageID = int(messageID.Int64)
	event.Status = domain.Status(status)

	return event, nil
}
