package mcp

import (
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestNewRegistry(t *testing.T) {
	registry := NewRegistry()
	if registry == nil {
		t.Fatal("NewRegistry returned nil")
	}
	if registry.clients == nil {
		t.Fatal("NewRegistry clients map is nil")
	}
}

func TestRegistryAddAndGetClient(t *testing.T) {
	registry := NewRegistry()
	impl := &mcp.Implementation{Name: "test-client", Version: "v1.0.0"}
	client := NewClient(impl, "http://localhost:3001/mcp", nil, TransportSSE, "", nil)

	registry.AddClient("test-server", client)

	// Get the client
	retrievedClient := registry.GetClient("test-server")
	if retrievedClient == nil {
		t.Fatal("GetClient returned nil")
	}
	if retrievedClient != client {
		t.Fatal("GetClient returned different client")
	}

	// Get non-existent client
	nonExistentClient := registry.GetClient("non-existent")
	if nonExistentClient != nil {
		t.Fatal("GetClient for non-existent key should return nil")
	}
}

func TestRegistryListAllToolsEmpty(t *testing.T) {
	registry := NewRegistry()
	tools := registry.ListAllTools()
	if tools == nil {
		t.Fatal("ListAllTools returned nil")
	}
	if len(tools) != 0 {
		t.Fatalf("ListAllTools expected 0 tools, got %d", len(tools))
	}
}

func TestRegistryListAllToolsWithCachedTools(t *testing.T) {
	registry := NewRegistry()

	// Simulate cached tools by directly setting the tools field via a helper
	// Since Tools() returns a copy, we need to set tools through ListTools simulation
	// For testing purposes, we'll create a client with tools already set

	// Create a mock client with cached tools
	mockClient := &Client{
		tools: []ToolDef{
			{
				Name:        "test_tool_1",
				Description: "Test tool 1 description",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"query": map[string]any{
							"type":        "string",
							"description": "Search query",
						},
					},
					"required": []any{"query"},
				},
			},
			{
				Name:        "test_tool_2",
				Description: "Test tool 2 description",
				Parameters:  nil,
			},
		},
		active: true,
	}

	registry.AddClient("mock-server", mockClient)

	// List all tools
	toolsByClient := registry.ListAllTools()

	if toolsByClient == nil {
		t.Fatal("ListAllTools returned nil")
	}

	if len(toolsByClient) != 1 {
		t.Fatalf("ListAllTools expected 1 client, got %d", len(toolsByClient))
	}

	mockedTools, ok := toolsByClient["mock-server"]
	if !ok {
		t.Fatal("ListAllTools did not return tools for mock-server")
	}

	if len(mockedTools) != 2 {
		t.Fatalf("ListAllTools expected 2 tools for mock-server, got %d", len(mockedTools))
	}

	// Verify first tool
	if mockedTools[0].Name != "test_tool_1" {
		t.Errorf("Expected tool name 'test_tool_1', got '%s'", mockedTools[0].Name)
	}
	if mockedTools[0].Description != "Test tool 1 description" {
		t.Errorf("Expected tool description 'Test tool 1 description', got '%s'", mockedTools[0].Description)
	}
	if mockedTools[0].Parameters == nil {
		t.Error("Expected tool 1 to have parameters")
	}

	// Verify second tool
	if mockedTools[1].Name != "test_tool_2" {
		t.Errorf("Expected tool name 'test_tool_2', got '%s'", mockedTools[1].Name)
	}
	if mockedTools[1].Description != "Test tool 2 description" {
		t.Errorf("Expected tool description 'Test tool 2 description', got '%s'", mockedTools[1].Description)
	}
	if mockedTools[1].Parameters != nil {
		t.Error("Expected tool 2 to have nil parameters")
	}
}

func TestRegistryRemoveClient(t *testing.T) {
	registry := NewRegistry()
	impl := &mcp.Implementation{Name: "test-client", Version: "v1.0.0"}
	client := NewClient(impl, "http://localhost:3001/mcp", nil, TransportSSE, "", nil)

	registry.AddClient("test-server", client)
	registry.RemoveClient("test-server")

	retrievedClient := registry.GetClient("test-server")
	if retrievedClient != nil {
		t.Fatal("GetClient should return nil after RemoveClient")
	}
}

func TestRegistryKeys(t *testing.T) {
	registry := NewRegistry()
	impl := &mcp.Implementation{Name: "test-client", Version: "v1.0.0"}
	client1 := NewClient(impl, "http://localhost:3001/mcp", nil, TransportSSE, "", nil)
	client2 := NewClient(impl, "http://localhost:3002/mcp", nil, TransportSSE, "", nil)

	registry.AddClient("server-1", client1)
	registry.AddClient("server-2", client2)

	keys := registry.Keys()
	if len(keys) != 2 {
		t.Fatalf("Keys expected 2 keys, got %d", len(keys))
	}

	// Check that both keys are present
	keySet := make(map[string]bool)
	for _, k := range keys {
		keySet[k] = true
	}

	if !keySet["server-1"] {
		t.Error("Keys should include 'server-1'")
	}
	if !keySet["server-2"] {
		t.Error("Keys should include 'server-2'")
	}
}
