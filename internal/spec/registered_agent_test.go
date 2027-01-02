// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

package spec_test

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/dagucloud/dagu/v3/internal/ir"
	"github.com/dagucloud/dagu/v3/internal/spec"
)

// agentsBase is a base config with a default agent and agents of their own
// logins.
const agentsBase = `
harness:
  provider: claude-work
  model: opus
  args: [--verbose]
  fallback:
    - provider: claude-api
harnesses:
  claude-work:
    cli: claude
    config_dir: ~/.claude-work
    model: sonnet
  claude-api:
    cli: claude
    connection: anthropic-main
    model: haiku
    effort: low
  copilot-personal:
    cli: copilot
`

// loadWithBase loads the DAG with base as its base config. It returns the
// build errors, or nil when there is none.
func loadWithBase(t *testing.T, base, yamlText string) (*ir.DAG, error) {
	t.Helper()
	dag, err := spec.LoadYAML(t.Context(), []byte(yamlText),
		spec.WithDAGsDir(t.TempDir()), spec.WithBaseConfigContent([]byte(base)), spec.WithAllowBuildErrors())
	require.NoError(t, err)
	return dag, errors.Join(dag.BuildErrors...)
}

// An entry of harnesses with cli is a registered agent, which the snapshot of
// a run keeps, unlike a custom CLI. An entry of the DAG replaces the one of
// the base config whole.
func TestRegisteredAgents(t *testing.T) {
	t.Parallel()

	dag, err := loadWithBase(t, agentsBase, `
harnesses:
  claude-work:
    cli: claude
    connection: anthropic-work
    model: opus
  copilot-personal: null
  custom:
    binary: my-agent
steps:
  - run: echo
`)
	require.NoError(t, err)
	assert.Equal(t, &ir.RegisteredAgent{CLI: "claude", Connection: "anthropic-work", Model: "opus"}, dag.Harnesses["claude-work"].Agent)
	assert.Equal(t, &ir.RegisteredAgent{CLI: "claude", Connection: "anthropic-main", Model: "haiku", Effort: "low"}, dag.Harnesses["claude-api"].Agent)
	assert.NotContains(t, dag.Harnesses, "copilot-personal")

	data, err := json.Marshal(dag)
	require.NoError(t, err)
	var snapshot ir.DAG
	require.NoError(t, json.Unmarshal(data, &snapshot))
	assert.Equal(t, ir.HarnessDefinitions{"claude-work": dag.Harnesses["claude-work"], "claude-api": dag.Harnesses["claude-api"]}, snapshot.Harnesses)
}

// Each fault of a registered agent is an error that names the key.
func TestRegisteredAgentErrors(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct{ name, entry, want string }{
		{"claude-work", "cli: claud", `field 'harnesses.claude-work.cli': "claud" is no built-in CLI`},
		{"claude-work", "cli: claud", `Did you mean "claude"?`},
		{"claude-work", "cli: claude, binary: claude", "field 'harnesses.claude-work.binary': an entry with cli takes only cli, connection, config_dir, model, effort"},
		{"claude-work", "cli: claude, model: 5", "field 'harnesses.claude-work.model': model must be a non-empty string"},
		{"claude-work", "cli: claude, config_dir: '${DIR}'", "field 'harnesses.claude-work.config_dir': config_dir must be a literal value, not a reference"},
		{"claude-work", "cli: claude, effort: huge", "field 'harnesses.claude-work.effort': effort must be one of low, medium, high, xhigh, max"},
		{"claude-work", "cli: claude, connection: Main", `field 'harnesses.claude-work.connection': "Main" must be up to 63 lowercase letters`},
		{"copilot-work", "cli: copilot, config_dir: /srv/work", "field 'harnesses.copilot-work.config_dir': copilot keeps no login in a folder that Dagu can choose"},
		{"amp-work", "cli: amp, connection: main", "field 'harnesses.amp-work.connection': adapter_missing"},
		{"grok-work", "cli: grok", "field 'harnesses.grok-work.cli': Dagu cannot keep a second login of grok apart from the one that it has; use provider: grok"},
		{"antigravity-work", "cli: antigravity, connection: main", "field 'harnesses.antigravity-work.cli': Dagu cannot keep a second login of antigravity apart"},
		{"kiro-work", "cli: kiro", "field 'harnesses.kiro-work.cli': Dagu cannot keep a second login of kiro apart"},
		{"work", "cli: claude", "field 'harnesses.work': an entry with cli: claude has the name claude, or one that starts with claude-"},
		{"codex-work", "cli: claude", "field 'harnesses.codex-work': an entry with cli: claude has the name claude"},
		{"claude-../up", "cli: claude", "field 'harnesses.claude-../up': an entry with cli: claude has the name claude"},
	} {
		t.Run(tc.name+" "+tc.entry, func(t *testing.T) {
			t.Parallel()
			_, err := loadWithBase(t, "", "harnesses:\n  "+tc.name+": {"+tc.entry+"}\nsteps:\n  - run: echo\n")
			require.ErrorContains(t, err, tc.want)
		})
	}

	_, err := loadWithBase(t, "", "harnesses:\n  grok: {cli: grok, model: grok-code}\nsteps:\n  - run: echo\n")
	require.NoError(t, err, "the name of the CLI keeps its login")
}

