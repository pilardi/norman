package skills

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func setupTestRegistry(t *testing.T) (*Registry, string) {
	// Create a temporary directory for the registry file
	tmpDir, err := os.MkdirTemp("", "skills-registry-test-*")
	require.NoError(t, err)

	registryPath := filepath.Join(tmpDir, "skills_registry.json")
	registry := NewRegistry(registryPath)

	return registry, tmpDir
}

func teardownTestRegistry(tmpDir string) {
	_ = os.RemoveAll(tmpDir)
}

func TestNewRegistry(t *testing.T) {
	registry, tmpDir := setupTestRegistry(t)
	defer teardownTestRegistry(tmpDir)

	assert.NotNil(t, registry)
	assert.NotNil(t, registry.entries)
	assert.Equal(t, filepath.Join(tmpDir, "skills_registry.json"), registry.filePath)
}

func TestRegistryLoadEmpty(t *testing.T) {
	registry, tmpDir := setupTestRegistry(t)
	defer teardownTestRegistry(tmpDir)

	// File doesn't exist yet, Load should return nil (empty registry is valid)
	err := registry.Load()
	assert.NoError(t, err)
	assert.Empty(t, registry.entries)
}

func TestRegistrySaveAndLoad(t *testing.T) {
	registry, tmpDir := setupTestRegistry(t)
	defer teardownTestRegistry(tmpDir)

	// Register a skill
	entry := RegistryEntry{
		SourceURL:             "https://example.com/skill",
		Version:               "1.0.0",
		Description:           "Test skill",
		InstalledInWorkspaces: []string{"ws1", "ws2"},
	}

	err := registry.Register("test-skill", entry)
	require.NoError(t, err)

	// Create a new registry instance to test load
	registry2, _ := setupTestRegistry(t)
	defer teardownTestRegistry(tmpDir)

	registry2.filePath = registry.filePath
	err = registry2.Load()
	require.NoError(t, err)

	entry2, ok := registry2.GetEntry("test-skill")
	assert.True(t, ok)
	assert.Equal(t, "https://example.com/skill", entry2.SourceURL)
	assert.Equal(t, "1.0.0", entry2.Version)
	assert.Equal(t, "Test skill", entry2.Description)
	assert.ElementsMatch(t, []string{"ws1", "ws2"}, entry2.InstalledInWorkspaces)
}

func TestRegistryRegister(t *testing.T) {
	registry, tmpDir := setupTestRegistry(t)
	defer teardownTestRegistry(tmpDir)

	entry := RegistryEntry{
		SourceURL:             "https://example.com/skill",
		Version:               "1.0.0",
		Description:           "Test skill",
		InstalledInWorkspaces: []string{"ws1"},
	}

	err := registry.Register("test-skill", entry)
	require.NoError(t, err)

	// Verify entry was added
	entryRetrieved, ok := registry.GetEntry("test-skill")
	assert.True(t, ok)
	assert.Equal(t, "https://example.com/skill", entryRetrieved.SourceURL)
	assert.Equal(t, "1.0.0", entryRetrieved.Version)
	assert.Equal(t, "Test skill", entryRetrieved.Description)
	assert.ElementsMatch(t, []string{"ws1"}, entryRetrieved.InstalledInWorkspaces)
}

func TestRegistryRegisterMergeWorkspaces(t *testing.T) {
	registry, tmpDir := setupTestRegistry(t)
	defer teardownTestRegistry(tmpDir)

	// Register first entry
	entry1 := RegistryEntry{
		SourceURL:             "https://example.com/skill",
		Version:               "1.0.0",
		Description:           "Test skill",
		InstalledInWorkspaces: []string{"ws1", "ws2"},
	}
	err := registry.Register("test-skill", entry1)
	require.NoError(t, err)

	// Register again with different workspaces
	entry2 := RegistryEntry{
		SourceURL:             "https://example.com/skill-v2",
		Version:               "2.0.0",
		Description:           "Test skill v2",
		InstalledInWorkspaces: []string{"ws2", "ws3"},
	}
	err = registry.Register("test-skill", entry2)
	require.NoError(t, err)

	// Verify entry was merged
	entryRetrieved, ok := registry.GetEntry("test-skill")
	assert.True(t, ok)
	// Should have workspaces from both: ws1, ws2, ws3
	assert.ElementsMatch(t, []string{"ws1", "ws2", "ws3"}, entryRetrieved.InstalledInWorkspaces)
}

func TestRegistryUnregister(t *testing.T) {
	registry, tmpDir := setupTestRegistry(t)
	defer teardownTestRegistry(tmpDir)

	// Register a skill
	entry := RegistryEntry{
		SourceURL:             "https://example.com/skill",
		Version:               "1.0.0",
		Description:           "Test skill",
		InstalledInWorkspaces: []string{"ws1"},
	}
	err := registry.Register("test-skill", entry)
	require.NoError(t, err)

	// Unregister
	err = registry.Unregister("test-skill")
	require.NoError(t, err)

	// Verify entry was removed
	_, ok := registry.GetEntry("test-skill")
	assert.False(t, ok)
}

