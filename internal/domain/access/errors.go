package access

import "errors"

var (
	ErrNotWhitelisted = errors.New("user is not whitelisted")
	ErrRateLimited    = errors.New("rate limit exceeded")

	ErrCannotAddSelf      = errors.New("cannot add self as admin")
	ErrCannotRemoveOwner  = errors.New("cannot remove owner")
	ErrAdminAlreadyExists = errors.New("admin already exists")
	ErrAdminNotFound      = errors.New("admin not found")
)
