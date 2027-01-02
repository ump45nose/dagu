// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

package agentcli

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/dagucloud/dagu/v3/internal/ir"
)

func TestOwnSignIns(t *testing.T) {
	t.Parallel()
	harness := func(config map[string]any) ir.Step {
		return ir.Step{ExecutorConfig: ir.ExecutorConfig{Type: "harness", Config: config}}
	}
	// use is a SignInUse with the agent by its name.
	type use struct {
		agent    string
		attempts []int
	}
	uses := func(of []SignInUse) []use {
		var out []use
		for _, u := range of {
			out = append(out, use{agent: u.Agent.Name, attempts: u.Attempts})
		}
		return out
	}
	custom := ir.HarnessDefinitions{"claude": {Binary: "my-claude"}}
	registered := ir.HarnessDefinitions{
		"claude-work": {Agent: &ir.RegisteredAgent{CLI: "claude"}},
		"claude-api":  {Agent: &ir.RegisteredAgent{CLI: "claude", Connection: "anthropic", Model: "sonnet"}},
	}
	llm := &ir.LLMConfig{Connection: "anthropic", Model: "sonnet"}

	for _, tc := range []struct {
		name    string
		step    ir.Step
		defs    ir.HarnessDefinitions
		inherit bool
		want    []use
	}{
		{name: "OwnSignIn", step: harness(map[string]any{"provider": "claude"}), want: []use{{"claude", []int{0}}}},
		{name: "Connection", step: harness(map[string]any{"provider": "claude", "connection": "anthropic", "model": "sonnet"})},
		{name: "InheritedConnection", step: harness(map[string]any{"provider": "claude"}), inherit: true},
		{name: "SettingsOption", step: harness(map[string]any{"provider": "claude", "settings": "/etc/claude.json"})},
		{name: "ProfileArg", step: harness(map[string]any{"provider": "codex", "args": []string{"--profile", "local"}})},
		{name: "Reference", step: harness(map[string]any{"provider": "${AGENT}"})},
		{name: "NoSignIn", step: harness(map[string]any{"provider": "gemini"})},
		{name: "CustomHarness", step: harness(map[string]any{"provider": "claude"}), defs: custom},
		{name: "Command", step: ir.Step{ExecutorConfig: ir.ExecutorConfig{Type: "command"}}},
		{
			// A fallback that runs once the first attempt fails counts too,
			// and a CLI counts once, with each attempt that runs it so.
			name: "Fallbacks",
			step: harness(map[string]any{"provider": "codex", "fallback": []any{
				map[string]any{"provider": "claude", "connection": "anthropic", "model": "sonnet"},
				map[string]any{"provider": "claude"},
				map[string]any{"provider": "codex"},
			}}),
			want: []use{{"codex", []int{0, 3}}, {"claude", []int{2}}},
		},
		{
			// Each agent of a CLI has a sign-in of its own. One takes the
			// connection of its entry, and never llm.connection.
			name: "RegisteredAgents",
			step: harness(map[string]any{"provider": "claude", "fallback": []any{
				map[string]any{"provider": "claude-work"},
				map[string]any{"provider": "claude-api"},
			}}),
			defs: registered, inherit: true,
			want: []use{{"claude-work", []int{1}}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := OwnSignIns(tc.step, tc.defs, llm, tc.inherit)
			assert.Equal(t, tc.want, uses(got))
		})
	}
}