func TestRegistryRemoveWorkspace(t *testing.T) {
	registry, tmpDir := setupTestRegistry(t)
	defer teardownTestRegistry(tmpDir)

	// Register skills with workspaces
	entry1 := RegistryEntry{
		SourceURL:             "https://example.com/skill1",
		Version:               "1.0.0",
		Description:           "Test skill 1",
		InstalledInWorkspaces: []string{"ws1", "ws2"},
	}
	err := registry.Register("skill1", entry1)
	require.NoError(t, err)

	entry2 := RegistryEntry{
		SourceURL:             "https://example.com/skill2",
		Version:               "1.0.0",
		Description:           "Test skill 2",
		InstalledInWorkspaces: []string{"ws2", "ws3"},
	}
	err = registry.Register("skill2", entry2)
	require.NoError(t, err)

	// Remove workspace ws2
	err = registry.RemoveWorkspace("ws2")
	require.NoError(t, err)

	// Verify skill1 now only has ws1
	entry1Retrieved, ok := registry.GetEntry("skill1")
	assert.True(t, ok)
	assert.ElementsMatch(t, []string{"ws1"}, entry1Retrieved.InstalledInWorkspaces)

	// Verify skill2 now only has ws3
	entry2Retrieved, ok := registry.GetEntry("skill2")
	assert.True(t, ok)
	assert.ElementsMatch(t, []string{"ws3"}, entry2Retrieved.InstalledInWorkspaces)
}

func TestRegistryGetEntry(t *testing.T) {
	registry, tmpDir := setupTestRegistry(t)
	defer teardownTestRegistry(tmpDir)

	// Get non-existent entry
	_, ok := registry.GetEntry("non-existent-skill")
	assert.False(t, ok)

	// Register and get existing entry
	entry := RegistryEntry{
		SourceURL:             "https://example.com/skill",
		Version:               "1.0.0",
		Description:           "Test skill",
		InstalledInWorkspaces: []string{"ws1"},
	}
	err := registry.Register("test-skill", entry)
	require.NoError(t, err)

	entryRetrieved, ok := registry.GetEntry("test-skill")
	assert.True(t, ok)
	assert.Equal(t, "https://example.com/skill", entryRetrieved.SourceURL)
}

func TestRegistryGetAll(t *testing.T) {
	registry, tmpDir := setupTestRegistry(t)
	defer teardownTestRegistry(tmpDir)

	// Register skills
	err := registry.Register("skill1", RegistryEntry{SourceURL: "url1", InstalledInWorkspaces: []string{"ws1"}})
	require.NoError(t, err)
	err = registry.Register("skill2", RegistryEntry{SourceURL: "url2", InstalledInWorkspaces: []string{"ws2"}})
	require.NoError(t, err)

	all := registry.GetAll()
	assert.Len(t, all, 2)
	assert.Contains(t, all, "skill1")
	assert.Contains(t, all, "skill2")
}

func TestRegistryAddWorkspace(t *testing.T) {
	registry, tmpDir := setupTestRegistry(t)
	defer teardownTestRegistry(tmpDir)

	// Register a skill
	err := registry.Register("test-skill", RegistryEntry{
		SourceURL:             "https://example.com/skill",
		Version:               "1.0.0",
		Description:           "Test skill",
		InstalledInWorkspaces: []string{"ws1"},
	})
	require.NoError(t, err)

	// Add workspace
	err = registry.AddWorkspace("test-skill", "ws2")
	require.NoError(t, err)

	entryRetrieved, ok := registry.GetEntry("test-skill")
	assert.True(t, ok)
	assert.ElementsMatch(t, []string{"ws1", "ws2"}, entryRetrieved.InstalledInWorkspaces)

	// Add same workspace again (should be no-op)
	err = registry.AddWorkspace("test-skill", "ws2")
	require.NoError(t, err)

	entryRetrieved, ok = registry.GetEntry("test-skill")
	assert.True(t, ok)
	assert.ElementsMatch(t, []string{"ws1", "ws2"}, entryRetrieved.InstalledInWorkspaces)
}

