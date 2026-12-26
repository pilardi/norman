package mcp

import (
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
