// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

package harness

import (
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/dagucloud/dagu/v3/internal/ir"
	"github.com/dagucloud/dagu/v3/internal/runtime"
	"github.com/dagucloud/dagu/v3/internal/runtime/executor"
	"github.com/dagucloud/dagu/v3/internal/runtime/sandboxstep"
	"github.com/dagucloud/dagu/v3/internal/sandbox/client"
)

// testAgents are the registered agents of a run that setUpStep prepares.
var testAgents = ir.HarnessDefinitions{
	"claude-work":  {Agent: &ir.RegisteredAgent{CLI: "claude", ConfigDir: "/srv/claude-work", Model: "opus"}},
	"claude-home":  {Agent: &ir.RegisteredAgent{CLI: "claude", ConfigDir: "/srv/claude-home"}},
	"claude-api":   {Agent: &ir.RegisteredAgent{CLI: "claude", Connection: "anthropic-main", Model: "claude-sonnet-4-6"}},
	"claude-other": {Agent: &ir.RegisteredAgent{CLI: "claude", Connection: "other", Model: "claude-sonnet-4-6"}},
	"claude-empty": {Agent: &ir.RegisteredAgent{CLI: "claude"}},
	"codex-work":   {Agent: &ir.RegisteredAgent{CLI: "codex", ConfigDir: "/srv/codex-work", Model: "gpt-5"}},
	"grok-work":    {Agent: &ir.RegisteredAgent{CLI: "grok", ConfigDir: "/srv/grok-work"}},
	"amp-work":     {Agent: &ir.RegisteredAgent{CLI: "amp"}},
	"amp-personal": {Agent: &ir.RegisteredAgent{CLI: "amp"}},
	"copilot-work": {Agent: &ir.RegisteredAgent{CLI: "copilot"}},
}

// noStepLogin clears the credentials that setUpStep gives the step.
var noStepLogin = runtime.WithEnvVars("ANTHROPIC_API_KEY=", "ANTHROPIC_AUTH_TOKEN=", "CLAUDE_CODE_USE_BEDROCK=", "CLAUDE_CODE_OAUTH_TOKEN=", "CLAUDE_CONFIG_DIR=", "CODEX_HOME=")

// agentConfig returns the attempt of the registered agent name with entry.
func agentConfig(t *testing.T, name string, entry ir.RegisteredAgent) providerConfig {
	t.Helper()
	cfg, err := resolveProvider(map[string]any{"provider": name}, ir.HarnessDefinitions{name: {Agent: &entry}})
	require.NoError(t, err)
	return cfg
}