// From a block harness that names another agent, a harness.run step takes
// every key for a built-in or a custom provider, and only the fallback for a
// registered agent.
func TestHarnessDefaultsOfRegisteredAgent(t *testing.T) {
	t.Parallel()

	block := func(provider string) string {
		return "harness:\n  provider: " + provider + "\n  connection: main\n  model: m\n  args: [--verbose]\n  fallback: [{ provider: codex }]\n"
	}
	config := func(t *testing.T, base, dagBlock, with string) map[string]any {
		t.Helper()
		dag, err := loadWithBase(t, base+"harnesses:\n  claude-work: { cli: claude, config_dir: ~/.claude-work }\n", dagBlock+"steps:\n  - action: harness.run\n    with: { prompt: hello"+with+" }\n")
		require.NoError(t, err)
		return dag.Steps[0].ExecutorConfig.Config
	}
	fallback := []map[string]any{{"provider": "codex"}}
	whole := func(provider string) map[string]any {
		return map[string]any{"provider": provider, "connection": "main", "model": "m", "args": []any{"--verbose"}, "fallback": fallback}
	}

	assert.Equal(t, whole("claude"), config(t, block("codex"), "", ", provider: claude"))
	assert.Equal(t, whole("claude-work"), config(t, block("claude-work"), "", ""))
	assert.Equal(t, whole("claude-work"), config(t, block("claude-work"), "", ", provider: claude-work"))
	assert.Equal(t, map[string]any{"provider": "claude-work", "effort": "high", "fallback": fallback},
		config(t, block("claude"), "", ", provider: claude-work, effort: high"))

	// The block of a DAG merges over that of its base config.
	assert.Equal(t, map[string]any{"provider": "claude-work", "model": "opus", "fallback": fallback},
		config(t, block("claude"), "harness: { provider: claude-work, model: opus }\n", ""))
	assert.Equal(t, whole("claude"), config(t, block("codex"), "harness: { provider: claude }\n", ""))
}

// An agent.run step without provider runs the default agent, with what the
// block harness gives it except its args, and a step with a provider takes
// nothing from the block. The values of the entry of a registered agent
// apply when the step runs.
func TestAgentRunDefaultAgent(t *testing.T) {
	t.Parallel()

	dag, err := loadWithBase(t, agentsBase, `
steps:
  - id: default
    action: agent.run
    with: { prompt: hello, effort: high }
  - id: no_fallback
    action: agent.run
    with: { prompt: hello, model: haiku, fallback: [] }
  - id: own
    action: agent.run
    with: { prompt: hello, provider: claude }
`)
	require.NoError(t, err)
	assert.Equal(t, map[string]any{
		"provider": "claude-work", "model": "opus", "effort": "high", "fallback": []any{map[string]any{"provider": "claude-api"}},
	}, dag.Steps[0].ExecutorConfig.Config)
	assert.Empty(t, dag.Steps[0].AgentRun.Args)
	assert.Equal(t, map[string]any{"provider": "claude-work", "model": "haiku"}, dag.Steps[1].ExecutorConfig.Config)
	assert.Equal(t, map[string]any{"provider": "claude"}, dag.Steps[2].ExecutorConfig.Config)
	// The run gets the connection of the agent that an attempt names.
	require.Len(t, dag.Connections, 1)
	assert.Equal(t, "anthropic-main", dag.Connections[0].Name)
}

