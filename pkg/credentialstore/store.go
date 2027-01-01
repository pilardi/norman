// Package credentialstore provides a temporary in-memory credential store with TTL-based cleanup.
package credentialstore

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/norman/norman/pkg/logging"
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
	Purpose     string           `json:"purpose"`
	AuthType    string           `json:"auth_type"`
	Secret      string           `json:"secret,omitempty"`
	Status      CredentialStatus `json:"status"`
	CreatedAt   time.Time        `json:"created_at"`
	UsedAt      *time.Time       `json:"used_at,omitempty"`
	ExpiresAt   time.Time        `json:"expires_at"`
	WorkspaceID string           `json:"workspace_id"`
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
	hexStr := strings.ToUpper(hex.EncodeToString(bytes))

	// Format as NORM_XXXXXXXX_XXXXXXXX_XXXXXXXX_XXXXXXXX
	// 16 bytes = 32 hex characters, grouped in 8-character chunks with underscores
	part1 := hexStr[0:8]
	part2 := hexStr[8:16]
	part3 := hexStr[16:24]
	part4 := hexStr[24:32]

	return "NORM_" + part1 + "_" + part2 + "_" + part3 + "_" + part4
}

// entryKey creates a composite key for credential entries scoped to a workspace.
func (s *Store) entryKey(credRefID, workspaceID string) string {
	return workspaceID + ":" + credRefID
}

// CreatePending creates a new pending credential entry scoped to a workspace.
func (s *Store) CreatePending(ctx context.Context, workspaceID, purpose, authType string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	credRefID := GenerateCredRefID()
	now := time.Now()
	expiresAt := now.Add(s.ttl)

	entry := &CredentialEntry{
		Purpose:     purpose,
		AuthType:    authType,
		Status:      CredentialStatusPending,
		CreatedAt:   now,
		ExpiresAt:   expiresAt,
		WorkspaceID: workspaceID,
	}

	entryKey := s.entryKey(credRefID, workspaceID)
	s.entries[entryKey] = entry
	logging.Debug(ctx, "credentialstore: created pending credential", slog.String("cred_ref_id", credRefID), slog.String("workspace_id", workspaceID), slog.String("purpose", purpose), slog.String("auth_type", authType))
	return credRefID, nil
}

// SetSecret sets the secret for a pending credential entry and marks it as ready.
func (s *Store) SetSecret(ctx context.Context, workspaceID, credRefID, secret string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	entryKey := s.entryKey(credRefID, workspaceID)
	entry, exists := s.entries[entryKey]
	if !exists {
		logging.Error(ctx, "credentialstore: set secret failed - credential not found", slog.String("cred_ref_id", credRefID), slog.String("workspace_id", workspaceID))
		return ErrCredentialNotFound
	}

	if entry.WorkspaceID != workspaceID {
		logging.Error(ctx, "credentialstore: set secret failed - workspace mismatch", slog.String("cred_ref_id", credRefID), slog.String("expected_workspace", entry.WorkspaceID), slog.String("actual_workspace", workspaceID))
		return ErrCredentialNotFound
	}

	if entry.Status != CredentialStatusPending {
		logging.Error(ctx, "credentialstore: set secret failed - invalid credential status", slog.String("cred_ref_id", credRefID), slog.String("status", string(entry.Status)))
		return ErrCredentialStatusInvalid
	}

	if time.Now().After(entry.ExpiresAt) {
		entry.Status = CredentialStatusExpired
		logging.Error(ctx, "credentialstore: set secret failed - credential expired", slog.String("cred_ref_id", credRefID))
		return ErrCredentialExpired
	}

	entry.Secret = secret
	entry.Status = CredentialStatusReady
	logging.Debug(ctx, "credentialstore: set secret successfully", slog.String("cred_ref_id", credRefID), slog.String("workspace_id", workspaceID))
	return nil
}

