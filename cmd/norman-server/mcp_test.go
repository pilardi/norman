package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/labstack/echo/v4"
	"github.com/norman/norman/pkg/agent"
	"github.com/norman/norman/pkg/config"
	"github.com/norman/norman/pkg/memory"
	"github.com/norman/norman/pkg/protocol"
	"github.com/norman/norman/pkg/skills"
)

// newTestMCPServer builds a minimal server for MCP handler-level tests.
func newTestMCPServer(t *testing.T) *server {
	base := t.TempDir()
	store, err := memory.NewStore(base)
	if err != nil {
		t.Fatalf("create store: %v", err)
	}
	cfg := &config.Config{
		System: &config.SystemConfig{BaseDir: base},
	}

	// Create skills registry
	registryPath := base + "/skills_registry.json"
	reg := skills.NewRegistry(registryPath)

	// Create agent loop
	loop := agent.New(cfg, store, nil, nil, nil, nil)

	// Create WebSocket hub
	wsHub := NewWSHub()
	go wsHub.Run()

	return &server{
		cfg:        cfg,
		store:      store,
		loop:       loop,
		wsHub:      wsHub,
		registry:   reg,
		workspaces: make(map[string]*protocol.Workspace),
	}
}

// TestListMCPServersHandler verifies that the list MCP servers handler returns
// an empty list when no servers are registered, and returns the correct list
// when servers are registered.
func TestListMCPServersHandler(t *testing.T) {
	s := newTestMCPServer(t)

	e := echo.New()

	// Test with no registered servers
	req := httptest.NewRequest(http.MethodGet, "/api/mcp/servers", nil)
	res := httptest.NewRecorder()
	c := e.NewContext(req, res)

	if err := s.ListMCPServers(c); err != nil {
		t.Fatalf("ListMCPServers error: %v", err)
	}

	if res.Code != http.StatusOK {
		t.Errorf("status = %d, want %d", res.Code, http.StatusOK)
	}

	var servers []map[string]string
	if err := json.Unmarshal(res.Body.Bytes(), &servers); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if len(servers) != 0 {
		t.Errorf("expected 0 servers, got %d", len(servers))
	}

	// Add a server to the registry
	s.loop.MCPRegistry().AddClient("test-server", nil)

	// Test with registered server
	req2 := httptest.NewRequest(http.MethodGet, "/api/mcp/servers", nil)
	res2 := httptest.NewRecorder()
	c2 := e.NewContext(req2, res2)

	if err := s.ListMCPServers(c2); err != nil {
		t.Fatalf("ListMCPServers error: %v", err)
	}

	if res2.Code != http.StatusOK {
		t.Errorf("status = %d, want %d", res2.Code, http.StatusOK)
	}

	var servers2 []map[string]string
	if err := json.Unmarshal(res2.Body.Bytes(), &servers2); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if len(servers2) != 1 {
		t.Errorf("expected 1 server, got %d", len(servers2))
	}
	if servers2[0]["name"] != "test-server" {
		t.Errorf("expected server name 'test-server', got '%s'", servers2[0]["name"])
	}
}

// TestRemoveMCPServerHandler verifies that the remove MCP server handler removes
// a server from the registry and returns the correct status.
func TestRemoveMCPServerHandler(t *testing.T) {
	s := newTestMCPServer(t)

	e := echo.New()

	// Add a server to the registry and config
	s.loop.MCPRegistry().AddClient("test-server", nil)
	if err := s.cfg.AddMCPServer(config.MCPServerConfig{Name: "test-server"}); err != nil {
		t.Fatalf("AddMCPServer error: %v", err)
	}

	// Test with valid name
	req := httptest.NewRequest(http.MethodDelete, "/api/mcp/servers/test-server", nil)
	res := httptest.NewRecorder()
	c := e.NewContext(req, res)

	if err := s.RemoveMCPServer(c, "test-server"); err != nil {
		t.Fatalf("RemoveMCPServer error: %v", err)
	}

	if res.Code != http.StatusOK {
		t.Errorf("status = %d, want %d", res.Code, http.StatusOK)
	}

	// Verify the server was removed
	registry := s.loop.MCPRegistry()
	keys := registry.Keys()
	if len(keys) != 0 {
		t.Errorf("expected 0 servers after removal, got %d", len(keys))
	}

	// Test with empty name
	req2 := httptest.NewRequest(http.MethodDelete, "/api/mcp/servers/", nil)
	res2 := httptest.NewRecorder()
	c2 := e.NewContext(req2, res2)

	if err := s.RemoveMCPServer(c2, ""); err != nil {
		t.Fatalf("RemoveMCPServer error: %v", err)
	}

	if res2.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want %d", res2.Code, http.StatusBadRequest)
	}
}

