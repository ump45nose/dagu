// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

package agentcli

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/dagucloud/dagu/v3/internal/connection"
	"github.com/dagucloud/dagu/v3/internal/ir"
)

func TestKimiHarnessRun(t *testing.T) {
	t.Parallel()
	requireHarnessRun(t, "kimi", map[string]any{"model": "k2"},
		"kimi", []string{"-p", "--stdin", "--model", "k2"}, "hello\n\ncontext")
}

// harness.run refuses the options of kimi that set the tools of a step with MCP
// servers, or that the CLI refuses with a prompt.
func TestKimiRefusedOptions(t *testing.T) {
	t.Parallel()
	cli, ok := Lookup("kimi")
	require.True(t, ok)
	refused := cli.MCP.Harness.Refused
	for _, option := range []string{"--yolo", "--yes", "--auto-approve", "--auto", "--plan", "--agent", "--agent-file"} {
		assert.Equal(t, []string{option}, refused.Args([]string{option}), option)
	}
	assert.Empty(t, refused.Args([]string{"--skills-dir", "--add-dir", "--output-format"}))
}

// The provider dagu of config.toml speaks the protocol that the connection
// serves for kimi, at the relay, and names the variable of the relay secret. An
// attempt without effort sets none.
func TestKimiConfig(t *testing.T) {
	t.Parallel()
	for protocol, provider := range map[connection.Protocol]string{
		connection.ProtocolAnthropicMessages:     "anthropic",
		connection.ProtocolOpenAIResponses:       "openai_responses",
		connection.ProtocolOpenAIChat:            "openai",
		connection.ProtocolGeminiGenerateContent: "google-genai",
	} {
		route := Route{Protocol: protocol, BaseURL: "http://127.0.0.1:4242", Model: `a"b`}
		want := `default_model = "dagu"
telemetry = false
cloud_instructions = false
loop_control.max_attempts_per_step = 1
providers.dagu.type = "` + provider + `"
providers.dagu.base_url = "http://127.0.0.1:4242"
providers.dagu.api_key_env = "MODEL_RELAY_API_KEY"
models.dagu.provider = "dagu"
models.dagu.model = "a\"b"
models.dagu.max_context_size = 262144
models.dagu.capabilities = ["image_in", "thinking"]
`
		assert.Equal(t, want, string(kimiConfig(route)["config.toml"]))
		route.Effort = "max"
		assert.Equal(t, want+"thinking.effort = \"max\"\n", string(kimiConfig(route)["config.toml"]))
	}
}

// The environment of the deployment can name another home, model, key or header
// of the CLI, in any letter case. The step drops them, and the config directory
// of the attempt is the home of the CLI.
func TestKimiEnvironment(t *testing.T) {
	t.Parallel()
	env := kimiEnvironment([]string{
		"PATH=/usr/bin",
		"KIMI_CODE_HOME=/home/user/.kimi-code",
		"kimi_model_name=other",
		"Anthropic_Api_Key=stale",
		"OPENAI_ORG_ID=org",
		"GOOGLE_GENAI_USE_VERTEXAI=true",
		"GEMINI_API_KEY=stale",
		"VERTEXAI_LOCATION=eu",
		"Model_Relay_Api_Key=stale",
		"KIMI_SHELL_PATH=C:\\bash.exe",
		"HTTPS_PROXY=http://egress-proxy:3128",
	}, Route{BaseURL: "http://127.0.0.1:4242"}, "the-secret", "/tmp/config")
	assert.Equal(t, []string{
		"PATH=/usr/bin",
		"KIMI_SHELL_PATH=C:\\bash.exe",
		"HTTPS_PROXY=http://egress-proxy:3128",
		"NO_PROXY=127.0.0.1,localhost",
		"no_proxy=127.0.0.1,localhost",
		"KIMI_CODE_HOME=/tmp/config",
		"MODEL_RELAY_API_KEY=the-secret",
	}, env)
}

// An attempt of agent.run has a home of its own. Its settings turn on the
// built-in tools of the step and the tools of the loopback MCP servers. With
// permission rules, the CLI runs each command that no rule denies.
func TestKimiCommand(t *testing.T) {
	t.Parallel()
	files := memFiles{}
	command, err := kimiCommand(Input{
		ConfigDir: "/config", Files: files, Prompt: "Review.", System: "Answer in ${LANG}.",
		Route: Route{Protocol: connection.ProtocolAnthropicMessages, Model: "m"},
		Tools: &ir.AgentCLIConfig{Builtin: &ir.BuiltinTools{
			Search: true, Shell: &ir.BuiltinShell{Allow: []string{"git *", "ls [a]"}, Deny: []string{"git push *"}},
		}},
		Servers: []Server{{Name: BridgeServer, URL: "http://127.0.0.1:1/mcp", Secret: "s1"}},
	})
	require.NoError(t, err)
	home := "/config/agent"
	assert.Equal(t, []string{
		"-p", "--stdin", "--output-format", "stream-json", "--skills-dir", home + "/skills", "--agent-file", home + "/dagu.md",
	}, slashed(command.Args))
	assert.Equal(t, []string{"KIMI_CODE_HOME=" + home, "HOME=/config", "USERPROFILE=/config", "KIMI_CODE_REPEAT_BREAKER=0"}, slashed(command.Env))
	assert.Equal(t, "Review.", string(command.Stdin))

	assert.Contains(t, string(files["agent/dagu.md"]), "${base_prompt}\n\n"+kimiSystemStart+"\nAnswer in $${role_additional}{LANG}.\n")
	assert.NotContains(t, string(files["agent/mcp.json"]), "s1")
	config := string(files["agent/config.toml"])
	for _, want := range []string{
		`models.dagu.model = "m"`,
		`tools.enabled = ["mcp__dagu__*", "mcp__dagu_gateway__*", "Grep", "Glob", "Bash"]`,
		`permission.rules = [{ decision = "deny", pattern = "Bash(!@(git`,
	} {
		assert.Contains(t, config, want)
	}
}

