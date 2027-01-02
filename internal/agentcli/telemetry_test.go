// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

package agentcli

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/dagucloud/dagu/v3/internal/ir"
)

// A CLI's telemetry reads the usage of a model request from the event that
// the CLI exports for one, as the CLI wrote it, and from no other event.
func TestTelemetryUsage(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		cli   string
		event TelemetryEvent
		want  ir.ModelUsage
		ok    bool
	}{
		"antigravity request": {cli: "antigravity", ok: true,
			event: TelemetryEvent{Name: "antigravity.gen_ai.usage", Attrs: map[string]string{
				"gen_ai.response.model": "gemini-3.5-flash", "gen_ai.usage.input_tokens": "60", "gen_ai.usage.output_tokens": "13",
				"gen_ai.usage.cache_read.input_tokens": "20", "gen_ai.usage.cache_creation.input_tokens": "5",
			}},
			want: ir.ModelUsage{Model: "gemini-3.5-flash", Calls: 1, InputTokens: 85, CachedInputTokens: 20, CacheWriteTokens: 5, OutputTokens: 13},
		},
		"antigravity tool": {cli: "antigravity", event: TelemetryEvent{Name: "antigravity.tool_call", Attrs: map[string]string{"tool_name": "read_file"}}},
		"claude request": {cli: "claude", ok: true,
			event: TelemetryEvent{Name: "api_request", Attrs: map[string]string{
				"model": "claude-haiku-5-5", "input_tokens": "2", "cache_read_tokens": "12023",
				"cache_creation_tokens": "21771", "output_tokens": "4", "cost_usd": "0.00447663",
			}},
			want: ir.ModelUsage{Model: "claude-haiku-5-5", Calls: 1, InputTokens: 33796, CachedInputTokens: 12023, CacheWriteTokens: 21771, OutputTokens: 4},
		},
		"claude prompt": {cli: "claude", event: TelemetryEvent{Name: "user_prompt", Attrs: map[string]string{"prompt_length": "18"}}},
		"codex request": {cli: "codex", ok: true,
			event: TelemetryEvent{Name: "codex.sse_event", Attrs: map[string]string{
				"event.kind": "response.completed", "model": "gpt-6.3-astra", "input_token_count": "18630",
				"cached_token_count": "11008", "cache_write_token_count": "0", "output_token_count": "5",
				"reasoning_token_count": "2", "tool_token_count": "18635",
			}},
			want: ir.ModelUsage{Model: "gpt-6.3-astra", Calls: 1, InputTokens: 18630, CachedInputTokens: 11008, OutputTokens: 5, ReasoningTokens: 2},
		},
		"codex end of stream": {cli: "codex", event: TelemetryEvent{Name: "codex.sse_event", Attrs: map[string]string{"event.kind": "response.completed", "model": "gpt-5.5", "duration_ms": "0"}}},
		"codex stream event":  {cli: "codex", event: TelemetryEvent{Name: "codex.sse_event", Attrs: map[string]string{"event.kind": "response.output_text.delta"}}},
		"grok request": {cli: "grok", ok: true,
			event: TelemetryEvent{Name: "grok_code.api_request", Attrs: map[string]string{
				"model": "grok-4.6", "input_tokens": "18630", "cache_read_tokens": "11008", "cache_creation_tokens": "12",
				"output_tokens": "25", "reasoning_tokens": "20", "stop_reason": "end_turn", "duration_ms": "812",
			}},
			want: ir.ModelUsage{Model: "grok-4.6", Calls: 1, InputTokens: 18630, CachedInputTokens: 11008, CacheWriteTokens: 12, OutputTokens: 25, ReasoningTokens: 20},
		},
		"grok error": {cli: "grok", event: TelemetryEvent{Name: "grok_code.api_error", Attrs: map[string]string{"model": "grok-4.6", "status_code": "429"}}},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			cli, found := Lookup(tt.cli)
			require.True(t, found)
			usage, ok := cli.Telemetry.Usage(tt.event)
			assert.Equal(t, tt.ok, ok)
			assert.Equal(t, tt.want, usage)
		})
	}
}
