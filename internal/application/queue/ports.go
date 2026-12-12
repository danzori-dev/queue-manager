package queue

import (
	"context"
	"log/slog"
	"time"

	domain "github.com/danzori-dev/queue-manager/internal/domain/queue"
	"github.com/danzori-dev/queue-manager/internal/domain/student"
)

type EventRepository interface {
	Create(ctx context.Context, event domain.Event) (int64, error)
	CreateWithCarry(ctx context.Context, event domain.Event, selection domain.CarrySelection) (int64, []domain.Entry, error)
	Get(ctx context.Context, eventID int64) (domain.Event, error)
	List(ctx context.Context) ([]domain.Event, error)
	ListOpenIDs(ctx context.Context) ([]int64, error)
	ListOpenWithUser(ctx context.Context, userID int64) ([]domain.Event, error)
	SetMessageID(ctx context.Context, eventID int64, messageID int) error
	SetStatus(ctx context.Context, eventID int64, status domain.Status) error
	SetTitle(ctx context.Context, eventID int64, title string) error
	Delete(ctx context.Context, eventID int64) error
	DeleteClosedBefore(ctx context.Context, before time.Time) ([]domain.Event, error)
}

type EntryRepository interface {
	Add(ctx context.Context, eventID, userID int64, username string) (bool, error)
	AddToOpenEvent(ctx context.Context, eventID, userID int64, username string) (bool, error)
	Remove(ctx context.Context, eventID, userID int64) (bool, error)
	Position(ctx context.Context, eventID, userID int64) (int, error)
	List(ctx context.Context, eventID int64) ([]domain.Entry, error)
	SwapWithNext(ctx context.Context, eventID, userID int64) error
	Prepend(ctx context.Context, fromID, toID int64, fromPos int, expected [][]int64) (int, error)
	SwapSortKeys(ctx context.Context, eventID, userA, userB int64) error
	JoinPlace(ctx context.Context, eventID, userID int64, username string, partnerID int64) error
	DeleteFinishedJoinRequestsBefore(ctx context.Context, before time.Time) (int64, error)
}

type TargetRepository interface {
	SetTarget(ctx context.Context, target domain.Target) error
	Target(ctx context.Context) (domain.Target, error)
}

type StudentDirectory interface {
	Name(userID int64) (string, bool)
	List() []student.Student
}

type Messenger interface {
	Publish(ctx context.Context, view View) (int, error)
	Edit(ctx context.Context, view View) (time.Duration, error)
	Delete(ctx context.Context, event domain.Event) error
	AnnounceRemoval(ctx context.Context, removal Removal)
	AskSwap(ctx context.Context, swap Swap) (int, error)
	AskInvite(ctx context.Context, invite Invite) (int, error)
}

type RenderScheduler interface {
	Schedule(eventID int64)
}

type ActivityRecorder interface {
	Record(userID int64, action string, attrs []slog.Attr)
}
