package queue

import (
	domain "github.com/danzori-dev/queue-manager/internal/domain/queue"
	"github.com/danzori-dev/queue-manager/internal/domain/student"
)

type JoinResult struct {
	Position int
	Already  bool
}

type NewJoinRequest struct {
	CallbackQueryID string
	EventID         int64
	UserID          int64
	Username        string
}

type JoinRequest struct {
	Seq             int64
	CallbackQueryID string
	EventID         int64
	UserID          int64
	Username        string
}

type View struct {
	Event domain.Event
	Lines []Line
}

type Line struct {
	Position int
	UserID   int64
	Name     string
	UserName string
}

type CarryPlan struct {
	From  domain.Event
	To    domain.Event
	Lines []Line
}

type Removal struct {
	Event     domain.Event
	ActorName string
	UserID    int64
	UserName  string
}

type Swap struct {
	domain.SwapRequest

	FromName string
	ToName   string
}

type Invite struct {
	domain.InviteRequest

	FromName string
	ToName   string
}

type InviteCandidates struct {
	Event    domain.Event
	Position int
	Students []student.Student
}
