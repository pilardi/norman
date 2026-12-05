package llm

import (
	"context"
	"fmt"

	"github.com/norman/norman/pkg/llm/api"
)

// noProviderLLM is an empty LLM client that fails any LLM call.
// It is used when no provider is configured, allowing the server to start
// but failing any LLM-related actions with a clear error.
type noProviderLLM struct{}

// NewNoProviderLLM creates a new no-provider LLM client.
func NewNoProviderLLM() api.LLM {
	return &noProviderLLM{}
}

func (c *noProviderLLM) Complete(ctx context.Context, req api.CompletionRequest) (*api.CompletionResponse, error) {
	return nil, fmt.Errorf("LLM call failed: no provider configured")
}

func (c *noProviderLLM) Stream(ctx context.Context, req api.CompletionRequest) (api.StreamReader, error) {
	return nil, fmt.Errorf("LLM stream failed: no provider configured")
}

func (c *noProviderLLM) ProviderInfo() api.ProviderMetadata {
	return api.ProviderMetadata{
		Name:             "none",
		SupportsTools:    false,
		SupportsStream:   false,
		MaxTokensPerCall: 0,
		BatchSupport:     false,
	}
}