// On the host, a registered agent runs on the first login of Spec 067 "Which
// login an attempt uses" that it has. A login that the host gives the CLI counts
// for the name of the CLI alone, and no other agent gets its variables.
func TestHostLogin(t *testing.T) {
	t.Parallel()
	home, err := os.UserHomeDir()
	require.NoError(t, err)
	host := []string{"PATH=/bin", "ANTHROPIC_API_KEY=host", "CLAUDE_CONFIG_DIR=/host", "CODEX_HOME=/host", "COPILOT_GITHUB_TOKEN=host", "COPILOT_PROVIDER_BASE_URL=host", "GEMINI_API_KEY=host",
		"XAI_API_KEY=host", "GROK_AUTH=host", "GROK_AUTH_PATH=/host",
		"ANTHROPIC_FOUNDRY_API_KEY=host", "OPENAI_FEDERATION_RULE_ID=host", "OPENAI_IDENTITY_TOKEN_FILE=host", "COPILOT_PROVIDER_API_KEY=host", "COPILOT_PROVIDER_BEARER_TOKEN=host"}
	const noCopilotLogin = "copilot-personal has no login of its own: set connection in its entry of harnesses, " +
		"or set its key with \"dagu agent set-key copilot-personal\", or give the step its API key in COPILOT_GITHUB_TOKEN"
	for name, tc := range map[string]struct {
		agent string
		entry ir.RegisteredAgent
		// step holds the variables that the step sets.
		step []string
		// key is the key that Dagu keeps for the agent, which a step without a
		// login of its own gets.
		key string
		// want holds the login that the CLI gets, all variables that carry one.
		want map[string]string
		err  string
	}{
		"key of the step": {
			agent: "claude-work", entry: ir.RegisteredAgent{CLI: "claude", ConfigDir: "/srv/work"}, step: []string{"ANTHROPIC_API_KEY=own"},
			want: map[string]string{"ANTHROPIC_API_KEY": "own", "CLAUDE_CONFIG_DIR": "/srv/work"},
		},
		"only the key of the step": {
			agent: "claude-work", entry: ir.RegisteredAgent{CLI: "claude"}, step: []string{"ANTHROPIC_API_KEY=own"},
			want: map[string]string{"ANTHROPIC_API_KEY": "own"},
		},
		"folder of the step": {
			agent: "claude-work", entry: ir.RegisteredAgent{CLI: "claude", ConfigDir: "/srv/work"}, step: []string{"CLAUDE_CONFIG_DIR=/step"},
			want: map[string]string{"CLAUDE_CONFIG_DIR": "/step"},
		},
		"empty variable of the step": {
			agent: "claude-work", entry: ir.RegisteredAgent{CLI: "claude", ConfigDir: "/srv/work"}, step: []string{"ANTHROPIC_API_KEY="},
			want: map[string]string{"CLAUDE_CONFIG_DIR": "/srv/work"},
		},
		"config_dir": {
			agent: "codex-work", entry: ir.RegisteredAgent{CLI: "codex", ConfigDir: "/srv/work"},
			want: map[string]string{"CODEX_HOME": "/srv/work"},
		},
		"config_dir in the home directory": {
			agent: "claude-work", entry: ir.RegisteredAgent{CLI: "claude", ConfigDir: "~/.claude-work"},
			want: map[string]string{"CLAUDE_CONFIG_DIR": filepath.Join(home, ".claude-work")},
		},
		"relative config_dir": {
			agent: "claude-work", entry: ir.RegisteredAgent{CLI: "claude", ConfigDir: "logins/work"},
			want: map[string]string{"CLAUDE_CONFIG_DIR": "logins/work"},
		},
		"config_dir of the name of the CLI": {
			agent: "claude", entry: ir.RegisteredAgent{CLI: "claude", ConfigDir: "/srv/work"},
			want: map[string]string{"CLAUDE_CONFIG_DIR": "/srv/work"},
		},
		"folder of the step for the name of the CLI": {
			agent: "claude", entry: ir.RegisteredAgent{CLI: "claude", ConfigDir: "/srv/work"}, step: []string{"CLAUDE_CONFIG_DIR=/step"},
			want: map[string]string{"CLAUDE_CONFIG_DIR": "/step"},
		},
		"login of the CLI": {
			agent: "claude", entry: ir.RegisteredAgent{CLI: "claude", Model: "sonnet"},
			want: map[string]string{"ANTHROPIC_API_KEY": "host", "CLAUDE_CONFIG_DIR": "/host", "ANTHROPIC_FOUNDRY_API_KEY": "host"},
		},
		"no login": {
			agent: "claude-work", entry: ir.RegisteredAgent{CLI: "claude"},
			err: "claude-work has no login of its own: set config_dir or connection in its entry of harnesses, or give the step its API key in ANTHROPIC_API_KEY",
		},
		"only a key": {
			agent: "amp-work", entry: ir.RegisteredAgent{CLI: "amp"},
			err: "amp-work has no login of its own: set its key with \"dagu agent set-key amp-work\", or give the step its API key in AMP_API_KEY",
		},
		"provider of the host": {
			agent: "copilot-personal", entry: ir.RegisteredAgent{CLI: "copilot"}, step: []string{"COPILOT_GITHUB_TOKEN=own"},
			want: map[string]string{"COPILOT_GITHUB_TOKEN": "own"},
		},
		"provider of the step without its key": {
			agent: "copilot-personal", entry: ir.RegisteredAgent{CLI: "copilot"}, step: []string{"COPILOT_PROVIDER_BASE_URL=own"},
			want: map[string]string{"COPILOT_PROVIDER_BASE_URL": "own"},
		},
		"provider of the step with its key": {
			agent: "claude-work", entry: ir.RegisteredAgent{CLI: "claude"}, step: []string{"CLAUDE_CODE_USE_FOUNDRY=1", "ANTHROPIC_FOUNDRY_API_KEY=own"},
			want: map[string]string{"CLAUDE_CODE_USE_FOUNDRY": "1", "ANTHROPIC_FOUNDRY_API_KEY": "own"},
		},
		"only the key of a provider": {
			agent: "copilot-personal", entry: ir.RegisteredAgent{CLI: "copilot"}, step: []string{"COPILOT_PROVIDER_API_KEY=own"},
			err: noCopilotLogin,
		},
		"kept key": {
			agent: "amp-work", entry: ir.RegisteredAgent{CLI: "amp"}, key: "kept",
			want: map[string]string{"AMP_API_KEY": "kept"},
		},
		"token of the tools": {
			agent: "copilot-personal", entry: ir.RegisteredAgent{CLI: "copilot"}, step: []string{"GH_TOKEN=own"},
			err: noCopilotLogin,
		},
		"key of the host": {
			agent: "copilot-personal", entry: ir.RegisteredAgent{CLI: "copilot"},
			err: noCopilotLogin,
		},
		"key after the login of the CLI": {
			agent: "gemini-work", entry: ir.RegisteredAgent{CLI: "gemini"}, step: []string{"GEMINI_API_KEY=own"},
			err: "gemini-work has no login of its own: set connection in its entry of harnesses",
		},
		"config_dir of a CLI that takes a key after its login": {
			agent: "grok-work", entry: ir.RegisteredAgent{CLI: "grok", ConfigDir: "/srv/work"},
			want: map[string]string{"GROK_HOME": "/srv/work"},
		},
		"another credential after the login of the CLI": {
			agent: "grok-work", entry: ir.RegisteredAgent{CLI: "grok"}, step: []string{"GROK_AUTH=own"},
			err: "grok-work has no login of its own: set config_dir or connection in its entry of harnesses",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := newHarnessTestContext(t, nil, ir.Step{Name: "review"}, tc.step...)
			cfg := agentConfig(t, tc.agent, tc.entry)
			vars := cfg.provider().HostVars()

			at := &cliAttempt{cfg: cfg, stepEnv: stepEnv(ctx), key: tc.key, stepLog: io.Discard}
			env, err := at.hostLogin(setEnvAll(host, runtime.GetEnv(ctx).UserEnvsMap()), vars)
			if tc.err != "" {
				require.EqualError(t, err, tc.err)
				return
			}
			require.NoError(t, err)
			assert.Contains(t, env, "PATH=/bin")
			got := map[string]string{}
			for _, name := range slices.Concat(vars, cfg.cli.LoginVars()) {
				if value, _ := lookupEnv(env, name); value != "" {
					got[name] = value
				}
			}
			assert.Equal(t, tc.want, got)
		})
	}
}

