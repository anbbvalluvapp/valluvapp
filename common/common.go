package common

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"time"
)

// =============================================================================
// DOMAIN TYPES & CONTRACTS
// =============================================================================

const MODULE_NAME = "common"

type APIResponse struct {
	Status  string      `json:"status"`
	Data    interface{} `json:"data,omitempty"`
	Error   string      `json:"error,omitempty"`
	Message string      `json:"message,omitempty"`
}

type UIModel struct {
	ID      string             `json:"id"`
	Title   string             `json:"title"`
	Fields  []FieldDefinition  `json:"fields"`
	Actions []ActionDefinition `json:"actions"`
}

type FieldDefinition struct {
	ID          string   `json:"id"`
	Type        string   `json:"type"`
	Label       string   `json:"label"`
	Placeholder string   `json:"placeholder"`
	Options     []string `json:"options,omitempty"`
}

type ActionDefinition struct {
	ID      string `json:"id"`
	Label   string `json:"label"`
	Variant string `json:"variant"`
}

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

type UserStore interface {
	ValidateCredentials(tenantId, userId, password string) (*User, error)
	GetUserByID(userId string) (*User, error)
}

type TokenClaims struct {
	UserID    string    `json:"userId"`
	Username  string    `json:"username"`
	ExpiresAt time.Time `json:"expiresAt"`
}

func HashWithSHA256(text string) string {
	h := sha256.New()
	h.Write([]byte(text))
	return hex.EncodeToString(h.Sum(nil))
}

func firstN(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		r = r[:n]
	}
	return string(r)
}

// CreateUserID builds an ID from the first 3 chars of first
// and the first 8 chars of second.
func CreateUserID(firstName, secondName string) string {
	return strings.ToLower(firstN(firstName, 3) + firstN(secondName, 8))
}