// The rules deny each command that no pattern of allow matches as it is written,
// and each that a pattern of deny matches. Checked with Kimi Code 2.11.0: with
// these patterns, it refuses ./git status, and my tool --version without the
// quotes, and every command with a second one in the text of a "*".
func TestKimiShellDenied(t *testing.T) {
	t.Parallel()
	const (
		text  = "*([\t -#%'*-:=?-_a-{}~\u0080-\uffff])"
		any   = "*([\u0001-\uffff])"
		notIn = `(?=\u002e\u002f)(?!`
		end   = "(?![\u0001-\uffff]))" + any
	)
	for name, tc := range map[string]struct {
		shell ir.BuiltinShell
		want  []string
	}{
		"Command":   {ir.BuiltinShell{Allow: []string{"git status"}}, []string{`!@(git\u0020status)`, notIn + `@(git\u0020status)` + end}},
		"Arguments": {ir.BuiltinShell{Allow: []string{"ls *"}}, []string{`!@(ls\u0020` + text + `|ls)`, notIn + `@(ls\u0020` + text + `|ls)` + end}},
		"Literal": {ir.BuiltinShell{Allow: []string{`"a b" \\é😀`}}, []string{
			`!@(\u0022a\u0020b\u0022\u0020\u005c\u005c\u00e9\ud83d\ude00)`, notIn + `@(\u0022a\u0020b\u0022\u0020\u005c\u005c\u00e9\ud83d\ude00)` + end,
		}},
		"Deny": {ir.BuiltinShell{Allow: []string{"*", "make"}, Deny: []string{"rm *", "make x"}}, []string{
			"!@(" + text + "|make)", notIn + "@(" + text + "|make)" + end, `@(rm\u0020` + any + `|rm|make\u0020x)`,
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, kimiShellDenied(&tc.shell))
		})
	}
}

// slashed returns values with slash paths.
func slashed(values []string) []string {
	out := make([]string, len(values))
	for i, value := range values {
		out[i] = strings.ReplaceAll(value, `\`, "/")
	}
	return out
}

// A later turn of a conversation continues the session, whose log has the
// definition of the agent and gets the system text of the turn. A prompt that the
// CLI would read as its command /goal does not start with it, whatever white space
// of JavaScript is there.
func TestKimiCommandPrompt(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		prompt, system string
		turn           *Turn
		want           string
	}{
		"Goal":        {prompt: " /goal fix it", want: "Task:\n /goal fix it"},
		"GoalAlone":   {prompt: "/goal", want: "Task:\n/goal"},
		"OtherSpace":  {prompt: "\ufeff\u2028/goal\u00a0fix it", want: "Task:\n\ufeff\u2028/goal\u00a0fix it"},
		"OtherWord":   {prompt: "/goals of it", want: "/goals of it"},
		"LaterTurn":   {prompt: "/goal go on", system: "Be brief.", turn: &Turn{ID: "session_x", Resume: true}, want: "Task:\n/goal go on"},
		"FirstSystem": {prompt: "Go on.", system: "Be brief.", turn: &Turn{}, want: "Go on."},
	} {
		files := memFiles{}
		command, err := kimiCommand(Input{ConfigDir: "/config", Files: files, Prompt: tc.prompt, System: tc.system, Turn: tc.turn})
		require.NoError(t, err, name)
		assert.Equal(t, tc.want, string(command.Stdin), name)
		if tc.turn != nil && tc.turn.Resume {
			assert.Equal(t, []string{"--session", tc.turn.ID}, command.Args[len(command.Args)-2:], name)
			assert.NotContains(t, files, "agent/dagu.md", name)
		} else {
			assert.Contains(t, command.Args, "--agent-file", name)
		}
	}
}

// The mcp.json of an attempt offers the tools of each server from the first
// request on, names the variable that holds its secret, and lets a call last as
// long as the step.
func TestKimiDeliver(t *testing.T) {
	t.Parallel()
	files := memFiles{}
	delivery, err := kimiDeliver([]Server{
		{Name: BridgeServer, URL: "http://127.0.0.1:1/mcp", Secret: "s1", CallTimeout: 90*time.Second + 1},
		{Name: GatewayServer, URL: "http://127.0.0.1:2/mcp", Secret: "s2"},
	}, files)
	require.NoError(t, err)
	assert.Equal(t, []string{"KIMI_MCP_STARTUP_WAIT_MS=30000", "TOOL_BRIDGE_AUTH=s1", "MCP_GATEWAY_AUTH=s2"}, delivery.Env)
	assert.JSONEq(t, `{"mcpServers":{
		"dagu":{"transport":"http","url":"http://127.0.0.1:1/mcp","bearerTokenEnvVar":"TOOL_BRIDGE_AUTH","deferred":false,"toolTimeoutMs":90001},
		"dagu_gateway":{"transport":"http","url":"http://127.0.0.1:2/mcp","bearerTokenEnvVar":"MCP_GATEWAY_AUTH","deferred":false,"toolTimeoutMs":2147483647}
	}}`, string(files["mcp.json"]))
}
