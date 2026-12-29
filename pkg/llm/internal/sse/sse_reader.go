// Package sse provides a unified SSE stream reader for LLM providers.
package sse

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"github.com/norman/norman/pkg/llm/api"
	"github.com/norman/norman/pkg/logging"
)

// sseStreamReader yields incremental chunks from a streaming SSE response.
// It handles OpenAI-compatible SSE format (with choices, usage, timings, reasoning_content, tool_calls).
type sseStreamReader struct {
	resp         *http.Response
	done         chan struct{}
	providerName string
	usage        *api.Usage // accumulated usage from SSE stream
	scanner      *bufio.Scanner
	ctx          context.Context
}

// NewStreamReader creates a new SSE stream reader.
func NewStreamReader(ctx context.Context, resp *http.Response, providerName string) api.StreamReader {
	return &sseStreamReader{
		resp:         resp,
		done:         make(chan struct{}),
		providerName: providerName,
		scanner:      bufio.NewScanner(resp.Body),
		ctx:          ctx,
	}
}

func (s *sseStreamReader) Next() (api.Chunk, error) {
	for s.scanner.Scan() {
		line := s.scanner.Text()
		if line == "" {
			continue // empty line between events
		}

		if line == "data: [DONE]" {
			chunk := api.Chunk{FinishReason: "[done]"}
			if s.usage != nil {
				chunk.Usage = s.usage
			}
			return chunk, nil
		}

		if !strings.HasPrefix(line, "data: ") {
			continue
		}

		rawData := strings.TrimPrefix(line, "data: ")

		// Parse as JSON for the main processing and tool call info extraction
		var delta map[string]interface{}
		if err := json.Unmarshal([]byte(rawData), &delta); err != nil {
			// Do not silently skip — log the full raw data for debugging.
			logging.Error(s.ctx, "[llm] SSE parse error", slog.String("provider", s.providerName), slog.Any("error", err), slog.String("raw_data", rawData))
			return api.Chunk{}, fmt.Errorf("SSE parse error: %w", err)
		}

		// Debug: expose raw SSE data for troubleshooting with tool call info if present.
		logAttrs := []any{slog.String("provider", s.providerName), slog.String("raw_data", rawData)}
		if choices, ok := delta["choices"].([]interface{}); ok && len(choices) > 0 {
			if choice, ok := choices[0].(map[string]interface{}); ok {
				if deltaMap, ok := choice["delta"].(map[string]interface{}); ok {
					if tcArr, ok := deltaMap["tool_calls"].([]interface{}); ok && len(tcArr) > 0 {
						// Extract tool call info for logging
						var toolCallInfo string
						for _, tcRaw := range tcArr {
							if tcMap, ok := tcRaw.(map[string]interface{}); ok {
								if fnRaw, ok := tcMap["function"].(map[string]interface{}); ok {
									if name, ok := fnRaw["name"].(string); ok {
										toolCallInfo = fmt.Sprintf(" tool_call_name=%s", name)
									}
									if args, ok := fnRaw["arguments"].(string); ok {
										preview := args
										if len(preview) > 50 {
											preview = preview[:50] + "..."
										}
										toolCallInfo += fmt.Sprintf(" tool_call_args_preview=%q", preview)
									}
								}
							}
						}
						if toolCallInfo != "" {
							logAttrs = append(logAttrs, slog.String("tool_call_info", toolCallInfo))
						}
					}
				}
			}
		}
		logging.Debug(s.ctx, "[llm] SSE raw data", logAttrs...)

		// Debug: show actual JSON keys to diagnose parser mismatch.
		keys := make([]string, 0, len(delta))
		for k := range delta {
			keys = append(keys, k)
		}
		logging.Debug(s.ctx, "[llm] SSE delta keys", slog.String("provider", s.providerName), slog.Any("keys", keys))

		chunk := api.Chunk{}

		// Check if it's the final chunk with choices: [] and usage/timings
		choices, isChoices := delta["choices"].([]interface{})
		if isChoices && len(choices) == 0 {
			// Final chunk: {"choices":[],"created":...,"usage":...,"timings":...}
			if usageMap, ok := delta["usage"].(map[string]interface{}); ok {
				s.usage = &api.Usage{}
				if promptTokens, ok := usageMap["prompt_tokens"].(float64); ok {
					s.usage.PromptTokens = int(promptTokens)
				}
				if completionTokens, ok := usageMap["completion_tokens"].(float64); ok {
					s.usage.CompletionTokens = int(completionTokens)
				}
				if totalTokens, ok := usageMap["total_tokens"].(float64); ok {
					s.usage.TotalTokens = int(totalTokens)
				}
				// Extract cached_tokens from usage or prompt_tokens_details
				if cachedTokens, ok := usageMap["cached_tokens"].(float64); ok {
					s.usage.CachedTokens = int(cachedTokens)
				} else if promptTokensDetails, ok := usageMap["prompt_tokens_details"].(map[string]interface{}); ok {
					if cachedTokens, ok := promptTokensDetails["cached_tokens"].(float64); ok {
						s.usage.CachedTokens = int(cachedTokens)
					}
				}
			}
			// Extract timings
			logging.Debug(s.ctx, "[llm] Checking timings map", slog.String("provider", s.providerName), slog.Bool("exists", delta["timings"] != nil))
			if timingsMap, ok := delta["timings"].(map[string]interface{}); ok {
				logging.Debug(s.ctx, "[llm] Timings map extracted successfully", slog.String("provider", s.providerName), slog.Any("keys", getMapKeys(timingsMap)))
				if s.usage == nil {
					s.usage = &api.Usage{}
				}
				if cacheN, ok := extractFloat(timingsMap, "cache_n"); ok {
					s.usage.CacheN = int(cacheN)
				}
				if promptN, ok := extractFloat(timingsMap, "prompt_n"); ok {
					s.usage.PromptN = int(promptN)
				}
				if predictN, ok := extractFloat(timingsMap, "predicted_n"); ok {
					s.usage.PredictN = int(predictN)
				}
				if promptMS, ok := extractFloat(timingsMap, "prompt_ms"); ok {
					s.usage.PromptMS = promptMS
				}
				if predictMS, ok := extractFloat(timingsMap, "predicted_ms"); ok {
					s.usage.PredictMS = predictMS
				}
				if promptPerTokenMS, ok := extractFloat(timingsMap, "prompt_per_token_ms"); ok {
					s.usage.PromptPerTokenMS = promptPerTokenMS
				}
				if predictPerTokenMS, ok := extractFloat(timingsMap, "predicted_per_token_ms"); ok {
					s.usage.PredictPerTokenMS = predictPerTokenMS
				}
				if promptPerSecond, ok := extractFloat(timingsMap, "prompt_per_second"); ok {
					s.usage.PromptPerSecond = promptPerSecond
				}
				if predictPerSecond, ok := extractFloat(timingsMap, "predicted_per_second"); ok {
					s.usage.PredictPerSecond = predictPerSecond
				}
				logging.Debug(s.ctx, "[llm] Timings extracted", slog.String("provider", s.providerName), slog.Int("cache_n", s.usage.CacheN), slog.Int("prompt_n", s.usage.PromptN), slog.Int("predict_n", s.usage.PredictN), slog.Float64("prompt_ms", s.usage.PromptMS), slog.Float64("predict_ms", s.usage.PredictMS))
			} else {
				logging.Error(s.ctx, "[llm] Failed to extract timings map from delta", slog.String("provider", s.providerName))
			}
			chunk.FinishReason = "[done]"
			if s.usage != nil {
				chunk.Usage = s.usage
			}
			return chunk, nil
		}

		// OpenAI SSE format: {"choices":[{"delta":{"content":"...","tool_calls":[...]},"finish_reason":null}]}
		if choices, ok := delta["choices"].([]interface{}); ok && len(choices) > 0 {
			if choice, ok := choices[0].(map[string]interface{}); ok {
				if deltaMap, ok := choice["delta"].(map[string]interface{}); ok {
					if content, ok := deltaMap["content"].(string); ok {
						chunk.Delta = content
					}
					// Extract reasoning/thinking content (for models like o1/o3 that support it).
					if reasoning, ok := deltaMap["reasoning_content"].(string); ok {
						chunk.ReasoningContent = reasoning
					}
					// Extract tool calls from delta.tool_calls array.
					if tcArr, ok := deltaMap["tool_calls"].([]interface{}); ok && len(tcArr) > 0 {
						for _, tcRaw := range tcArr {
							tcMap, ok := tcRaw.(map[string]interface{})
							if !ok {
								continue
							}
							id, _ := tcMap["id"].(string)
							fnRaw, _ := tcMap["function"].(map[string]interface{})
							name, _ := fnRaw["name"].(string)

							// Arguments are normally a JSON string; handle map if provider returns parsed object.
							argsRaw, ok := fnRaw["arguments"].(string)
							if !ok {
								if m, ok := fnRaw["arguments"].(map[string]interface{}); ok {
									b, _ := json.Marshal(m)
									argsRaw = string(b)
								}
							}

							// Only add tool call if it has a valid name or id.
							// Continuation chunks may only have arguments, but they must have a valid id or name from a previous chunk.
							// If we have arguments but no id and no name, this is likely a malformed streaming chunk (e.g., URL being streamed as arguments).
							if name != "" || id != "" {
								chunk.ToolCalls = append(chunk.ToolCalls, api.ToolCall{
									ID:        id,
									Name:      name,
									Arguments: json.RawMessage(argsRaw),
								})
							} else if argsRaw != "" {
								// If we only have arguments but no id or name, skip this chunk to prevent malformed tool calls
								// (e.g., LLM streaming URL characters as tool call arguments)
								continue
							}
						}
					}
				}
				if fr, ok := choice["finish_reason"].(string); ok {
					chunk.FinishReason = fr
				}
			}
		}

		// Extract usage from SSE event if present at root level
		if usageMap, ok := delta["usage"].(map[string]interface{}); ok {
			s.usage = &api.Usage{}
			if promptTokens, ok := usageMap["prompt_tokens"].(float64); ok {
				s.usage.PromptTokens = int(promptTokens)
			}
			if completionTokens, ok := usageMap["completion_tokens"].(float64); ok {
				s.usage.CompletionTokens = int(completionTokens)
			}
			if totalTokens, ok := usageMap["total_tokens"].(float64); ok {
				s.usage.TotalTokens = int(totalTokens)
			}
			// Extract cached_tokens from usage or prompt_tokens_details
			if cachedTokens, ok := usageMap["cached_tokens"].(float64); ok {
				s.usage.CachedTokens = int(cachedTokens)
			} else if promptTokensDetails, ok := usageMap["prompt_tokens_details"].(map[string]interface{}); ok {
				if cachedTokens, ok := promptTokensDetails["cached_tokens"].(float64); ok {
					s.usage.CachedTokens = int(cachedTokens)
				}
			}
			// Extract timings if present at root level
			if timingsMap, ok := delta["timings"].(map[string]interface{}); ok {
				if s.usage == nil {
					s.usage = &api.Usage{}
				}
				if cacheN, ok := extractFloat(timingsMap, "cache_n"); ok {
					s.usage.CacheN = int(cacheN)
				}
				if promptN, ok := extractFloat(timingsMap, "prompt_n"); ok {
					s.usage.PromptN = int(promptN)
				}
				if predictN, ok := extractFloat(timingsMap, "predicted_n"); ok {
					s.usage.PredictN = int(predictN)
				}
				if promptMS, ok := extractFloat(timingsMap, "prompt_ms"); ok {
					s.usage.PromptMS = promptMS
				}
				if predictMS, ok := extractFloat(timingsMap, "predicted_ms"); ok {
					s.usage.PredictMS = predictMS
				}
				if promptPerTokenMS, ok := extractFloat(timingsMap, "prompt_per_token_ms"); ok {
					s.usage.PromptPerTokenMS = promptPerTokenMS
				}
				if predictPerTokenMS, ok := extractFloat(timingsMap, "predicted_per_token_ms"); ok {
					s.usage.PredictPerTokenMS = predictPerTokenMS
				}
				if promptPerSecond, ok := extractFloat(timingsMap, "prompt_per_second"); ok {
					s.usage.PromptPerSecond = promptPerSecond
				}
				if predictPerSecond, ok := extractFloat(timingsMap, "predicted_per_second"); ok {
					s.usage.PredictPerSecond = predictPerSecond
				}
			}
		}

		logging.Debug(s.ctx, "[llm] SSE parsed", slog.String("provider", s.providerName), slog.String("delta", chunk.Delta), slog.String("finish_reason", chunk.FinishReason), slog.Int("tool_calls_count", len(chunk.ToolCalls)), slog.String("reasoning_content", chunk.ReasoningContent))

		return chunk, nil
	}
	if err := s.scanner.Err(); err != nil {
		return api.Chunk{}, fmt.Errorf("scanner error: %w", err)
	}
	return api.Chunk{FinishReason: "[done]"}, nil
}

func (s *sseStreamReader) Close() error {
	if s.resp != nil && s.resp.Body != nil {
		return s.resp.Body.Close()
	}
	if s.done != nil {
		close(s.done)
	}
	return nil
}

// getMapKeys returns the keys of a map[string]interface{}.
func getMapKeys(m map[string]interface{}) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	return keys
}

// extractFloat extracts a float64 value from a map[string]interface{} by key.
func extractFloat(m map[string]interface{}, key string) (float64, bool) {
	val, ok := m[key]
	if !ok {
		return 0, false
	}
	switch v := val.(type) {
	case float64:
		return v, true
	case int:
		return float64(v), true
	case json.Number:
		f, err := v.Float64()
		if err != nil {
			return 0, false
		}
		return f, true
	default:
		return 0, false
	}
}