func TestRegistryRemoveWorkspaceFromSkill(t *testing.T) {
	registry, tmpDir := setupTestRegistry(t)
	defer teardownTestRegistry(tmpDir)

	// Register a skill
	err := registry.Register("test-skill", RegistryEntry{
		SourceURL:             "https://example.com/skill",
		Version:               "1.0.0",
		Description:           "Test skill",
		InstalledInWorkspaces: []string{"ws1", "ws2", "ws3"},
	})
	require.NoError(t, err)

	// Remove workspace ws2
	err = registry.RemoveWorkspaceFromSkill("test-skill", "ws2")
	require.NoError(t, err)

	entryRetrieved, ok := registry.GetEntry("test-skill")
	assert.True(t, ok)
	assert.ElementsMatch(t, []string{"ws1", "ws3"}, entryRetrieved.InstalledInWorkspaces)

	// Remove workspace ws1 (should remove skill entirely if no workspaces left)
	err = registry.RemoveWorkspaceFromSkill("test-skill", "ws1")
	require.NoError(t, err)

	err = registry.RemoveWorkspaceFromSkill("test-skill", "ws3")
	require.NoError(t, err)

	_, ok = registry.GetEntry("test-skill")
	assert.False(t, ok)
}

func TestRegistryRegisterMCPSkill(t *testing.T) {
	registry, tmpDir := setupTestRegistry(t)
	defer teardownTestRegistry(tmpDir)

	// Register an MCP skill
	toolSchemas := map[string]map[string]any{
		"tool1": {"type": "object", "properties": map[string]any{"arg1": map[string]any{"type": "string"}}},
		"tool2": {"type": "object", "properties": map[string]any{"arg2": map[string]any{"type": "integer"}}},
	}
	err := registry.RegisterMCPSkill("mcp-skill", "mcp-server-1", "MCP skill description", []string{"tool1", "tool2"}, toolSchemas)
	require.NoError(t, err)

	entry, ok := registry.GetEntry("mcp-skill")
	assert.True(t, ok)
	assert.Equal(t, "mcp:mcp-server-1", entry.SourceURL)
	assert.Equal(t, "remote", entry.Version)
	assert.Equal(t, "MCP skill description", entry.Description)
	assert.Equal(t, "mcp-server-1", entry.MCPServerKey)
	assert.ElementsMatch(t, []string{"tool1", "tool2"}, entry.Tools)
	assert.Empty(t, entry.InstalledInWorkspaces)
	assert.Equal(t, toolSchemas, entry.ToolSchemas)
}

func TestRegistryRegisterMCPSkillMergeWorkspaces(t *testing.T) {
	registry, tmpDir := setupTestRegistry(t)
	defer teardownTestRegistry(tmpDir)

	// Register a regular skill first
	err := registry.Register("mcp-skill", RegistryEntry{
		SourceURL:             "https://example.com/skill",
		Version:               "1.0.0",
		Description:           "Regular skill",
		InstalledInWorkspaces: []string{"ws1", "ws2"},
	})
	require.NoError(t, err)

	// Register as MCP skill (should merge workspaces)
	toolSchemas := map[string]map[string]any{
		"tool1": {"type": "object", "properties": map[string]any{"arg1": map[string]any{"type": "string"}}},
		"tool2": {"type": "object", "properties": map[string]any{"arg2": map[string]any{"type": "integer"}}},
	}
	err = registry.RegisterMCPSkill("mcp-skill", "mcp-server-1", "MCP skill description", []string{"tool1", "tool2"}, toolSchemas)
	require.NoError(t, err)

	entry, ok := registry.GetEntry("mcp-skill")
	assert.True(t, ok)
	assert.Equal(t, "mcp:mcp-server-1", entry.SourceURL)
	assert.Equal(t, "remote", entry.Version)
	assert.Equal(t, "MCP skill description", entry.Description)
	assert.Equal(t, "mcp-server-1", entry.MCPServerKey)
	assert.ElementsMatch(t, []string{"tool1", "tool2"}, entry.Tools)
	assert.ElementsMatch(t, []string{"ws1", "ws2"}, entry.InstalledInWorkspaces)
	assert.Equal(t, toolSchemas, entry.ToolSchemas)
}

func TestRegistryGetMCPSkills(t *testing.T) {
	registry, tmpDir := setupTestRegistry(t)
	defer teardownTestRegistry(tmpDir)

	// Register a regular skill
	err := registry.Register("regular-skill", RegistryEntry{
		SourceURL:             "https://example.com/skill",
		Version:               "1.0.0",
		Description:           "Regular skill",
		InstalledInWorkspaces: []string{"ws1"},
	})
	require.NoError(t, err)

	// Register an MCP skill
	toolSchemas := map[string]map[string]any{
		"tool1": {"type": "object", "properties": map[string]any{"arg1": map[string]any{"type": "string"}}},
	}
	err = registry.RegisterMCPSkill("mcp-skill", "mcp-server-1", "MCP skill description", []string{"tool1"}, toolSchemas)
	require.NoError(t, err)

	mcpSkills := registry.GetMCPSkills()
	assert.Len(t, mcpSkills, 1)
	assert.Contains(t, mcpSkills, "mcp-skill")
	assert.Equal(t, "mcp-server-1", mcpSkills["mcp-skill"].MCPServerKey)
	assert.Equal(t, toolSchemas, mcpSkills["mcp-skill"].ToolSchemas)
}