// A key of the block harness that an agent.run step cannot use is an error
// that names the block and the way out. Nothing in the block matters to a
// step that names its provider.
func TestAgentRunDefaultAgentErrors(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct{ name, block, want, way string }{
		{"reference", "{ provider: '${AGENT}' }", "field 'harness.provider': provider must be a literal name", "(a step without provider takes provider from the block harness; set provider on the step)"},
		{"model of a text agent", "{ provider: cursor, model: gpt-5 }", `field 'harness.model': the provider "cursor" lacks a model adapter, which model needs`, "set model or provider on the step)"},
		{"option of a fallback", "{ provider: claude, fallback: [{ provider: claude, permission-mode: plan }] }", `harness.fallback[0].permission-mode: unknown field "permission-mode".`, "set fallback or provider on the step)"},
		{"arguments of a fallback", "{ provider: claude, fallback: [{ provider: claude, args: [--verbose] }] }", "field 'harness.fallback[0].args': an agent.run step takes args only from its own with", "set fallback or provider on the step)"},
		{"text agent after a driven one", "{ provider: claude, fallback: [{ provider: cursor }] }", "field 'harness.fallback[0].provider': a step with a driven provider takes only driven providers in fallback", "set fallback or provider on the step)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := loadWithBase(t, "harness: "+tc.block+"\n", "steps:\n  - action: agent.run\n    with: { prompt: hello }\n")
			require.ErrorContains(t, err, tc.want)
			require.ErrorContains(t, err, tc.way)
			_, err = loadWithBase(t, "harness: "+tc.block+"\n", "steps:\n  - action: agent.run\n    with: { prompt: hello, provider: claude }\n")
			require.NoError(t, err)
		})
	}
}

// llm.connection of the DAG is no login of a registered agent, which runs on
// its own or needs a connection that its step or its entry names.
func TestRegisteredAgentConnection(t *testing.T) {
	t.Parallel()

	load := func(t *testing.T, step string) (*ir.DAG, error) {
		t.Helper()
		return loadWithBase(t, agentsBase, "llm: { connection: shared, model: opus }\nsteps:\n  - id: s\n    action: agent.run\n    with: { prompt: hello, "+step+" }\n")
	}
	names := func(dag *ir.DAG) []string {
		var names []string
		for _, ref := range dag.Connections {
			names = append(names, ref.Name)
		}
		return names
	}

	dag, err := load(t, "provider: claude-work")
	require.NoError(t, err)
	assert.Empty(t, names(dag))
	dag, err = load(t, "provider: claude-api, connection: other")
	require.NoError(t, err, "the model of the entry")
	assert.Equal(t, []string{"other"}, names(dag))

	_, err = load(t, "provider: copilot-personal")
	require.ErrorContains(t, err, "connection_required: an agent.run step cannot run copilot-personal on its own sign-in or its agent key; set connection on the step or in the entry of harnesses")
	_, err = load(t, "provider: claude-work, connection: other, max_tool_iterations: 3")
	require.NoError(t, err)
	_, err = loadWithBase(t, "harnesses:\n  claude-api: { cli: claude, connection: main }\n",
		"steps:\n  - id: s\n    action: agent.run\n    with: { prompt: hello, provider: claude-api }\n")
	require.ErrorContains(t, err, `with.model`)
}

// A container has one login for a CLI, which Dagu does not control, so only an
// agent with the name of its CLI runs there.
func TestRegisteredAgentContainer(t *testing.T) {
	t.Parallel()

	const agents = "harnesses:\n  claude: { cli: claude, model: opus }\n  claude-work: { cli: claude, config_dir: /srv/work }\n"
	step := func(with string) string {
		return "steps:\n  - action: harness.run\n    with: { prompt: hello, " + with + " }\n"
	}
	const container = "container: { image: claude }\n"

	_, err := loadWithBase(t, agents, container+step("provider: claude-work"))
	require.ErrorContains(t, err, "with.provider': claude-work cannot run in a container")
	_, err = loadWithBase(t, agents, step("provider: claude, fallback: [{ provider: claude-work }]")+"    "+container)
	require.ErrorContains(t, err, "with.fallback[0].provider': claude-work cannot run in a container")
	_, err = loadWithBase(t, agents, container+step("provider: claude"))
	require.NoError(t, err)
}
