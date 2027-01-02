// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

package harness

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/dagucloud/dagu/v3/internal/cmn/config"
	cmnvalue "github.com/dagucloud/dagu/v3/internal/cmn/value"
	"github.com/dagucloud/dagu/v3/internal/ir"
	"github.com/dagucloud/dagu/v3/internal/runtime"
)

// keyCLIs are CLIs that take the key of an agent. Each writes its arguments to
// $OUT/args and its environment to $OUT/env, and prints the variable of its
// key.
var keyCLIs = map[string]string{
	"amp":     "#!/bin/sh\nprintf '%s\\n' \"$@\" > \"$OUT/args\"\nenv > \"$OUT/env\"\necho \"key: $AMP_API_KEY\"\n",
	"copilot": "#!/bin/sh\nprintf '%s\\n' \"$@\" > \"$OUT/args\"\nenv > \"$OUT/env\"\necho \"key: $COPILOT_GITHUB_TOKEN\"\n",
}

const keptKey = "kept-agent-key"

// keptKeys keeps the key of each agent that runs the CLI of its name, and
// fails for an agent without one when err is set.
type keptKeys struct {
	keys map[string]string
	err  error
}

func (k keptKeys) AgentKey(_ context.Context, agent, cli string) (string, error) {
	if key, ok := k.keys[agent]; ok && agent == cli {
		return key, nil
	}
	return "", k.err
}

// processEnv is a context of a Dagu process with the variables vars.
func processEnv(vars ...string) context.Context {
	cfg := &config.Config{}
	cfg.Core.BaseEnv = config.NewBaseEnv(vars)
	return config.WithConfig(context.Background(), cfg)
}

// runKeyCLI runs step, whose provider is a CLI of keyCLIs, in a run that
// derives from base and keeps keys, and returns the environment of the CLI.
func runKeyCLI(t *testing.T, base context.Context, step ir.Step, keys runtime.AgentKeys) (*cliRun, []string) {
	t.Helper()
	provider, _ := step.ExecutorConfig.Config["provider"].(string)
	run, err := setUpStepIn(t, base, provider, step, nil, runtime.WithAgentKeys(keys))
	require.NoError(t, err)
	require.NoError(t, run.exec.Run(run.ctx), run.stderr.String())
	return run, strings.Split(run.file(t, "env"), "\n")
}

func keyStep(provider string) ir.Step {
	return ir.Step{
		Name:           "review",
		Commands:       []ir.CommandEntry{{Command: "Review."}},
		ExecutorConfig: ir.ExecutorConfig{Type: "harness", Config: map[string]any{"provider": provider}},
	}
}

// The CLI of an agent gets the key that Dagu keeps for it in place of each
// credential of the Dagu process, in harness.run and in agent.run, and the
// step masks the key.
func TestAgentKey(t *testing.T) {
	t.Parallel()
	process := processEnv("AMP_API_KEY=of-the-process", "GH_TOKEN=of-the-process", "COPILOT_PROVIDER_BASE_URL=https://other.example")
	keys := keptKeys{keys: map[string]string{"amp": keptKey, "copilot": keptKey}}

	for name, step := range map[string]ir.Step{
		"harness.run": keyStep("amp"),
		"agent.run":   agentRunStepOf("amp", ir.AgentRun{Prompt: "Review."}),
	} {
		run, env := runKeyCLI(t, process, step, keys)
		assert.Contains(t, env, "AMP_API_KEY="+keptKey, name)
		assert.NotContains(t, env, "AMP_API_KEY=of-the-process", name)
		assert.Contains(t, run.masked, keptKey, name)
	}

	_, env := runKeyCLI(t, process, keyStep("copilot"), keys)
	assert.Contains(t, env, "COPILOT_GITHUB_TOKEN="+keptKey)
	assert.NotContains(t, env, "COPILOT_PROVIDER_BASE_URL=https://other.example", "the CLI would send its requests there")
	assert.Contains(t, env, "GH_TOKEN=of-the-process", "the tools of the CLI can use it")
}

// Without a key, the CLI runs with the variables of the Dagu process, as in a
// run that reads no keys.
func TestAgentKeyNone(t *testing.T) {
	t.Parallel()
	process := processEnv("AMP_API_KEY=of-the-process")
	for _, keys := range []runtime.AgentKeys{nil, keptKeys{}} {
		run, env := runKeyCLI(t, process, keyStep("amp"), keys)
		assert.Contains(t, env, "AMP_API_KEY=of-the-process")
		assert.Empty(t, run.masked)
	}
}

