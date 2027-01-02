// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

package agentcli

import (
	"runtime"
	"strings"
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
			name: "CustomHarness", dag: ir.DAG{Harnesses: ir.HarnessDefinitions{"amp": {Binary: "my-amp"}}},
			step: harness(map[string]any{"provider": "amp"}),
		},
		{name: "Snapshot", step: harness(map[string]any{"provider": "amp-team"}), want: []string{"amp-team"}},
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

var toolKey = AgentKey{Env: "TOOL_KEY", TokenEnv: []string{"TOOL_TOKEN"}, ProviderEnv: []string{"TOOL_PROVIDER"}}

// The key replaces each credential that the CLI would use instead of it.
func TestAgentKeyEnviron(t *testing.T) {
	t.Parallel()
	assert.Equal(t, []string{"PATH=/bin", "TOOL_TOKEN=token", "TOOL_KEY=new"},
		toolKey.Environ([]string{"PATH=/bin", "TOOL_KEY=old", "TOOL_TOKEN=token", "TOOL_PROVIDER=https://other.example"}, "new"))
}

// A variable in other letter case is a credential of the step, and one that
// the key replaces, only on Windows, which reads it as the same variable.
func TestAgentKeyLetterCase(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"TOOL_KEY", "TOOL_TOKEN", "TOOL_PROVIDER"} {
		assert.True(t, toolKey.IsCredential(name), name)
		assert.Equal(t, runtime.GOOS == "windows", toolKey.IsCredential(strings.ToLower(name)), name)
	}
	assert.False(t, toolKey.IsCredential("PATH"))

	kept := []string{"tool_key=old", "TOOL_KEY=new"}
	if runtime.GOOS == "windows" {
		kept = kept[1:]
	}
	assert.Equal(t, kept, toolKey.Environ([]string{"tool_key=old"}, "new"))
}
