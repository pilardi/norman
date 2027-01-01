package agent

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/norman/norman/pkg/credentialstore"
)

func TestSanitizeUserMessage_BearerToken(t *testing.T) {
	store := credentialstore.NewStore(15 * time.Minute)

	msg := "Authentication required: Bearer eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.dozjgNryP4J3jVmNHl0w5N_XgL0n3I9PlFUP0THsR8U"
	sanitizedMsg, credRefIDs := SanitizeUserMessage(context.Background(), msg, store, "ws-test")

	if len(credRefIDs) != 1 {
		t.Fatalf("Expected 1 credential reference ID, got %d", len(credRefIDs))
	}

	credRefID := credRefIDs[0]

	// Check that the secret is stored and ready
	secret, err := store.GetSecret(context.Background(), "ws-test", credRefID)
	if err != nil {
		t.Fatalf("GetSecret failed: %v", err)
	}
	expectedSecret := "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.dozjgNryP4J3jVmNHl0w5N_XgL0n3I9PlFUP0THsR8U"
	if secret != expectedSecret {
		t.Fatalf("Expected secret '%s', got '%s'", expectedSecret, secret)
	}

	// Check that the sanitized message contains the reference text
	if !strings.Contains(sanitizedMsg, "Credentials securely stored for Bearer token") {
		t.Fatalf("Sanitized message does not contain expected reference text: %s", sanitizedMsg)
	}
	if !strings.Contains(sanitizedMsg, "cred_ref_id="+credRefID) {
		t.Fatalf("Sanitized message does not contain cred_ref_id: %s", sanitizedMsg)
	}
	if !strings.Contains(sanitizedMsg, "You can use this as `auth_ref_id` in MCP tools.") {
		t.Fatalf("Sanitized message does not contain auth_ref_id instruction: %s", sanitizedMsg)
	}
}

func TestSanitizeUserMessage_TokenFlag(t *testing.T) {
	store := credentialstore.NewStore(15 * time.Minute)

	msg := "Please use this token: --token ghp_abcdefghijklmnopqrstuvwxyz1234567890"
	sanitizedMsg, credRefIDs := SanitizeUserMessage(context.Background(), msg, store, "ws-test")

	if len(credRefIDs) != 1 {
		t.Fatalf("Expected 1 credential reference ID, got %d", len(credRefIDs))
	}

	credRefID := credRefIDs[0]

	// Check that the secret is stored and ready
	secret, err := store.GetSecret(context.Background(), "ws-test", credRefID)
	if err != nil {
		t.Fatalf("GetSecret failed: %v", err)
	}
	expectedSecret := "ghp_abcdefghijklmnopqrstuvwxyz1234567890"
	if secret != expectedSecret {
		t.Fatalf("Expected secret '%s', got '%s'", expectedSecret, secret)
	}

	// Check that the sanitized message contains the reference text
	if !strings.Contains(sanitizedMsg, "Credentials securely stored for Bearer token") {
		t.Fatalf("Sanitized message does not contain expected reference text: %s", sanitizedMsg)
	}
}

func TestSanitizeUserMessage_GitHubToken(t *testing.T) {
	store := credentialstore.NewStore(15 * time.Minute)

	msg := "My GitHub token is ghp_1234567890abcdefghijklmnopqrstuvwx12"
	sanitizedMsg, credRefIDs := SanitizeUserMessage(context.Background(), msg, store, "ws-test")

	if len(credRefIDs) != 1 {
		t.Fatalf("Expected 1 credential reference ID, got %d", len(credRefIDs))
	}

	credRefID := credRefIDs[0]

	// Check that the secret is stored and ready
	secret, err := store.GetSecret(context.Background(), "ws-test", credRefID)
	if err != nil {
		t.Fatalf("GetSecret failed: %v", err)
	}
	expectedSecret := "ghp_1234567890abcdefghijklmnopqrstuvwx12"
	if secret != expectedSecret {
		t.Fatalf("Expected secret '%s', got '%s'", expectedSecret, secret)
	}

	// Check that the sanitized message contains the reference text
	if !strings.Contains(sanitizedMsg, "Credentials securely stored for GitHub token") {
		t.Fatalf("Sanitized message does not contain expected reference text: %s", sanitizedMsg)
	}
	if !strings.Contains(sanitizedMsg, "cred_ref_id="+credRefID) {
		t.Fatalf("Sanitized message does not contain cred_ref_id: %s", sanitizedMsg)
	}
}

