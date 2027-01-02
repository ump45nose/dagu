// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

package harness

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/dagucloud/dagu/v3/internal/agentcli"
	"github.com/dagucloud/dagu/v3/internal/cmn/config"
	cmnvalue "github.com/dagucloud/dagu/v3/internal/cmn/value"
	"github.com/dagucloud/dagu/v3/internal/ir"
	"github.com/dagucloud/dagu/v3/internal/runtime"
)

// keyCLIs are CLIs that take the key of an agent. Each writes its arguments to
// $OUT/args and its environment to $OUT/env, and prints the variable of its
// key. copilot refuses refusedKey.
var keyCLIs = map[string]string{
	"amp": "#!/bin/sh\nprintf '%s\\n' \"$@\" > \"$OUT/args\"\nenv > \"$OUT/env\"\necho \"key: $AMP_API_KEY\"\n",
	"copilot": "#!/bin/sh\nprintf '%s\\n' \"$@\" > \"$OUT/args\"\nenv > \"$OUT/env\"\n" +
		"[ \"$COPILOT_GITHUB_TOKEN\" = " + refusedKey + " ] && echo 'Error: No authentication information found.' >&2 && exit 1\necho \"key: $COPILOT_GITHUB_TOKEN\"\n",
}

const (
	keptKey    = "kept-agent-key"
	refusedKey = "refused-agent-key"
)

// keptKeys keeps the key of each agent for its CLI, and fails for an agent
// without one when err is set.
type keptKeys struct {
	keys map[string]string
	err  error
}

func (k keptKeys) AgentKey(_ context.Context, agent, cli string) (string, error) {
	if key, ok := k.keys[agent]; ok {
		if own, _ := agentcli.OfAgent(agent); own == nil || own.Name != cli {
			return "", fmt.Errorf("the key of %s is not for %s", agent, cli)
		}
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

// runKeyCLI runs step, whose provider is an agent of a CLI of keyCLIs, in a run that
// derives from base and keeps keys, and returns the environment of the CLI.
func runKeyCLI(t *testing.T, base context.Context, step ir.Step, keys runtime.AgentKeys) (*cliRun, []string) {
	t.Helper()
	provider, _ := step.ExecutorConfig.Config["provider"].(string)
	cli, _ := agentcli.OfAgent(provider)
	run, err := setUpStepIn(t, base, cli.Name, step, nil, runtime.WithAgentKeys(keys))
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

// Each agent of one CLI gets its own key alone. Without one, an agent with a
// name of its own fails, and its CLI runs on no key of another.
func TestAgentKeyOfRegisteredAgent(t *testing.T) {
	t.Parallel()
	process := processEnv("AMP_API_KEY=of-the-process")
	keys := keptKeys{keys: map[string]string{"amp": "key-of-the-cli", "amp-work": "key-of-work", "amp-personal": "key-of-personal"}}
	for agent, key := range keys.keys {
		for name, step := range map[string]ir.Step{
			"harness.run": keyStep(agent),
			"agent.run":   agentRunStepOf(agent, ir.AgentRun{Prompt: "Review."}),
		} {
			run, env := runKeyCLI(t, process, step, keys)
			assert.Contains(t, env, "AMP_API_KEY="+key, "%s of %s", name, agent)
			assert.Equal(t, []string{key}, run.masked, "%s of %s", name, agent)
		}
	}

	delete(keys.keys, "amp-work")
	run, err := setUpStepIn(t, process, "amp", keyStep("amp-work"), nil, runtime.WithAgentKeys(keys))
	require.NoError(t, err)
	require.ErrorContains(t, run.exec.Run(run.ctx), `amp-work has no login of its own: set its key with "dagu agent set-key amp-work"`)
	assert.NoFileExists(t, filepath.Join(run.out, "env"), "the CLI did not start")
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

// copilot goes on with its stored login when GitHub refuses its key, unless two
// options keep it from that. It gets them when Dagu chose its login: for a kept
// key, and for an agent with a name of its own. The tokens of a step for its
// tools are no login.
func TestAgentKeyArgs(t *testing.T) {
	t.Parallel()
	only := "--auth-token-env\nCOPILOT_GITHUB_TOKEN\n--no-auto-login\n"
	kept := keptKeys{keys: map[string]string{"copilot": keptKey, "copilot-work": keptKey}}
	for name, tc := range map[string]struct {
		agent, step string
		keys        keptKeys
		args, token string
	}{
		"kept key":                    {agent: "copilot", step: "GH_TOKEN=tools", keys: kept, args: only, token: keptKey},
		"kept key of an agent":        {agent: "copilot-work", step: "GITHUB_TOKEN=tools", keys: kept, args: only, token: keptKey},
		"agent on a key of the step":  {agent: "copilot-work", step: "COPILOT_GITHUB_TOKEN=own", args: only, token: "own"},
		"agent on another provider":   {agent: "copilot-work", step: "COPILOT_PROVIDER_BASE_URL=https://other.example", args: only},
		"CLI on a key of the step":    {agent: "copilot", step: "COPILOT_GITHUB_TOKEN=own", token: "own"},
		"CLI on a token of the tools": {agent: "copilot", step: "GH_TOKEN=tools"},
	} {
		run, err := setUpStep(t, "copilot", keyStep(tc.agent), nil, runtime.WithAgentKeys(tc.keys), runtime.WithEnvVars(tc.step))
		require.NoError(t, err, name)
		require.NoError(t, run.exec.Run(run.ctx), name)
		assert.Equal(t, tc.args+"-p\nReview.\n", run.file(t, "args"), name)
		env := strings.Split(run.file(t, "env"), "\n")
		assert.Contains(t, env, tc.step, name)
		token, _ := lookupEnv(env, "COPILOT_GITHUB_TOKEN")
		assert.Equal(t, tc.token, token, name)
	}
}

// The advice of copilot for a refused key names other logins, which it does not
// take then, so the error names the command that replaces the key.
func TestAgentKeyRefused(t *testing.T) {
	t.Parallel()
	run, err := setUpStep(t, "copilot", keyStep("copilot-work"), nil,
		runtime.WithAgentKeys(keptKeys{keys: map[string]string{"copilot-work": refusedKey}}))
	require.NoError(t, err)
	err = run.exec.Run(run.ctx)
	require.ErrorContains(t, err, "No authentication information found.")
	assert.ErrorContains(t, err, `copilot did not accept the key that Dagu keeps for copilot-work: set it again with "dagu agent set-key copilot-work"`)
}

// A key that cannot be read fails the attempt before the CLI starts, which
// would run on another login.
func TestAgentKeyUnread(t *testing.T) {
	t.Parallel()
	run, err := setUpStep(t, "amp", keyStep("amp"), nil, runtime.WithAgentKeys(keptKeys{err: errors.New("no answer")}))
	require.NoError(t, err)
	assert.ErrorContains(t, run.exec.Run(run.ctx), "read the key of agent amp: no answer")
	assert.Equal(t, "harness: read the key of agent amp: no answer\n", run.stderr.String())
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