// A credential that the step gives the CLI takes the place of the key, which
// is not read. A secret of the run is none for agent.run, which withholds it.
func TestAgentKeyOfStep(t *testing.T) {
	t.Parallel()
	unread := keptKeys{err: errors.New("the key was read")}
	for _, tc := range []struct{ provider, variable string }{
		{"amp", "AMP_API_KEY"},
		{"copilot", "COPILOT_GITHUB_TOKEN"},
		{"copilot", "GH_TOKEN"},
		{"copilot", "GITHUB_TOKEN"},
		{"copilot", "COPILOT_PROVIDER_BASE_URL"},
	} {
		step := keyStep(tc.provider)
		run, err := setUpStep(t, tc.provider, step, nil, runtime.WithAgentKeys(unread), runtime.WithEnvVars(tc.variable+"=of-the-step"))
		require.NoError(t, err)
		require.NoError(t, run.exec.Run(run.ctx), tc.variable)
		assert.Contains(t, strings.Split(run.file(t, "env"), "\n"), tc.variable+"=of-the-step")
	}

	step := agentRunStepOf("amp", ir.AgentRun{Prompt: "Review."})
	run, err := setUpStep(t, "amp", step, nil,
		runtime.WithAgentKeys(keptKeys{keys: map[string]string{"amp": keptKey}}), runtime.WithSecrets([]string{"AMP_API_KEY=of-the-run"}))
	require.NoError(t, err)
	require.NoError(t, run.exec.Run(run.ctx))
	assert.Contains(t, strings.Split(run.file(t, "env"), "\n"), "AMP_API_KEY="+keptKey)
}

// A key that cannot be read fails the attempt before the CLI starts, which
// would run on another login.
func TestAgentKeyUnread(t *testing.T) {
	t.Parallel()
	run, err := setUpStep(t, "amp", keyStep("amp"), nil, runtime.WithAgentKeys(keptKeys{err: errors.New("no answer")}))
	require.NoError(t, err)
	assert.ErrorContains(t, run.exec.Run(run.ctx), "read the key of agent amp: no answer")
	_, err = os.Stat(filepath.Join(run.out, "env"))
	assert.ErrorIs(t, err, os.ErrNotExist)
}

// The logs of a step hide the key that its CLI prints.
func TestAgentKeyLog(t *testing.T) {
	t.Parallel()
	step := keyStep("amp")
	run, err := setUpStep(t, "amp", step, nil, runtime.WithAgentKeys(keptKeys{keys: map[string]string{"amp": keptKey}}))
	require.NoError(t, err)
	node := runtime.NewNode(step, runtime.NodeState{})
	require.NoError(t, node.Prepare(run.ctx, t.TempDir(), "run-1"))
	require.NoError(t, nodeRun{node: node}.Run(run.ctx))
	require.NoError(t, node.Teardown())
	log, err := os.ReadFile(node.GetStdout())
	require.NoError(t, err)
	assert.Equal(t, "key: *******\n", string(log))
}

// The prompt that asks a CLI to correct its reply is an argument of a process,
// which any user of the host can read. It holds no secret that the CLI got for
// the rejected attempt: the key of its agent, or the secret of its relay.
func TestAgentKeyCorrection(t *testing.T) {
	t.Parallel()
	t.Run("Key", func(t *testing.T) {
		t.Parallel()
		step := keyStep("amp")
		step.OutputSchema = statusSchema
		run, _ := runKeyCLI(t, context.Background(), step, keptKeys{keys: map[string]string{"amp": keptKey}})
		args := run.file(t, "args")
		assert.Contains(t, args, "## Reply\n\nkey: *******")
		assert.NotContains(t, args, keptKey)
	})
	t.Run("Relay", func(t *testing.T) {
		t.Parallel()
		step := keyStep("aider")
		step.ExecutorConfig.Config["connection"] = "anthropic-main"
		step.OutputSchema = statusSchema
		run, err := setUpStep(t, "aider", step, nil)
		require.NoError(t, err)
		_, done := run.start(t, run.ctx)
		run.maskMu.Lock()
		secret := run.masked[0]
		run.maskMu.Unlock()
		require.NoError(t, os.WriteFile(filepath.Join(run.out, "stream"), []byte("secret: "+secret), 0o600))
		run.exit(t, "0")
		require.NoError(t, <-done)
		args := run.file(t, "args")
		assert.Contains(t, args, "## Reply\n\nsecret: *******")
		assert.NotContains(t, args, secret)
	})
}

// The process of a step beside the agent gets no key, and the environment of
// the run holds none.
func TestAgentKeyScope(t *testing.T) {
	t.Parallel()
	run, _ := runKeyCLI(t, context.Background(), keyStep("amp"), keptKeys{keys: map[string]string{"amp": keptKey}})
	scope := runtime.GetEnv(run.ctx).Scope
	assert.NotContains(t, scope.ToMap(), "AMP_API_KEY")
	assert.Empty(t, scope.AllBySource(cmnvalue.EnvSourceSecret))
}
