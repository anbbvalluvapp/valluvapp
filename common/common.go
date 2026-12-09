package common

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"strings"

	"golang.org/x/crypto/bcrypt"
)

// =============================================================================
// DOMAIN TYPES & CONTRACTS
// =============================================================================

const (
	MODULE_NAME       = "common"
	MinPasswordLength = 8
)

// --- Identity Layer ---

type User struct {
	Id           uint64         `json:"id,omitempty"`
	Mnemonic     string         `json:"tenantId"`
	UserID       string         `json:"userId"`
	Username     string         `json:"username"`
	Role         string         `json:"role"`
	AuthProvider string         `json:"authProvider,omitempty"`
	Preferences  map[string]any `json:"preferences,omitempty"`
}

func HashWithSHA256(text string) string {
	h := sha256.New()
	h.Write([]byte(text))
	return hex.EncodeToString(h.Sum(nil))
}

// IsBcryptHash reports whether stored looks like a standard 60-char bcrypt hash.
func IsBcryptHash(stored string) bool {
	s := strings.TrimSpace(stored)
	return len(s) == 60 && (strings.HasPrefix(s, "$2a$") || strings.HasPrefix(s, "$2b$") || strings.HasPrefix(s, "$2y$"))
}

// HashPassword hashes plaintext using salted bcrypt at DefaultCost.
func HashPassword(plaintext string) (string, error) {
	h, err := bcrypt.GenerateFromPassword([]byte(plaintext), bcrypt.DefaultCost)
	if err != nil {
		return "", err
	}
	return string(h), nil
}

// VerifyPassword verifies plaintext against storedHash (bcrypt or legacy unsalted SHA-256).
// When a legacy SHA-256 hash matches, needsUpgrade is true so callers can transparently rehash.
func VerifyPassword(storedHash, plaintext string) (ok bool, needsUpgrade bool) {
	stored := strings.TrimSpace(storedHash)
	if stored == "" {
		return false, false
	}
	if IsBcryptHash(stored) {
		return bcrypt.CompareHashAndPassword([]byte(stored), []byte(plaintext)) == nil, false
	}
	legacy := HashWithSHA256(plaintext)
	matched := subtle.ConstantTimeCompare([]byte(strings.ToLower(stored)), []byte(legacy)) == 1
	return matched, matched
}

// CreateUserID builds an ID from the first 3 chars of first
// and the first 8 chars of second.
func CreateUserID(firstName, secondName string) string {
	return strings.ToLower(firstN(firstName, 3) + firstN(secondName, 8))
}
