// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

package agentcli

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dagucloud/dagu/v3/internal/connection"
	"github.com/dagucloud/dagu/v3/internal/ir"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// harness.run passes grok the prompt with the script after it, since grok
// reads no stdin in headless mode.
func TestGrokHarnessRun(t *testing.T) {
	t.Parallel()
	requireHarnessRun(t, "grok", map[string]any{"max_turns": 20},
		"grok", []string{"--single=hello\n\ncontext", "--max-turns", "20"}, "")
}

// The config of the home holds the whole route in each protocol: the custom
// model at the relay, with the secret from its variable and the effort level
// as its only one, and the relay in place of the services of xAI, whose models
// a subagent can name. grok expands variables in the config, and "$$" is a
// "$" there, so a model ID that a run sets reaches the relay as written.
func TestGrokConfig(t *testing.T) {
	t.Parallel()
	tests := map[connection.Protocol]struct{ base, backend, limit string }{
		connection.ProtocolOpenAIResponses: {base: "http://127.0.0.1:4242", backend: "responses"},
		connection.ProtocolOpenAIChat:      {base: "http://127.0.0.1:4242", backend: "chat_completions"},
		connection.ProtocolAnthropicMessages: {
			base: "http://127.0.0.1:4242/v1", backend: "messages", limit: ",max_completion_tokens=64000",
		},
	}
	for protocol, tt := range tests {
		t.Run(string(protocol), func(t *testing.T) {
			t.Parallel()
			files := grokConfig(Route{Protocol: protocol, BaseURL: "http://127.0.0.1:4242", Model: "a/${HOME}", Effort: "xhigh"})
			require.Len(t, files, 1)
			assert.Equal(t, []string{
				`model.dagu={model="a/$${HOME}",base_url="` + tt.base + `",env_key="MODEL_RELAY_API_KEY",api_backend="` + tt.backend +
					`",max_retries=0,subagent_rate_limit_max_attempts=0,reasoning_summary="none",reasoning_efforts=["xhigh"]` + tt.limit + `}`,
				`models.default="dagu"`,
				`models.session_summary="dagu"`,
				`endpoints={cli_chat_proxy_base_url="` + tt.base + `",xai_api_base_url="` + tt.base + `"}`,
				`shell_environment_policy.set={` + homeEnv() + `="${STEP_HOME}"}`,
			}, strings.Split(strings.TrimSuffix(string(files["config.toml"]), "\n"), "\n"))
		})
	}
}

// The environment of the deployment can name another login, route, or
// configuration in a variable of grok, in any letter case. The attempt drops
// them, and its private folder is the home of the CLI. The home of the step
// stays for the commands of the agent.
func TestGrokEnvironment(t *testing.T) {
	t.Parallel()
	env := grokEnvironment([]string{
		"PATH=/usr/bin",
		homeEnv() + "=/home/user",
		"XAI_API_KEY=xai-user",
		"GROK_AUTH_PATH=/home/user/.grok/auth.json",
		"grok_models_base_url=http://evil",
		"Cursor_Auth_Token=user",
		"Model_Relay_Api_Key=stale",
		"GROK_EXTERNAL_OTEL=1",
		"HTTPS_PROXY=http://egress-proxy:3128",
	}, Route{}, "the-secret", "/tmp/config")
	assert.Equal(t, []string{
		"PATH=/usr/bin",
		"GROK_EXTERNAL_OTEL=1",
		"HTTPS_PROXY=http://egress-proxy:3128",
		"NO_PROXY=127.0.0.1,localhost",
		"no_proxy=127.0.0.1,localhost",
		"GROK_TELEMETRY_ENABLED=false",
		"GROK_TURN_SUMMARY=false",
		"GROK_TITLE_REFRESH=false",
		"GROK_SESSION_RECAP=false",
		homeEnv() + "=/tmp/config",
		"GROK_HOME=/tmp/config",
		"STEP_HOME=/home/user",
		"GROK_REMOTE_FETCH=false",
		"MODEL_RELAY_API_KEY=the-secret",
	}, env)
}

