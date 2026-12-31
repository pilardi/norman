// Package credentialstore provides a temporary in-memory credential store with TTL-based cleanup.
package credentialstore

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"sync"
	"time"
)

// CredentialStatus represents the status of a credential request.
type CredentialStatus string

const (
	CredentialStatusPending CredentialStatus = "pending_user_input"
	CredentialStatusReady   CredentialStatus = "ready"
	CredentialStatusUsed    CredentialStatus = "used"
	CredentialStatusExpired CredentialStatus = "expired"
)

// CredentialEntry represents a stored credential request.
type CredentialEntry struct {
	Purpose   string           `json:"purpose"`
	AuthType  string           `json:"auth_type"`
	Secret    string           `json:"secret,omitempty"`
	Status    CredentialStatus `json:"status"`
	CreatedAt time.Time        `json:"created_at"`
	UsedAt    *time.Time       `json:"used_at,omitempty"`
	ExpiresAt time.Time        `json:"expires_at"`
}

// Store is an in-memory credential store with TTL-based cleanup.
type Store struct {
	mu      sync.RWMutex
	entries map[string]*CredentialEntry
	ttl     time.Duration
}

// ErrCredentialNotFound is returned when a credential reference is not found.
var ErrCredentialNotFound = errors.New("credential not found")

// ErrCredentialStatusInvalid is returned when the credential status is invalid for the operation.
var ErrCredentialStatusInvalid = errors.New("invalid credential status")

// ErrCredentialExpired is returned when the credential has expired.
var ErrCredentialExpired = errors.New("credential expired")

// NewStore creates a new credential store with the specified TTL.
func NewStore(ttl time.Duration) *Store {
	if ttl == 0 {
		ttl = 15 * time.Minute // Default TTL of 15 minutes
	}
	return &Store{
		entries: make(map[string]*CredentialEntry),
		ttl:     ttl,
	}
}

// GenerateCredRefID generates a cryptographically secure random credential reference ID.
func GenerateCredRefID() string {
	bytes := make([]byte, 16)
	rand.Read(bytes)
	return "cred_" + hex.EncodeToString(bytes)
}

// CreatePending creates a new pending credential entry.
func (s *Store) CreatePending(purpose, authType string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	credRefID := GenerateCredRefID()
	now := time.Now()
	expiresAt := now.Add(s.ttl)

	entry := &CredentialEntry{
		Purpose:   purpose,
		AuthType:  authType,
		Status:    CredentialStatusPending,
		CreatedAt: now,
		ExpiresAt: expiresAt,
	}

	s.entries[credRefID] = entry
	return credRefID, nil
}

// SetSecret sets the secret for a pending credential entry and marks it as ready.
func (s *Store) SetSecret(credRefID, secret string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	entry, exists := s.entries[credRefID]
	if !exists {
		return ErrCredentialNotFound
	}

	if entry.Status != CredentialStatusPending {
		return ErrCredentialStatusInvalid
	}

	if time.Now().After(entry.ExpiresAt) {
		entry.Status = CredentialStatusExpired
		return ErrCredentialExpired
	}

	entry.Secret = secret
	entry.Status = CredentialStatusReady
	return nil
}

// GetSecret retrieves the secret for a credential entry and marks it as used.
func (s *Store) GetSecret(credRefID string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	entry, exists := s.entries[credRefID]
	if !exists {
		return "", ErrCredentialNotFound
	}

	if entry.Status != CredentialStatusReady {
		return "", ErrCredentialStatusInvalid
	}

	if time.Now().After(entry.ExpiresAt) {
		entry.Status = CredentialStatusExpired
		return "", ErrCredentialExpired
	}

	entry.Status = CredentialStatusUsed
	now := time.Now()
	entry.UsedAt = &now

	return entry.Secret, nil
}

// GetStatus returns the status of a credential entry.
func (s *Store) GetStatus(credRefID string) (CredentialStatus, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	entry, exists := s.entries[credRefID]
	if !exists {
		return "", ErrCredentialNotFound
	}

	if time.Now().After(entry.ExpiresAt) {
		entry.Status = CredentialStatusExpired
		return CredentialStatusExpired, nil
	}

	return entry.Status, nil
}

// Cleanup removes expired or used credential entries.
func (s *Store) Cleanup() {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now()
	for credRefID, entry := range s.entries {
		if entry.Status == CredentialStatusExpired ||
			entry.Status == CredentialStatusUsed ||
			now.After(entry.ExpiresAt) {
			delete(s.entries, credRefID)
		}
	}
}

// GetPending returns all pending credential entries.
func (s *Store) GetPending() map[string]*CredentialEntry {
	s.mu.RLock()
	defer s.mu.RUnlock()

	pending := make(map[string]*CredentialEntry)
	for credRefID, entry := range s.entries {
		if entry.Status == CredentialStatusPending {
			pending[credRefID] = entry
		}
	}

	return pending
}