// setEnvAll returns env with the variables of vars. It leaves env, which tests
// share, as it is.
func setEnvAll(env []string, vars map[string]string) []string {
	env = slices.Clone(env)
	for name, value := range vars {
		env = setEnv(env, name, value)
	}
	return env
}

// In a sandbox, a registered agent runs on a credential of the step, on its key,
// or on the sign-in under its name, without the variables of the image, and otherwise
// fails with the command that makes the sign-in. config_dir is a folder of the
// host. The name of the CLI keeps what the sandbox has.
func TestSandboxLogin(t *testing.T) {
	t.Parallel()
	e := &harnessExecutor{sandbox: &sandboxstep.Sandbox{}}
	given := sandboxstep.SignIn{Shares: []client.Share{{Path: "/sign-ins/claude-work"}}}
	image := []string{"HOME=/root", "ANTHROPIC_API_KEY=image", "AMP_API_KEY=image"}
	work := ir.RegisteredAgent{CLI: "claude", ConfigDir: "/srv/work"}
	login := func(cfg providerConfig, signIn sandboxstep.SignIn, step ...string) ([]string, error) {
		ctx := newHarnessTestContext(t, nil, ir.Step{Name: "review"}, step...)
		at := &cliAttempt{cfg: cfg, stepEnv: stepEnv(ctx), stepLog: io.Discard}
		return e.sandboxLogin(at, setEnvAll(image, runtime.GetEnv(ctx).UserEnvsMap()), signIn)
	}

	_, err := login(agentConfig(t, "claude-work", work), sandboxstep.SignIn{})
	require.ErrorContains(t, err, `claude-work has no sign-in and no key: sign it in with "dagu sandbox sign-in`)
	_, err = login(agentConfig(t, "copilot-work", ir.RegisteredAgent{CLI: "copilot"}), sandboxstep.SignIn{})
	require.EqualError(t, err, "copilot-work has no login of its own: set connection in its entry of harnesses, or set its key with \"dagu agent set-key copilot-work\", or give the step its API key in COPILOT_GITHUB_TOKEN")
	keyed := &cliAttempt{cfg: agentConfig(t, "amp-work", ir.RegisteredAgent{CLI: "amp"}), key: "kept"}
	env, err := e.sandboxLogin(keyed, image, sandboxstep.SignIn{})
	require.NoError(t, err)
	assert.Equal(t, []string{"HOME=/root", "ANTHROPIC_API_KEY=image", "AMP_API_KEY=kept"}, env)
	env, err = login(agentConfig(t, "claude-work", work), given)
	require.NoError(t, err)
	assert.Contains(t, env, "HOME=/root")
	assert.NotContains(t, env, "ANTHROPIC_API_KEY=image")
	env, err = login(agentConfig(t, "claude-work", work), sandboxstep.SignIn{}, "ANTHROPIC_API_KEY=own")
	require.NoError(t, err)
	assert.Contains(t, env, "ANTHROPIC_API_KEY=own")
	env, err = login(agentConfig(t, "claude", ir.RegisteredAgent{CLI: "claude"}), sandboxstep.SignIn{})
	require.NoError(t, err)
	assert.Contains(t, env, "ANTHROPIC_API_KEY=image")
}

