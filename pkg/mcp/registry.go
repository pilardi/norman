package mcp

import (
	"context"
	"fmt"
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
		skills, err := client.ListSkills(ctx)
		if err != nil {
			// Log warning but continue with other clients
			// In a real implementation, you'd want to log this
			continue
		}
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