func TestSanitizeUserMessage_JWT(t *testing.T) {
	store := credentialstore.NewStore(15 * time.Minute)

	msg := "Here is a JWT: eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.eyJzdWIiOiIxMjM0NTY3ODkwIiwibmFtZSI6IkpvaG4gRG9lIiwiaWF0IjoxNTE2MjM5MDIyfQ.SflKxwRJSMeKKF2QT4fwpMeJf36POk6yJV_adQssw5c"
	sanitizedMsg, credRefIDs := SanitizeUserMessage(context.Background(), msg, store, "ws-test")

	if len(credRefIDs) != 1 {
		t.Fatalf("Expected 1 credential reference ID, got %d", len(credRefIDs))
	}

	credRefID := credRefIDs[0]

	// Check that the secret is stored and ready
	secret, err := store.GetSecret(context.Background(), "ws-test", credRefID)
	if err != nil {
		t.Fatalf("GetSecret failed: %v", err)
	}
	expectedSecret := "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.eyJzdWIiOiIxMjM0NTY3ODkwIiwibmFtZSI6IkpvaG4gRG9lIiwiaWF0IjoxNTE2MjM5MDIyfQ.SflKxwRJSMeKKF2QT4fwpMeJf36POk6yJV_adQssw5c"
	if secret != expectedSecret {
		t.Fatalf("Expected secret '%s', got '%s'", expectedSecret, secret)
	}

	// Check that the sanitized message contains the reference text
	if !strings.Contains(sanitizedMsg, "Credentials securely stored for JWT token") {
		t.Fatalf("Sanitized message does not contain expected reference text: %s", sanitizedMsg)
	}
}

func TestSanitizeUserMessage_OpenAIKey(t *testing.T) {
	store := credentialstore.NewStore(15 * time.Minute)

	msg := "My OpenAI key is sk-1234567890abcdefghijklmnopqrstuvwx1234567890"
	sanitizedMsg, credRefIDs := SanitizeUserMessage(context.Background(), msg, store, "ws-test")

	if len(credRefIDs) != 1 {
		t.Fatalf("Expected 1 credential reference ID, got %d", len(credRefIDs))
	}

	credRefID := credRefIDs[0]

	// Check that the secret is stored and ready
	secret, err := store.GetSecret(context.Background(), "ws-test", credRefID)
	if err != nil {
		t.Fatalf("GetSecret failed: %v", err)
	}
	expectedSecret := "sk-1234567890abcdefghijklmnopqrstuvwx1234567890"
	if secret != expectedSecret {
		t.Fatalf("Expected secret '%s', got '%s'", expectedSecret, secret)
	}

	// Check that the sanitized message contains the reference text
	if !strings.Contains(sanitizedMsg, "Credentials securely stored for OpenAI API key") {
		t.Fatalf("Sanitized message does not contain expected reference text: %s", sanitizedMsg)
	}
}

func TestSanitizeUserMessage_SlackToken(t *testing.T) {
	store := credentialstore.NewStore(15 * time.Minute)

	msg := "My Slack token is xoxb-123456789012-1234567890123-AbCdEfGhIjKlMnOpQrStUvWx"
	sanitizedMsg, credRefIDs := SanitizeUserMessage(context.Background(), msg, store, "ws-test")

	if len(credRefIDs) != 1 {
		t.Fatalf("Expected 1 credential reference ID, got %d", len(credRefIDs))
	}

	credRefID := credRefIDs[0]

	// Check that the secret is stored and ready
	secret, err := store.GetSecret(context.Background(), "ws-test", credRefID)
	if err != nil {
		t.Fatalf("GetSecret failed: %v", err)
	}
	expectedSecret := "xoxb-123456789012-1234567890123-AbCdEfGhIjKlMnOpQrStUvWx"
	if secret != expectedSecret {
		t.Fatalf("Expected secret '%s', got '%s'", expectedSecret, secret)
	}

	// Check that the sanitized message contains the reference text
	if !strings.Contains(sanitizedMsg, "Credentials securely stored for Slack token") {
		t.Fatalf("Sanitized message does not contain expected reference text: %s", sanitizedMsg)
	}
}

func TestSanitizeUserMessage_NoSecrets(t *testing.T) {
	store := credentialstore.NewStore(15 * time.Minute)

	msg := "This is a normal message without any secrets or tokens."
	sanitizedMsg, credRefIDs := SanitizeUserMessage(context.Background(), msg, store, "ws-test")

	if len(credRefIDs) != 0 {
		t.Fatalf("Expected 0 credential reference IDs, got %d", len(credRefIDs))
	}

	if sanitizedMsg != msg {
		t.Fatalf("Sanitized message should be identical to original message: %s", sanitizedMsg)
	}
}

func TestSanitizeUserMessage_MultipleSecrets(t *testing.T) {
	store := credentialstore.NewStore(15 * time.Minute)

	msg := "First token: ghp_1234567890abcdefghijklmnopqrstuvwx12 and second: sk-1234567890abcdefghijklmnopqrstuvwx1234567890"
	sanitizedMsg, credRefIDs := SanitizeUserMessage(context.Background(), msg, store, "ws-test")

	if len(credRefIDs) != 2 {
		t.Fatalf("Expected 2 credential reference IDs, got %d", len(credRefIDs))
	}

	// Check that both secrets are stored and ready
	for _, credRefID := range credRefIDs {
		secret, err := store.GetSecret(context.Background(), "ws-test", credRefID)
		if err != nil {
			t.Fatalf("GetSecret failed for credRefID %s: %v", credRefID, err)
		}
		if secret == "" {
			t.Fatalf("Secret is empty for credRefID %s", credRefID)
		}
	}

	// Check that the sanitized message contains both reference texts
	if strings.Count(sanitizedMsg, "Credentials securely stored for") != 2 {
		t.Fatalf("Sanitized message should contain 2 reference texts: %s", sanitizedMsg)
	}
}
