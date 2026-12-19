package llm

import (
	"encoding/json"
	"testing"

	"github.com/norman/norman/pkg/llm/api"
)

func TestParseToolCalls_StructuredToolCalls(t *testing.T) {
	// Test structured tool_calls array in message content (OpenAI API response format)
	content := `{
		"tool_calls": [
			{
				"id": "call_123",
				"function": {
					"name": "ask_user",
					"arguments": "{\"question\":\"Do you like red?\"}"
				}
			},
			{
				"id": "call_456",
				"function": {
					"name": "bash",
					"arguments": "{\"command\":\"ls -la\"}"
				}
			}
		]
	}`

	msg := Message{
		Role:    "assistant",
		Content: content,
	}

	calls := ParseToolCalls(msg)

	if len(calls) != 2 {
		t.Fatalf("expected 2 tool calls, got %d", len(calls))
	}

	// Verify first tool call
	if calls[0].ID != "call_123" {
		t.Errorf("expected tool call 0 ID 'call_123', got '%s'", calls[0].ID)
	}
	if calls[0].Name != "ask_user" {
		t.Errorf("expected tool call 0 name 'ask_user', got '%s'", calls[0].Name)
	}
	expectedArgs0 := `{"question":"Do you like red?"}`
	if string(calls[0].Arguments) != expectedArgs0 {
		t.Errorf("expected tool call 0 arguments '%s', got '%s'", expectedArgs0, string(calls[0].Arguments))
	}

	// Verify second tool call
	if calls[1].ID != "call_456" {
		t.Errorf("expected tool call 1 ID 'call_456', got '%s'", calls[1].ID)
	}
	if calls[1].Name != "bash" {
		t.Errorf("expected tool call 1 name 'bash', got '%s'", calls[1].Name)
	}
	expectedArgs1 := `{"command":"ls -la"}`
	if string(calls[1].Arguments) != expectedArgs1 {
		t.Errorf("expected tool call 1 arguments '%s', got '%s'", expectedArgs1, string(calls[1].Arguments))
	}
}

func TestParseToolCalls_LegacyJSONInContent(t *testing.T) {
	// Test legacy JSON-in-content format
	content := `{"name": "ask_user", "question": "Do you like red?"}`

	msg := Message{
		Role:    "assistant",
		Content: content,
	}

	calls := ParseToolCalls(msg)

	if len(calls) != 1 {
		t.Fatalf("expected 1 tool call, got %d", len(calls))
	}

	if calls[0].Name != "ask_user" {
		t.Errorf("expected tool call name 'ask_user', got '%s'", calls[0].Name)
	}
	// Legacy JSON-in-content sets ArgumentsTyped, and Arguments is formatted as map[string]interface{} string
	if calls[0].ArgumentsTyped == nil {
		t.Errorf("expected tool call to have ArgumentsTyped set for legacy JSON-in-content")
	}
	question, ok := calls[0].ArgumentsTyped["question"].(string)
	if !ok {
		t.Errorf("expected question to be string in ArgumentsTyped, got %T", calls[0].ArgumentsTyped["question"])
	}
	if question != "Do you like red?" {
		t.Errorf("expected question 'Do you like red?', got '%s'", question)
	}
}

func TestParseToolCalls_NoToolCalls(t *testing.T) {
	// Test message with no tool calls
	content := "I will help you with that."

	msg := Message{
		Role:    "assistant",
		Content: content,
	}

	calls := ParseToolCalls(msg)

	if len(calls) != 0 {
		t.Errorf("expected 0 tool calls, got %d", len(calls))
	}
}

func TestParseToolCalls_NonAssistantRole(t *testing.T) {
	// Test message with non-assistant role
	content := `{"tool_calls": [{"id": "call_123", "function": {"name": "ask_user", "arguments": "{}"}}]}`

	msg := Message{
		Role:    "user",
		Content: content,
	}

	calls := ParseToolCalls(msg)

	if len(calls) != 0 {
		t.Errorf("expected 0 tool calls for non-assistant role, got %d", len(calls))
	}
}

func TestParseToolCalls_EmptyContent(t *testing.T) {
	msg := Message{
		Role:    "assistant",
		Content: "",
	}

	calls := ParseToolCalls(msg)

	if len(calls) != 0 {
		t.Errorf("expected 0 tool calls for empty content, got %d", len(calls))
	}
}