// Dagu cannot take the login of the image away from a CLI in a container, so
// an agent with a name of its own does not run there.
func TestContainerAgent(t *testing.T) {
	t.Parallel()
	run, err := setUpStep(t, "claude", ir.Step{
		Name:           "review",
		Commands:       []ir.CommandEntry{{Command: "Review."}},
		Container:      &ir.Container{Image: "claude", Env: []string{"ANTHROPIC_API_KEY=own"}},
		ExecutorConfig: ir.ExecutorConfig{Type: "harness", Config: map[string]any{"provider": "claude-work"}},
	}, nil)
	require.NoError(t, err)
	require.EqualError(t, run.exec.Run(run.ctx), "harness: claude-work cannot run in a container, because Dagu does not control the login there; use provider: claude, which runs on the login that the container has")
}

// A registered agent that a reference selected takes nothing but the fallback
// of a block harness for another agent, and the values of its entry where the
// attempt sets none. Every other provider keeps what it inherited.
func TestAgentOptions(t *testing.T) {
	t.Parallel()
	defs := ir.HarnessDefinitions{
		"claude-work": {Agent: &ir.RegisteredAgent{CLI: "claude", ConfigDir: "/srv/work", Model: "opus", Effort: "high"}},
		"claude-api":  {Agent: &ir.RegisteredAgent{CLI: "claude", Connection: "anthropic-main", Model: "sonnet"}},
	}
	fallback := []any{map[string]any{"provider": "claude-api", "model": "haiku"}}
	options := func(provider, from string, inherited ...string) map[string]any {
		return agentOptions(ir.ExecutorConfig{
			Config: map[string]any{"provider": provider, "effort": "low", "connection": "block", "args": []any{"--verbose"}, "fallback": fallback},
			Metadata: map[string]any{
				ir.HarnessInheritedOptionsKey: inherited, ir.HarnessInheritedFromKey: from,
			},
		}, defs)
	}
	resolved := []map[string]any{{"provider": "claude-api", "connection": "anthropic-main", "model": "haiku"}}

	assert.Equal(t, map[string]any{"provider": "claude-work", "model": "opus", "effort": "low", "fallback": resolved},
		options("claude-work", "claude", "args", "connection"))
	assert.Equal(t, map[string]any{"provider": "claude-work", "model": "opus", "effort": "low", "connection": "block", "args": []any{"--verbose"}, "fallback": resolved},
		options("claude-work", "claude-work", "args", "connection"))
	assert.Equal(t, map[string]any{"provider": "claude-work", "model": "opus", "effort": "low", "connection": "block", "args": []any{"--verbose"}, "fallback": resolved},
		options("claude-work", "${AGENT}", "args", "connection", "provider"), "the block names the agent")
	assert.Equal(t, map[string]any{"provider": "codex", "effort": "low", "connection": "block", "args": []any{"--verbose"}, "fallback": resolved},
		options("codex", "claude", "args", "connection"))
}

