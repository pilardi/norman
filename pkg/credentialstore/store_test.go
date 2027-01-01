package credentialstore

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestNewStore(t *testing.T) {
	store := NewStore(0)
	if store == nil {
		t.Fatal("NewStore returned nil")
	}
	if store.ttl != 15*time.Minute {
		t.Fatalf("Expected default TTL of 15 minutes, got %v", store.ttl)
	}

	storeWithTTL := NewStore(5 * time.Minute)
	if storeWithTTL.ttl != 5*time.Minute {
		t.Fatalf("Expected TTL of 5 minutes, got %v", storeWithTTL.ttl)
	}
}

func TestGenerateCredRefID(t *testing.T) {
	credRefID1 := GenerateCredRefID()
	credRefID2 := GenerateCredRefID()

	if len(credRefID1) == 0 {
		t.Fatal("Generated credRefID is empty")
	}

	if credRefID1 == credRefID2 {
		t.Fatal("Generated credRefIDs are identical")
	}

	if len(credRefID1) != len(credRefID2) {
		t.Fatal("Generated credRefIDs have different lengths")
	}

	if len(credRefID1) < 40 { // "NORM_" + 32 hex chars with 3 underscores = 40 chars
		t.Fatalf("Generated credRefID is too short: %s", credRefID1)
	}

	if !strings.HasPrefix(credRefID1, "NORM_") {
		t.Fatalf("Generated credRefID does not start with 'NORM_': %s", credRefID1)
	}
}

func TestCreatePending(t *testing.T) {
	store := NewStore(15 * time.Minute)

	credRefID, err := store.CreatePending(context.Background(), "ws-test", "test purpose", "bearer")
	if err != nil {
		t.Fatalf("CreatePending failed: %v", err)
	}

	if credRefID == "" {
		t.Fatal("Created credRefID is empty")
	}

	status, err := store.GetStatus(context.Background(), "ws-test", credRefID)
	if err != nil {
		t.Fatalf("GetStatus failed: %v", err)
	}
	if status != CredentialStatusPending {
		t.Fatalf("Expected status %s, got %s", CredentialStatusPending, status)
	}
}

func TestSetSecret(t *testing.T) {
	store := NewStore(15 * time.Minute)

	credRefID, err := store.CreatePending(context.Background(), "ws-test", "test purpose", "bearer")
	if err != nil {
		t.Fatalf("CreatePending failed: %v", err)
	}

	err = store.SetSecret(context.Background(), "ws-test", credRefID, "secret_token_123")
	if err != nil {
		t.Fatalf("SetSecret failed: %v", err)
	}

	status, err := store.GetStatus(context.Background(), "ws-test", credRefID)
	if err != nil {
		t.Fatalf("GetStatus failed: %v", err)
	}
	if status != CredentialStatusReady {
		t.Fatalf("Expected status %s, got %s", CredentialStatusReady, status)
	}

	// Test setting secret on non-existent credRefID
	err = store.SetSecret(context.Background(), "ws-test", "cred_nonexistent", "secret")
	if err != ErrCredentialNotFound {
		t.Fatalf("Expected ErrCredentialNotFound, got %v", err)
	}

	// Test setting secret on already ready credential
	err = store.SetSecret(context.Background(), "ws-test", credRefID, "secret_token_456")
	if err != ErrCredentialStatusInvalid {
		t.Fatalf("Expected ErrCredentialStatusInvalid, got %v", err)
	}
}

func TestGetSecret(t *testing.T) {
	store := NewStore(15 * time.Minute)

	credRefID, err := store.CreatePending(context.Background(), "ws-test", "test purpose", "bearer")
	if err != nil {
		t.Fatalf("CreatePending failed: %v", err)
	}

	err = store.SetSecret(context.Background(), "ws-test", credRefID, "secret_token_123")
	if err != nil {
		t.Fatalf("SetSecret failed: %v", err)
	}

	secret, err := store.GetSecret(context.Background(), "ws-test", credRefID)
	if err != nil {
		t.Fatalf("GetSecret failed: %v", err)
	}
	if secret != "secret_token_123" {
		t.Fatalf("Expected secret 'secret_token_123', got '%s'", secret)
	}

	// Test getting secret on already used credential
	_, err = store.GetSecret(context.Background(), "ws-test", credRefID)
	if err != ErrCredentialStatusInvalid {
		t.Fatalf("Expected ErrCredentialStatusInvalid for used credential, got %v", err)
	}

	// Test getting secret on non-existent credRefID
	_, err = store.GetSecret(context.Background(), "ws-test", "cred_nonexistent")
	if err != ErrCredentialNotFound {
		t.Fatalf("Expected ErrCredentialNotFound, got %v", err)
	}
}

