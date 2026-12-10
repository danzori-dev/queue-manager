package sqlite

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"fmt"
	"time"

	trmsql "github.com/avito-tech/go-transaction-manager/drivers/sql/v2"
	"github.com/avito-tech/go-transaction-manager/trm/v2"
)

type StudentRepository struct {
	db        *sql.DB
	txManager trm.Manager
	timeout   time.Duration
}

func NewStudentRepository(db *sql.DB, txManager trm.Manager, timeout time.Duration) *StudentRepository {
	return &StudentRepository{
		db:        db,
		txManager: txManager,
		timeout:   timeout,
	}
}

func (r *StudentRepository) ReplaceAll(ctx context.Context, students map[int64]string) error {
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()

	payload, err := json.Marshal(students)
	if err != nil {
		return fmt.Errorf("marshal students: %w", err)
	}

	const insert = `
		INSERT INTO students (user_id, name)
		SELECT cast(key AS integer), value
		FROM json_each(?)
	`

	return r.txManager.Do(
		ctx, func(ctx context.Context) error {
			db := trmsql.DefaultCtxGetter.DefaultTrOrDB(ctx, r.db)

			if _, err := db.ExecContext(ctx, `DELETE FROM students`); err != nil {
				return fmt.Errorf("delete students: %w", err)
			}

			if _, err := db.ExecContext(ctx, insert, string(payload)); err != nil {
				return fmt.Errorf("insert students: %w", err)
			}

			return nil
		},
	)
}

func (r *StudentRepository) LoadAll(ctx context.Context) (map[int64]string, error) {
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()

	db := trmsql.DefaultCtxGetter.DefaultTrOrDB(ctx, r.db)

	const query = `
		SELECT user_id, name
		FROM students
	`

	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("query students: %w", err)
	}

	defer func() {
		_ = rows.Close()
	}()

	students := make(map[int64]string)

	for rows.Next() {
		var (
			id   int64
			name string
		)

		if err := rows.Scan(&id, &name); err != nil {
			return nil, fmt.Errorf("scan student: %w", err)
		}

		students[id] = name
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate students: %w", err)
	}

	return students, nil
}