// An attempt of a harness.run step with an agent runs the CLI on the login of
// that agent, and with its model unless it sets one. Without a login, the
// attempt fails, the log of the step tells why, and fallback runs the next
// agent, never the CLI on the login that it has.
func TestRegisteredAgentRun(t *testing.T) {
	t.Parallel()
	run := func(t *testing.T, config map[string]any) (*cliRun, map[string]string) {
		t.Helper()
		run, err := setUpCLI(t, "claude", config, nil, noStepLogin)
		require.NoError(t, err)
		env, done := run.start(t, run.ctx)
		run.exit(t, "0")
		require.NoError(t, <-done)
		return run, env
	}

	work, env := run(t, map[string]any{"provider": "claude-work"})
	assert.Equal(t, "/srv/claude-work", env["CLAUDE_CONFIG_DIR"])
	assert.Contains(t, work.file(t, "args"), "--model\nopus\n")
	home, env := run(t, map[string]any{"provider": "claude-home", "model": "haiku"})
	assert.Equal(t, "/srv/claude-home", env["CLAUDE_CONFIG_DIR"])
	assert.Contains(t, home.file(t, "args"), "--model\nhaiku\n")
	_, env = run(t, map[string]any{"provider": "claude-api"})
	assert.NotEmpty(t, env["ANTHROPIC_BASE_URL"], "the relay of the connection")
	fallback, env := run(t, map[string]any{"provider": "claude-empty", "fallback": []any{map[string]any{"provider": "claude-work"}}})
	assert.Equal(t, "/srv/claude-work", env["CLAUDE_CONFIG_DIR"])
	assert.Contains(t, fallback.stderr.String(), "claude-empty has no login of its own: set config_dir or connection in its entry of harnesses, "+
		"or give the step its API key in ANTHROPIC_API_KEY\nharness: attempt 1/2 with claude-empty failed; trying fallback 2/2 with claude-work\n")

	alone, err := setUpCLI(t, "claude", map[string]any{"provider": "claude-empty"}, nil, noStepLogin)
	require.NoError(t, err)
	alone.exit(t, "0") // Ends a CLI that starts anyway.
	require.ErrorContains(t, alone.exec.Run(alone.ctx), "claude-empty has no login of its own: set config_dir or connection")
	assert.NoFileExists(t, filepath.Join(alone.out, "args"), "the CLI did not start")

	_, err = setUpCLI(t, "claude", map[string]any{"provider": "claude-other"}, nil, noStepLogin)
	require.EqualError(t, err, `step "review": the agent "claude-other" runs on the connection "other", so the step has to name the agent itself, not by a reference`)
}

// An agent.run step with an agent runs the CLI with none of its settings, on
// the login in config_dir. One without a login there is auth_required, and the
// log of the step tells why once.
func TestAgentRunRegisteredAgent(t *testing.T) {
	t.Parallel()
	run, err := setUpStep(t, "claude", agentRunStepOf("claude-work", ir.AgentRun{Prompt: "Review."}), nil, noStepLogin)
	require.NoError(t, err)
	env, done := run.start(t, run.ctx)
	assert.Equal(t, "/srv/claude-work", env["CLAUDE_SECURESTORAGE_CONFIG_DIR"])
	assert.NotEqual(t, "/srv/claude-work", env["CLAUDE_CONFIG_DIR"])
	assert.Contains(t, run.file(t, "args"), "--model\nopus\n")
	run.finish(t, `{"type":"result","subtype":"success","is_error":true,"result":"Not logged in · Please run /login"}`, "1")
	require.ErrorContains(t, <-done, "run `claude auth login` with CLAUDE_CONFIG_DIR=/srv/claude-work as the user that runs Dagu")

	for name, tc := range map[string]struct{ cli, want string }{
		"codex-work":   {cli: "codex", want: "run `codex login` with CODEX_HOME=/srv/codex-work as the user that runs Dagu"},
		"grok-work":    {cli: "grok", want: "run `grok login` with GROK_HOME=/srv/grok-work as the user that runs Dagu"},
		"claude-empty": {cli: "claude", want: "claude-empty has no login of its own: set config_dir or connection in its entry of harnesses"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			run, err := setUpStep(t, tc.cli, agentRunStepOf(name, ir.AgentRun{Prompt: "Review."}), nil, noStepLogin)
			require.NoError(t, err)
			run.exit(t, "0") // Ends a CLI that starts anyway.
			err = run.exec.Run(run.ctx)
			agentErr, ok := executor.AsAgentError(err)
			require.True(t, ok, "%v", err)
			assert.Equal(t, ir.AgentKindAuthRequired, agentErr.Kind)
			assert.ErrorContains(t, err, tc.want)
			assert.Equal(t, 1, strings.Count(run.stderr.String(), tc.want), run.stderr.String())
			assert.NoFileExists(t, filepath.Join(run.out, "args"), "the CLI did not start")
		})
	}
}