func TestGetStatus(t *testing.T) {
	store := NewStore(15 * time.Minute)

	credRefID, err := store.CreatePending(context.Background(), "ws-test", "test purpose", "bearer")
	if err != nil {
		t.Fatalf("CreatePending failed: %v", err)
	}

	status, err := store.GetStatus(context.Background(), "ws-test", credRefID)
	if err != nil {
		t.Fatalf("GetStatus failed: %v", err)
	}
	if status != CredentialStatusPending {
		t.Fatalf("Expected status %s, got %s", CredentialStatusPending, status)
	}

	err = store.SetSecret(context.Background(), "ws-test", credRefID, "secret_token_123")
	if err != nil {
		t.Fatalf("SetSecret failed: %v", err)
	}

	status, err = store.GetStatus(context.Background(), "ws-test", credRefID)
	if err != nil {
		t.Fatalf("GetStatus failed: %v", err)
	}
	if status != CredentialStatusReady {
		t.Fatalf("Expected status %s, got %s", CredentialStatusReady, status)
	}

	_, err = store.GetSecret(context.Background(), "ws-test", credRefID)
	if err != nil {
		t.Fatalf("GetSecret failed: %v", err)
	}

	status, err = store.GetStatus(context.Background(), "ws-test", credRefID)
	if err != nil {
		t.Fatalf("GetStatus failed: %v", err)
	}
	if status != CredentialStatusUsed {
		t.Fatalf("Expected status %s, got %s", CredentialStatusUsed, status)
	}

	// Test getting status on non-existent credRefID
	_, err = store.GetStatus(context.Background(), "ws-test", "cred_nonexistent")
	if err != ErrCredentialNotFound {
		t.Fatalf("Expected ErrCredentialNotFound, got %v", err)
	}
}

func TestCleanup(t *testing.T) {
	store := NewStore(1 * time.Millisecond) // Very short TTL for testing

	credRefID1, _ := store.CreatePending(context.Background(), "ws-test1", "test purpose 1", "bearer")
	credRefID2, _ := store.CreatePending(context.Background(), "ws-test2", "test purpose 2", "bearer")

	// Wait for TTL to expire
	time.Sleep(10 * time.Millisecond)

	store.Cleanup()

	// Check that entries are removed
	status, err := store.GetStatus(context.Background(), "ws-test1", credRefID1)
	if err != ErrCredentialNotFound && status != CredentialStatusExpired {
		t.Fatalf("Expected entry to be cleaned up or expired, got status %v, err %v", status, err)
	}

	status, err = store.GetStatus(context.Background(), "ws-test2", credRefID2)
	if err != ErrCredentialNotFound && status != CredentialStatusExpired {
		t.Fatalf("Expected entry to be cleaned up or expired, got status %v, err %v", status, err)
	}
}

func TestGetPending(t *testing.T) {
	store := NewStore(15 * time.Minute)

	credRefID1, _ := store.CreatePending(context.Background(), "ws-test", "test purpose 1", "bearer")
	credRefID2, _ := store.CreatePending(context.Background(), "ws-test", "test purpose 2", "bearer")

	// Set one as ready
	err := store.SetSecret(context.Background(), "ws-test", credRefID1, "secret_token_123")
	if err != nil {
		t.Fatalf("Failed to set secret: %v", err)
	}

	pending := store.GetPending("ws-test")
	if len(pending) != 1 {
		t.Fatalf("Expected 1 pending entry, got %d", len(pending))
	}

	if _, exists := pending[credRefID2]; !exists {
		t.Fatal("Expected credRefID2 to be in pending entries")
	}

	if _, exists := pending[credRefID1]; exists {
		t.Fatal("Expected credRefID1 not to be in pending entries (it's ready)")
	}
}

func TestWorkspaceScoping(t *testing.T) {
	store := NewStore(15 * time.Minute)

	// Create credentials for different workspaces
	credRefID1, err := store.CreatePending(context.Background(), "ws-workspace1", "test purpose 1", "bearer")
	if err != nil {
		t.Fatalf("CreatePending for ws-workspace1 failed: %v", err)
	}

	credRefID2, err := store.CreatePending(context.Background(), "ws-workspace2", "test purpose 2", "bearer")
	if err != nil {
		t.Fatalf("CreatePending for ws-workspace2 failed: %v", err)
	}

	// Set secret for workspace1
	err = store.SetSecret(context.Background(), "ws-workspace1", credRefID1, "secret_token_1")
	if err != nil {
		t.Fatalf("SetSecret for ws-workspace1 failed: %v", err)
	}

	// Get secret for workspace1 should succeed
	secret, err := store.GetSecret(context.Background(), "ws-workspace1", credRefID1)
	if err != nil {
		t.Fatalf("GetSecret for ws-workspace1 failed: %v", err)
	}
	if secret != "secret_token_1" {
		t.Fatalf("Expected secret 'secret_token_1', got '%s'", secret)
	}

	// Get secret for workspace2 with credRefID1 should fail (workspace mismatch)
	_, err = store.GetSecret(context.Background(), "ws-workspace2", credRefID1)
	if err != ErrCredentialNotFound {
		t.Fatalf("Expected ErrCredentialNotFound for workspace mismatch, got %v", err)
	}

	// Get secret for workspace1 with credRefID2 should fail (workspace mismatch)
	_, err = store.GetSecret(context.Background(), "ws-workspace1", credRefID2)
	if err != ErrCredentialNotFound {
		t.Fatalf("Expected ErrCredentialNotFound for workspace mismatch, got %v", err)
	}
}
