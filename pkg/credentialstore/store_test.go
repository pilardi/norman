package credentialstore

import (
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

	if len(credRefID1) < 5 { // "cred_" + 32 hex chars = 37 chars
		t.Fatalf("Generated credRefID is too short: %s", credRefID1)
	}

	if !strings.HasPrefix(credRefID1, "cred_") {
		t.Fatalf("Generated credRefID does not start with 'cred_': %s", credRefID1)
	}
}

func TestCreatePending(t *testing.T) {
	store := NewStore(15 * time.Minute)

	credRefID, err := store.CreatePending("test purpose", "bearer")
	if err != nil {
		t.Fatalf("CreatePending failed: %v", err)
	}

	if credRefID == "" {
		t.Fatal("Created credRefID is empty")
	}

	status, err := store.GetStatus(credRefID)
	if err != nil {
		t.Fatalf("GetStatus failed: %v", err)
	}
	if status != CredentialStatusPending {
		t.Fatalf("Expected status %s, got %s", CredentialStatusPending, status)
	}
}

func TestSetSecret(t *testing.T) {
	store := NewStore(15 * time.Minute)

	credRefID, err := store.CreatePending("test purpose", "bearer")
	if err != nil {
		t.Fatalf("CreatePending failed: %v", err)
	}

	err = store.SetSecret(credRefID, "secret_token_123")
	if err != nil {
		t.Fatalf("SetSecret failed: %v", err)
	}

	status, err := store.GetStatus(credRefID)
	if err != nil {
		t.Fatalf("GetStatus failed: %v", err)
	}
	if status != CredentialStatusReady {
		t.Fatalf("Expected status %s, got %s", CredentialStatusReady, status)
	}

	// Test setting secret on non-existent credRefID
	err = store.SetSecret("cred_nonexistent", "secret")
	if err != ErrCredentialNotFound {
		t.Fatalf("Expected ErrCredentialNotFound, got %v", err)
	}

	// Test setting secret on already ready credential
	err = store.SetSecret(credRefID, "secret_token_456")
	if err != ErrCredentialStatusInvalid {
		t.Fatalf("Expected ErrCredentialStatusInvalid, got %v", err)
	}
}

func TestGetSecret(t *testing.T) {
	store := NewStore(15 * time.Minute)

	credRefID, err := store.CreatePending("test purpose", "bearer")
	if err != nil {
		t.Fatalf("CreatePending failed: %v", err)
	}

	err = store.SetSecret(credRefID, "secret_token_123")
	if err != nil {
		t.Fatalf("SetSecret failed: %v", err)
	}

	secret, err := store.GetSecret(credRefID)
	if err != nil {
		t.Fatalf("GetSecret failed: %v", err)
	}
	if secret != "secret_token_123" {
		t.Fatalf("Expected secret 'secret_token_123', got '%s'", secret)
	}

	// Test getting secret on already used credential
	_, err = store.GetSecret(credRefID)
	if err != ErrCredentialStatusInvalid {
		t.Fatalf("Expected ErrCredentialStatusInvalid for used credential, got %v", err)
	}

	// Test getting secret on non-existent credRefID
	_, err = store.GetSecret("cred_nonexistent")
	if err != ErrCredentialNotFound {
		t.Fatalf("Expected ErrCredentialNotFound, got %v", err)
	}
}

func TestGetStatus(t *testing.T) {
	store := NewStore(15 * time.Minute)

	credRefID, err := store.CreatePending("test purpose", "bearer")
	if err != nil {
		t.Fatalf("CreatePending failed: %v", err)
	}

	status, err := store.GetStatus(credRefID)
	if err != nil {
		t.Fatalf("GetStatus failed: %v", err)
	}
	if status != CredentialStatusPending {
		t.Fatalf("Expected status %s, got %s", CredentialStatusPending, status)
	}

	err = store.SetSecret(credRefID, "secret_token_123")
	if err != nil {
		t.Fatalf("SetSecret failed: %v", err)
	}

	status, err = store.GetStatus(credRefID)
	if err != nil {
		t.Fatalf("GetStatus failed: %v", err)
	}
	if status != CredentialStatusReady {
		t.Fatalf("Expected status %s, got %s", CredentialStatusReady, status)
	}

	_, err = store.GetSecret(credRefID)
	if err != nil {
		t.Fatalf("GetSecret failed: %v", err)
	}

	status, err = store.GetStatus(credRefID)
	if err != nil {
		t.Fatalf("GetStatus failed: %v", err)
	}
	if status != CredentialStatusUsed {
		t.Fatalf("Expected status %s, got %s", CredentialStatusUsed, status)
	}

	// Test getting status on non-existent credRefID
	_, err = store.GetStatus("cred_nonexistent")
	if err != ErrCredentialNotFound {
		t.Fatalf("Expected ErrCredentialNotFound, got %v", err)
	}
}

func TestCleanup(t *testing.T) {
	store := NewStore(1 * time.Millisecond) // Very short TTL for testing

	credRefID1, _ := store.CreatePending("test purpose 1", "bearer")
	credRefID2, _ := store.CreatePending("test purpose 2", "bearer")

	// Wait for TTL to expire
	time.Sleep(10 * time.Millisecond)

	store.Cleanup()

	// Check that entries are removed
	status, err := store.GetStatus(credRefID1)
	if err != ErrCredentialNotFound && status != CredentialStatusExpired {
		t.Fatalf("Expected entry to be cleaned up or expired, got status %v, err %v", status, err)
	}

	status, err = store.GetStatus(credRefID2)
	if err != ErrCredentialNotFound && status != CredentialStatusExpired {
		t.Fatalf("Expected entry to be cleaned up or expired, got status %v, err %v", status, err)
	}
}

func TestGetPending(t *testing.T) {
	store := NewStore(15 * time.Minute)

	credRefID1, _ := store.CreatePending("test purpose 1", "bearer")
	credRefID2, _ := store.CreatePending("test purpose 2", "bearer")

	// Set one as ready
	store.SetSecret(credRefID1, "secret_token_123")

	pending := store.GetPending()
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