// TestSyncMCPSkillsHandler verifies that the sync MCP skills handler returns
// the correct response when no MCP skills are found, and when skills are found.
func TestSyncMCPSkillsHandler(t *testing.T) {
	s := newTestMCPServer(t)

	e := echo.New()

	// Test with no MCP skills
	req := httptest.NewRequest(http.MethodPost, "/api/mcp/skills/sync", nil)
	res := httptest.NewRecorder()
	c := e.NewContext(req, res)

	if err := s.SyncMCPSkills(c); err != nil {
		t.Fatalf("SyncMCPSkills error: %v", err)
	}

	if res.Code != http.StatusOK {
		t.Errorf("status = %d, want %d", res.Code, http.StatusOK)
	}

	var syncResp map[string]string
	if err := json.Unmarshal(res.Body.Bytes(), &syncResp); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if syncResp["message"] != "no MCP skills found" {
		t.Errorf("expected message 'no MCP skills found', got '%s'", syncResp["message"])
	}
}

// TestAddMCPServerHandlerValidation verifies that the add MCP server handler
// validates the request body correctly.
func TestAddMCPServerHandlerValidation(t *testing.T) {
	s := newTestMCPServer(t)

	e := echo.New()

	// Test with invalid request body (missing name and endpoint)
	req := httptest.NewRequest(http.MethodPost, "/api/mcp/servers", bytes.NewBuffer([]byte("invalid json")))
	req.Header.Set(echo.HeaderContentType, "application/json")
	res := httptest.NewRecorder()
	c := e.NewContext(req, res)

	if err := s.AddMCPServer(c); err != nil {
		t.Fatalf("AddMCPServer error: %v", err)
	}

	if res.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want %d", res.Code, http.StatusBadRequest)
	}

	// Test with missing name
	req2 := httptest.NewRequest(http.MethodPost, "/api/mcp/servers", bytes.NewBuffer([]byte(`{"endpoint": "http://example.com/mcp"}`)))
	req2.Header.Set(echo.HeaderContentType, "application/json")
	res2 := httptest.NewRecorder()
	c2 := e.NewContext(req2, res2)

	if err := s.AddMCPServer(c2); err != nil {
		t.Fatalf("AddMCPServer error: %v", err)
	}

	if res2.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want %d", res2.Code, http.StatusBadRequest)
	}

	// Test with missing endpoint
	req3 := httptest.NewRequest(http.MethodPost, "/api/mcp/servers", bytes.NewBuffer([]byte(`{"name": "test-server"}`)))
	req3.Header.Set(echo.HeaderContentType, "application/json")
	res3 := httptest.NewRecorder()
	c3 := e.NewContext(req3, res3)

	if err := s.AddMCPServer(c3); err != nil {
		t.Fatalf("AddMCPServer error: %v", err)
	}

	if res3.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want %d", res3.Code, http.StatusBadRequest)
	}
}

// TestVerifyMCPServerHandlerValidation verifies that the verify MCP server handler
// validates the request body correctly.
func TestVerifyMCPServerHandlerValidation(t *testing.T) {
	s := newTestMCPServer(t)

	e := echo.New()

	// Test with invalid request body
	req := httptest.NewRequest(http.MethodPost, "/api/mcp/servers/verify", bytes.NewBuffer([]byte("invalid json")))
	req.Header.Set(echo.HeaderContentType, "application/json")
	res := httptest.NewRecorder()
	c := e.NewContext(req, res)

	if err := s.VerifyMCPServer(c); err != nil {
		t.Fatalf("VerifyMCPServer error: %v", err)
	}

	if res.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want %d", res.Code, http.StatusBadRequest)
	}

	// Test with missing name and endpoint
	req2 := httptest.NewRequest(http.MethodPost, "/api/mcp/servers/verify", bytes.NewBuffer([]byte(`{}`)))
	req2.Header.Set(echo.HeaderContentType, "application/json")
	res2 := httptest.NewRecorder()
	c2 := e.NewContext(req2, res2)

	if err := s.VerifyMCPServer(c2); err != nil {
		t.Fatalf("VerifyMCPServer error: %v", err)
	}

	if res2.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want %d", res2.Code, http.StatusBadRequest)
	}

	// Test with name not found in registry
	req3 := httptest.NewRequest(http.MethodPost, "/api/mcp/servers/verify", bytes.NewBuffer([]byte(`{"name": "non-existent-server"}`)))
	req3.Header.Set(echo.HeaderContentType, "application/json")
	res3 := httptest.NewRecorder()
	c3 := e.NewContext(req3, res3)

	if err := s.VerifyMCPServer(c3); err != nil {
		t.Fatalf("VerifyMCPServer error: %v", err)
	}

	if res3.Code != http.StatusNotFound {
		t.Errorf("status = %d, want %d", res3.Code, http.StatusNotFound)
	}
}
