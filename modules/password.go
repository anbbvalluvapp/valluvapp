package modules

import (
	"context"
	"time"
	"valluvapp/core"
)

// AccountKind identifies the target authentication principal for admin password resets.
type AccountKind string

const (
	AccountKindStaff    AccountKind = "user"
	AccountKindSelfCare AccountKind = "self_care_user"

	PasswordHistoryDepth = 5
)

// AdminSetAccountPassword validates newPassword (min length + recent history non-reuse),
// hashes it with bcrypt, and transactionally rotates the active password for the target account.
func AdminSetAccountPassword(ctx context.Context, kind AccountKind, accountPK uint64, newPassword, since, till string) (time.Time, core.Err) {
	return adminSetAccountPassword(ctx, kind, accountPK, newPassword, since, till)
}