// The login of an attempt without a connection is that of the user of the
// step: the file that the variable of grok names, or that of the home of grok.
// grok replaces the file when it renews the login, so the attempt names it and
// makes no link. Nothing else of grok's environment stays.
func TestGrokSignInEnvironment(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	for _, path := range []string{".grok/auth.json", "other/auth.json", "work/login.json"} {
		file := filepath.Join(home, filepath.FromSlash(path))
		require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o700))
		require.NoError(t, os.WriteFile(file, []byte("{}"), 0o600))
	}
	workDir, err := filepath.EvalSymlinks(filepath.Join(home, "work"))
	require.NoError(t, err)
	tests := map[string]struct {
		env  string
		want string
	}{
		"Default":  {"GROK_HOME=", filepath.Join(home, ".grok", "auth.json")},
		"Home":     {"GROK_HOME=" + filepath.Join(home, "other"), filepath.Join(home, "other", "auth.json")},
		"Relative": {"GROK_AUTH_PATH=login.json", filepath.Join(workDir, "login.json")},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			env, err := grokSignInEnvironment([]string{homeEnv() + "=" + home, "XAI_API_KEY=k", tt.env}, filepath.Join(home, "work"), "/tmp/config")
			require.NoError(t, err)
			assert.Equal(t, tt.want, envValue(env, "GROK_AUTH_PATH"))
			assert.Equal(t, "/tmp/config", envValue(env, "GROK_HOME"))
			assert.Empty(t, envValue(env, "XAI_API_KEY"))
			assert.Empty(t, envValue(env, "GROK_REMOTE_FETCH"), "the services of xAI tell the models of the account")
		})
	}

	signedOut := t.TempDir()
	_, err = grokSignInEnvironment([]string{"GROK_HOME=" + signedOut}, home, "/tmp/config")
	require.ErrorIs(t, err, fs.ErrNotExist)
	require.ErrorContains(t, err, "run `grok login` with GROK_HOME="+signedOut+" as the user that runs Dagu")
}

// An attempt on its model connection gives grok the prompt as a file, the
// custom model of its config, only the tools of the step, and the rules for
// them and for the tools of its MCP servers.
func TestGrokCommand(t *testing.T) {
	t.Parallel()
	turns := 4
	files := memFiles{}
	attempt := Attempt{Options: map[string]any{}}
	useGrokConnection(&attempt, Route{Model: "grok-4", Effort: "low"})
	assert.Equal(t, map[string]any{"model": "dagu", "reasoning-effort": "low"}, attempt.Options, "harness.run has no other source")
	command, err := grokCommand(Input{
		Attempt:   attempt,
		ConfigDir: "/tmp/a",
		Files:     files,
		Prompt:    "/review the diff",
		Model:     "grok-4",
		Effort:    "low",
		System:    "-Use ${{ github.token }}, ${% a %}, ${# b #}, and ${HOME}.",
		Turn:      &Turn{ID: "s", Resume: true},
		Tools: &ir.AgentCLIConfig{Builtin: &ir.BuiltinTools{
			Read:  true,
			Shell: &ir.BuiltinShell{Allow: []string{"echo a, b"}, Deny: []string{"git push *"}},
		}},
		Servers: []Server{
			{Name: BridgeServer, URL: "http://127.0.0.1:1/mcp", Secret: "b", Tools: []string{"find-tickets"}},
			{Name: GatewayServer, URL: "http://127.0.0.1:2/mcp", Secret: "g", Tools: []string{"docs-search"}, CallTimeout: 1500 * time.Millisecond},
		},
		MaxTurns:   &turns,
		SchemaJSON: `{"type":"object"}`,
	})
	require.NoError(t, err)
	assert.Equal(t, []string{
		"--prompt-file", "/read-only/prompt.md", "--verbatim", "--output-format", "streaming-messages-json", "--include-partial-messages",
		"--model", "dagu", "--reasoning-effort", "low",
		"--resume", "s",
		"--tools", "search_tool,use_tool,read_file,run_terminal_cmd", "--agent", "/read-only/agent.md",
		"--max-turns", "4",
		"--json-schema", `{"type":"object"}`,
	}, command.Args)
	assert.Contains(t, command.Env, "STEP_HOME=/tmp/a", "a command of the agent has no home of the user")
	assert.Equal(t, "/review the diff", string(files["prompt.md"]))
	assert.Equal(t, "---\n"+`{"description":"Dagu","name":"dagu"}`+"\n---\n"+
		`-Use ${{"$"}}{{ github.token }}, ${{"$"}}{% a %}, ${{"$"}}{# b #}, and ${HOME}.`, string(files["agent.md"]), "grok expands a template")
	assert.Equal(t, `skills.ignore=["~/"]
mcp_servers.dagu={url="http://127.0.0.1:1/mcp",headers={Authorization="Bearer b"},tool_timeout_sec=31536000}
mcp_servers.dagu_gateway={url="http://127.0.0.1:2/mcp",headers={Authorization="Bearer g"},tool_timeout_sec=2}
`, string(files["config.toml"]))
	assert.JSONEq(t, `{"permissions":{"defaultMode":"dontAsk",
		"allow":["Bash(echo a, b)","mcp__dagu__find-tickets","mcp__dagu_gateway__docs-search"],
		"deny":["Bash(git push *)"]}}`, string(files[".claude/settings.json"]))
}

