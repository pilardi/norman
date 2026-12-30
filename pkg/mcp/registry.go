package mcp

import (
	"context"
	"fmt"
	"strings"
	"sync"
)

// Registry manages multiple MCP clients, keyed by a unique identifier (e.g., skill name or endpoint).
type Registry struct {
	mu      sync.RWMutex
	clients map[string]*Client
}

// NewRegistry creates a new MCP client registry.
func NewRegistry() *Registry {
	return &Registry{
		clients: make(map[string]*Client),
	}
}

// AddClient adds or updates an MCP client for a given key.
func (r *Registry) AddClient(key string, client *Client) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.clients[key] = client
}

// RemoveClient removes an MCP client.
func (r *Registry) RemoveClient(key string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.clients, key)
}

// GetClient returns the MCP client for a given key.
func (r *Registry) GetClient(key string) *Client {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.clients[key]
}

// Keys returns all registered client keys.
func (r *Registry) Keys() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	keys := make([]string, 0, len(r.clients))
	for k := range r.clients {
		keys = append(keys, k)
	}
	return keys
}

// ListSkills lists skills for a specific MCP client key.
func (r *Registry) ListSkills(ctx context.Context, key string) ([]Skill, error) {
	client := r.GetClient(key)
	if client == nil {
		return nil, fmt.Errorf("MCP client not found for key %s", key)
	}
	return client.ListSkills(ctx)
}

// ListAllSkills lists skills from all registered MCP clients.
func (r *Registry) ListAllSkills(ctx context.Context) (map[string][]Skill, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	skillsByClient := make(map[string][]Skill)
	for key, client := range r.clients {
		skills := client.Skills()
		if len(skills) > 0 {
			skillsByClient[key] = skills
		}
	}

	return skillsByClient, nil
}

// ListAllTools lists cached tools from all registered MCP clients.
// Returns a map where the key is the client key (server_name or endpoint)
// and the value is a list of ToolDef discovered by that client.
func (r *Registry) ListAllTools() map[string][]ToolDef {
	r.mu.RLock()
	defer r.mu.RUnlock()

	toolsByClient := make(map[string][]ToolDef)
	for key, client := range r.clients {
		tools := client.Tools()
		if len(tools) > 0 {
			toolsByClient[key] = tools
		}
	}

	return toolsByClient
}

// GetServersSummary returns a markdown-formatted summary of all registered MCP servers
// suitable for injection into the LLM's system prompt with progressive disclosure.
func (r *Registry) GetServersSummary() string {
	r.mu.RLock()
	defer r.mu.RUnlock()

	if len(r.clients) == 0 {
		return "No MCP servers are currently configured."
	}

	var parts []string
	parts = append(parts, "## Available MCP Servers")
	parts = append(parts, "")

	for key, client := range r.clients {
		tools := client.Tools()
		toolCount := len(tools)

		// Get server description from the client if available, or generate a short one
		desc := client.Description()
		if desc == "" {
			// Generate a short description from the key
			desc = formatServerDescription(key)
		}

		toolsStr := "tool"
		if toolCount != 1 {
			toolsStr = "tools"
		}
		parts = append(parts, fmt.Sprintf("### MCP Server: `%s`: %s (%d %s)", key, desc, toolCount, toolsStr))
	}

	return strings.Join(parts, "\n")
}

// formatServerDescription generates a short description from the server key.
func formatServerDescription(key string) string {
	// Replace hyphens and underscores with spaces
	desc := strings.ReplaceAll(key, "-", " ")
	desc = strings.ReplaceAll(desc, "_", " ")
	// Simple capitalize first letter of each word
	words := strings.Split(desc, " ")
	for i, word := range words {
		if len(word) > 0 {
			words[i] = strings.ToUpper(string(word[0])) + strings.ToLower(word[1:])
		}
	}
	return strings.Join(words, " ")
}
