package modules

import (
	"context"
	"time"
	"valluvapp/core"
	"valluvapp/dmodels/coremodel"
)

// FetchSelfCareUserByLoginID loads an active, in-window SelfCareUser record by LoginId.
func FetchSelfCareUserByLoginID(ctx context.Context, loginID string) (*coremodel.SelfCareUser, core.Err) {
	return fetchSelfCareUserByLoginID(ctx, loginID)
}

// FetchSelfCareUserByID loads an active, in-window SelfCareUser record by primary key.
func FetchSelfCareUserByID(ctx context.Context, id uint64) (*coremodel.SelfCareUser, core.Err) {
	return fetchSelfCareUserByID(ctx, id)
}

// ValidateSelfCareCredentials verifies a customer's LoginId and password against SelfCareUser + SelfCarePassword.
func ValidateSelfCareCredentials(ctx context.Context, mnemonic, loginId, password string) (*coremodel.SelfCareUser, core.Err) {
	return validateSelfCareCredentials(ctx, mnemonic, loginId, password)
}

// FetchLatestSelfCarePasswordHashByPK returns the most recent password hash for a SelfCareUser PK.
func FetchLatestSelfCarePasswordHashByPK(ctx context.Context, scuPK uint64) (string, core.Err) {
	return fetchLatestAccountPasswordHashByPK(ctx, selfCarePasswordSpec, scuPK)
}

// ChangeSelfCarePassword verifies currentPassword, rejects reuse against recent SelfCarePassword history,
// hashes newPassword, and rotates the password transactionally.
func ChangeSelfCarePassword(ctx context.Context, mnemonic, loginId, currentPassword, newPassword string) (time.Time, core.Err) {
	return changeAccountPassword(ctx, selfCarePasswordSpec, mnemonic, loginId, currentPassword, newPassword)
}

// ChangeSelfCarePasswordWithHash verifies currentPassword and rotates SelfCarePassword transactionally.
func ChangeSelfCarePasswordWithHash(ctx context.Context, mnemonic, loginId, currentPassword, newPasswordHash string) (time.Time, core.Err) {
	return changeAccountPasswordWithHash(ctx, selfCarePasswordSpec, mnemonic, loginId, currentPassword, newPasswordHash)
}