// GetSecret retrieves the secret for a credential entry and marks it as used.
func (s *Store) GetSecret(ctx context.Context, workspaceID, credRefID string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	entryKey := s.entryKey(credRefID, workspaceID)
	entry, exists := s.entries[entryKey]
	if !exists {
		logging.Error(ctx, "credentialstore: get secret failed - credential not found", slog.String("cred_ref_id", credRefID), slog.String("workspace_id", workspaceID))
		return "", ErrCredentialNotFound
	}

	if entry.WorkspaceID != workspaceID {
		logging.Error(ctx, "credentialstore: get secret failed - workspace mismatch", slog.String("cred_ref_id", credRefID), slog.String("expected_workspace", entry.WorkspaceID), slog.String("actual_workspace", workspaceID))
		return "", ErrCredentialNotFound
	}

	if entry.Status != CredentialStatusReady {
		logging.Error(ctx, "credentialstore: get secret failed - invalid credential status", slog.String("cred_ref_id", credRefID), slog.String("status", string(entry.Status)))
		return "", ErrCredentialStatusInvalid
	}

	if time.Now().After(entry.ExpiresAt) {
		entry.Status = CredentialStatusExpired
		logging.Error(ctx, "credentialstore: get secret failed - credential expired", slog.String("cred_ref_id", credRefID))
		return "", ErrCredentialExpired
	}

	entry.Status = CredentialStatusUsed
	now := time.Now()
	entry.UsedAt = &now

	logging.Debug(ctx, "credentialstore: got secret successfully", slog.String("cred_ref_id", credRefID), slog.String("workspace_id", workspaceID))
	return entry.Secret, nil
}

// GetStatus returns the status of a credential entry.
func (s *Store) GetStatus(ctx context.Context, workspaceID, credRefID string) (CredentialStatus, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	entryKey := s.entryKey(credRefID, workspaceID)
	entry, exists := s.entries[entryKey]
	if !exists {
		logging.Error(ctx, "credentialstore: get status failed - credential not found", slog.String("cred_ref_id", credRefID), slog.String("workspace_id", workspaceID))
		return "", ErrCredentialNotFound
	}

	if entry.WorkspaceID != workspaceID {
		logging.Error(ctx, "credentialstore: get status failed - workspace mismatch", slog.String("cred_ref_id", credRefID), slog.String("expected_workspace", entry.WorkspaceID), slog.String("actual_workspace", workspaceID))
		return "", ErrCredentialNotFound
	}

	if time.Now().After(entry.ExpiresAt) {
		entry.Status = CredentialStatusExpired
		logging.Debug(ctx, "credentialstore: get status - credential expired", slog.String("cred_ref_id", credRefID), slog.String("workspace_id", workspaceID))
		return CredentialStatusExpired, nil
	}

	return entry.Status, nil
}

// Cleanup removes expired or used credential entries.
func (s *Store) Cleanup() {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now()
	for entryKey, entry := range s.entries {
		if entry.Status == CredentialStatusExpired ||
			entry.Status == CredentialStatusUsed ||
			now.After(entry.ExpiresAt) {
			delete(s.entries, entryKey)
		}
	}
}

// CancelCredential removes a pending credential entry (used when user cancels the request).
func (s *Store) CancelCredential(ctx context.Context, workspaceID, credRefID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	entryKey := s.entryKey(credRefID, workspaceID)
	_, exists := s.entries[entryKey]
	if !exists {
		logging.Error(ctx, "credentialstore: cancel credential failed - credential not found", slog.String("cred_ref_id", credRefID), slog.String("workspace_id", workspaceID))
		return ErrCredentialNotFound
	}

	delete(s.entries, entryKey)
	logging.Debug(ctx, "credentialstore: cancelled credential", slog.String("cred_ref_id", credRefID), slog.String("workspace_id", workspaceID))
	return nil
}

// GetPending returns all pending credential entries scoped to a workspace.
func (s *Store) GetPending(workspaceID string) map[string]*CredentialEntry {
	s.mu.RLock()
	defer s.mu.RUnlock()

	pending := make(map[string]*CredentialEntry)
	for entryKey, entry := range s.entries {
		if entry.Status == CredentialStatusPending && entry.WorkspaceID == workspaceID {
			// Extract credRefID from entryKey (format: workspaceID:credRefID)
			// Find the last colon and extract the rest
			parts := strings.Split(entryKey, ":")
			if len(parts) >= 2 {
				credRefID := parts[len(parts)-1]
				pending[credRefID] = entry
			}
		}
	}

	return pending
}