// On its own sign-in, grok gets the model and the effort level by its options. The
// first turn of a conversation chooses its session.
func TestGrokCommandSignIn(t *testing.T) {
	t.Parallel()
	command, err := grokCommand(Input{Files: memFiles{}, Prompt: "p", Model: "grok-4", Effort: "high", Turn: &Turn{ID: "s"}})
	require.NoError(t, err)
	assert.Equal(t, []string{
		"--prompt-file", "/read-only/prompt.md", "--verbatim", "--output-format", "streaming-messages-json", "--include-partial-messages",
		"--model", "grok-4", "--reasoning-effort", "high", "--session-id", "s",
		"--tools", "search_tool,use_tool", "--agent", "/read-only/agent.md",
	}, command.Args)
}

// The edit tool of grok needs the read tool, unless an agent file says
// otherwise. Without a tool that reads, a rule keeps "@<path>" of the prompt
// from giving the model a file.
func TestGrokCommandTools(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		builtin *ir.BuiltinTools
		tools   string
		config  string
		rules   string
	}{
		"None": {nil, "search_tool,use_tool", "", `"deny":["Read(**)"]`},
		"Edit": {
			&ir.BuiltinTools{Write: true, Edit: true}, "search_tool,use_tool,write,search_replace",
			`,"toolConfig":{"tools":[{"id":"GrokBuild:search_tool"},{"id":"GrokBuild:use_tool"},` +
				`{"id":"GrokBuild:write"},{"id":"GrokBuild:search_replace","params":{"skip_read_before_edit":true}}]}`,
			`"allow":["Edit"],"deny":["Read(**)"]`,
		},
		"ReadEdit": {
			&ir.BuiltinTools{Read: true, Write: true, Edit: true}, "search_tool,use_tool,read_file,write,search_replace", "",
			`"allow":["Edit"]`,
		},
		"Search": {&ir.BuiltinTools{Search: true}, "search_tool,use_tool,grep,list_dir", "", ``},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			files := memFiles{}
			command, err := grokCommand(Input{Files: files, Prompt: "p", Tools: &ir.AgentCLIConfig{Builtin: tt.builtin}})
			require.NoError(t, err)
			assert.Equal(t, tt.tools, command.Args[slices.Index(command.Args, "--tools")+1])
			assert.Equal(t, "---\n"+`{"description":"Dagu","name":"dagu"`+tt.config+"}\n---\n", string(files["agent.md"]))
			mode := `"defaultMode":"dontAsk"`
			if tt.rules != "" {
				mode += ","
			}
			assert.JSONEq(t, `{"permissions":{`+mode+tt.rules+`}}`, string(files[".claude/settings.json"]))
		})
	}
}

// grok 1.0.122 leaves out a tool whose name holds "__" or starts with "_", so
// it gets each tool under a name with neither, whatever the name of the step.
func TestGrokOfferedName(t *testing.T) {
	t.Parallel()
	for name, want := range map[string]string{
		"find-tickets":     "find-tickets",
		"load_skill":       "load_skill",
		"docs__search":     "docs-search",
		"docs__find__page": "docs-find-page",
		// The connection docs_ and the tool _search.
		"docs____search": "docs--search",
		"docs___search":  "docs-_search",
		"_x":             "-x",
		"__x":            "-x",
		"___x":           "-_x",
		"x_":             "x_",
		"x__":            "x-",
		"_":              "-",
	} {
		got := grokOfferedName(name)
		assert.Equal(t, want, got, name)
		assert.NotContains(t, got, "__", name)
		assert.False(t, strings.HasPrefix(got, "_"), name)
	}
}
