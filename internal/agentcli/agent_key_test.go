// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

package agentcli

import (
	"runtime"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/dagucloud/dagu/v3/internal/ir"
)

func TestKeyedAgents(t *testing.T) {
	t.Parallel()
	harness := func(config map[string]any) ir.Step {
		return ir.Step{ExecutorConfig: ir.ExecutorConfig{Type: "harness", Config: config}}
	}
	inContainer := harness(map[string]any{"provider": "amp"})
	inContainer.Container = &ir.Container{Image: "alpine"}

	for _, tc := range []struct {
		name string
		dag  ir.DAG
		step ir.Step
		want []string
		open bool
	}{
		{name: "Agent", step: harness(map[string]any{"provider": "amp"}), want: []string{"amp"}},
		{name: "NoKey", step: harness(map[string]any{"provider": "claude"})},
		{name: "Connection", step: harness(map[string]any{"provider": "copilot", "connection": "openai", "model": "gpt-5"})},
		{
			name: "Fallbacks",
			step: harness(map[string]any{"provider": "copilot", "connection": "openai", "fallback": []any{
				map[string]any{"provider": "droid"}, map[string]any{"provider": "${AGENT}"},
			}}),
			want: []string{"droid"}, open: true,
		},
		{
			name: "RegisteredAgents", dag: ir.DAG{Harnesses: ir.HarnessDefinitions{
				"amp-work":     {Agent: &ir.RegisteredAgent{CLI: "amp"}},
				"copilot-work": {Agent: &ir.RegisteredAgent{CLI: "copilot", Connection: "openai"}},
				"claude-work":  {Agent: &ir.RegisteredAgent{CLI: "claude"}},
			}},
			step: harness(map[string]any{"provider": "amp-work", "fallback": []any{
				map[string]any{"provider": "copilot-work"}, map[string]any{"provider": "claude-work"},
			}}),
			want: []string{"amp-work"},
		},
		{
			name: "CustomHarness", dag: ir.DAG{Harnesses: ir.HarnessDefinitions{"amp": {Binary: "my-amp"}}},
			step: harness(map[string]any{"provider": "amp"}),
		},
		{name: "Unknown", step: harness(map[string]any{"provider": "amp-team"})},
		{name: "Container", step: inContainer},
		{name: "DAGContainer", dag: ir.DAG{Container: &ir.Container{Image: "alpine"}}, step: harness(map[string]any{"provider": "amp"})},
		{name: "Command", step: ir.Step{ExecutorConfig: ir.ExecutorConfig{Type: "command"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			agents, open := KeyedAgents(&tc.dag, tc.step)
			assert.Equal(t, tc.want, agents)
			assert.Equal(t, tc.open, open)
		})
	}
}

var toolCLI = CLI{
	KeyEnv: "TOOL_KEY", CredentialEnv: []string{"TOOL_PROVIDER"}, AgentKey: &AgentKey{},
}

// The key replaces each credential that the CLI would use instead of it.
// Windows reads a name in any letter case as the same variable.
func TestKeyEnviron(t *testing.T) {
	t.Parallel()
	want := []string{"PATH=/bin", "tool_key=old", "GH_TOKEN=token", "TOOL_KEY=new"}
	if runtime.GOOS == "windows" {
		want = slices.Delete(want, 1, 2)
	}
	assert.Equal(t, want, toolCLI.KeyEnviron(
		[]string{"PATH=/bin", "TOOL_KEY=old", "tool_key=old", "GH_TOKEN=token", "TOOL_PROVIDER=https://other.example"}, "new"))
}