func TestToolCall_ParseArguments_ValidJSON(t *testing.T) {
	tc := ToolCall{
		ID:        "call_123",
		Name:      "ask_user",
		Arguments: json.RawMessage(`{"question":"Do you like red?"}`),
	}

	args := tc.ParseArguments()
	if args == nil {
		t.Fatal("expected parsed arguments, got nil")
	}

	question, ok := args["question"].(string)
	if !ok {
		t.Errorf("expected question to be string, got %T", args["question"])
	}
	if question != "Do you like red?" {
		t.Errorf("expected question 'Do you like red?', got '%s'", question)
	}
}

func TestToolCall_ParseArguments_InvalidJSON(t *testing.T) {
	// Test with incomplete/invalid JSON (simulating the "unexpected end of JSON input" case)
	tc := ToolCall{
		ID:        "call_456",
		Name:      "ask_user",
		Arguments: json.RawMessage(`{"question":"Do you like red`), // incomplete JSON
	}

	args := tc.ParseArguments()
	if args != nil {
		t.Errorf("expected nil for invalid JSON arguments, got %v", args)
	}
}

func TestToolCall_ParseArguments_EmptyArguments(t *testing.T) {
	tc := ToolCall{
		ID:        "call_789",
		Name:      "bash",
		Arguments: json.RawMessage(``),
	}

	args := tc.ParseArguments()
	if args != nil {
		t.Errorf("expected nil for empty arguments, got %v", args)
	}
}

func TestToolCall_ParseArguments_MalformedJSON(t *testing.T) {
	// Test with malformed JSON (missing closing brace)
	tc := ToolCall{
		ID:        "call_malformed",
		Name:      "bash",
		Arguments: json.RawMessage(`{"command":"ls -la"`),
	}

	args := tc.ParseArguments()
	if args != nil {
		t.Errorf("expected nil for malformed JSON arguments, got %v", args)
	}
}

func TestToolCall_AccumulationWithInvalidArgs(t *testing.T) {
	// Simulate the validation logic in pkg/agent/loop.go:
	// "Validate accumulated args; keep incomplete ones so the dispatcher can return an error tool result."
	toolCalls := []api.ToolCall{
		{
			ID:        "call_valid",
			Name:      "ask_user",
			Arguments: json.RawMessage(`{"question":"Valid question?"}`),
		},
		{
			ID:        "call_invalid",
			Name:      "ask_user",
			Arguments: json.RawMessage(`{"question":"Invalid`), // incomplete JSON
		},
	}

	validCalls := []api.ToolCall{}
	for _, tc := range toolCalls {
		var m map[string]interface{}
		if err := json.Unmarshal(tc.Arguments, &m); err != nil {
			// Keep the tool call with raw arguments so the dispatcher can return an error tool result
			validCalls = append(validCalls, tc)
			continue
		}
		validCalls = append(validCalls, tc)
	}

	if len(validCalls) != 2 {
		t.Fatalf("expected 2 valid calls after validation, got %d", len(validCalls))
	}

	// Verify the first call has valid arguments that can be unmarshaled
	var firstArgs map[string]interface{}
	if err := json.Unmarshal(validCalls[0].Arguments, &firstArgs); err != nil {
		t.Errorf("expected first tool call arguments to be valid JSON, got error: %v", err)
	}
	if firstArgs["question"] != "Valid question?" {
		t.Errorf("expected first tool call question 'Valid question?', got '%v'", firstArgs["question"])
	}

	// Verify the second call has raw arguments (incomplete JSON)
	expectedInvalidArgs := `{"question":"Invalid`
	if string(validCalls[1].Arguments) != expectedInvalidArgs {
		t.Errorf("expected second tool call to have raw incomplete arguments, got '%s'", string(validCalls[1].Arguments))
	}

	// Verify the second call cannot be unmarshaled
	var secondArgs map[string]interface{}
	if err := json.Unmarshal(validCalls[1].Arguments, &secondArgs); err == nil {
		t.Errorf("expected second tool call arguments to be invalid JSON, but unmarshal succeeded")
	}
}
