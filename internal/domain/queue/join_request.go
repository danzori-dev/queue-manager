package queue

type JoinRequestStatus string

const (
	JoinRequestPending JoinRequestStatus = "pending"
	JoinRequestApplied JoinRequestStatus = "applied"
	JoinRequestFailed  JoinRequestStatus = "failed"
)
