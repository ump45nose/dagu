// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

package agentcli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/dagucloud/dagu/v3/internal/connection"
	"github.com/dagucloud/dagu/v3/internal/ir"
)

// harness.run gives agy the prompt on stdin, where it can be longer than the
// system lets an argument be, and where "--help" is no option.
func TestAntigravityHarnessRun(t *testing.T) {
	t.Parallel()
	requireHarnessRun(t, "antigravity", map[string]any{"effort": "high"}, "agy", []string{"--effort", "high"}, "hello\n\ncontext")
}

// agy cuts a long prompt and tells only the model, so the attempt fails
// instead. The limit counts the prompt with the script, as agy gets it.
func TestAntigravityPromptLimit(t *testing.T) {
	t.Parallel()
	cli, _ := Lookup("antigravity")
	longest := strings.Repeat("a", antigravityMaxPrompt)
	_, _, err := cli.Harness.Args(Attempt{}, longest, "")
	require.NoError(t, err)
	_, _, err = cli.Harness.Args(Attempt{}, longest[2:], "b")
	require.ErrorContains(t, err, "the prompt has 190001 bytes, and the CLI gives the model at most 190000")

	_, err = antigravityCommand(Input{Files: memFiles{}, Prompt: longest})
	require.NoError(t, err)
	_, err = antigravityCommand(Input{Files: memFiles{}, Prompt: longest + "é"})
	require.ErrorContains(t, err, "the prompt has 190002 bytes")
}

// The environment of the deployment can give agy another route, key, or
// folder in any letter case. The step drops them, and keeps the telemetry
// settings of the operator.
func TestAntigravityEnvironment(t *testing.T) {
	t.Parallel()
	env := antigravityEnvironment([]string{
		"PATH=/usr/bin",
		"GEMINI_API_KEY=user-key",
		"google_cloud_project=mine",
		"AGY_LLM_GATEWAY_URL=https://gateway.example",
		"Antigravity_Project_Id=mine",
		"ANTIGRAVITY_OTEL_ENABLED=true",
		"HTTPS_PROXY=http://egress-proxy:3128",
	}, Route{BaseURL: "http://127.0.0.1:4242"}, "the-secret", "/tmp/config")
	env = slices.DeleteFunc(env, func(entry string) bool { return strings.HasPrefix(entry, "ProgramData=") })
	assert.Equal(t, []string{
		"PATH=/usr/bin",
		"ANTIGRAVITY_OTEL_ENABLED=true",
		"HTTPS_PROXY=http://egress-proxy:3128",
		"NO_PROXY=127.0.0.1,localhost",
		"no_proxy=127.0.0.1,localhost",
		"AGY_CLI_DISABLE_AUTO_UPDATE=1",
		"AGY_GEMINI_DIR=/tmp/config",
		"GOOGLE_GEMINI_BASE_URL=http://127.0.0.1:4242",
		"GEMINI_API_KEY=the-secret",
		"AGY_CLI_MODEL_API_MAX_RETRIES=0",
	}, env)
}

// The sign-in of the user is a link in the folder of the attempt, and no
// variable gives the CLI another credential. Without the file, the CLI looks
// in the keychain, or says that it has no sign-in.
func TestAntigravitySignInEnvironment(t *testing.T) {
	t.Parallel()
	home, dir := t.TempDir(), t.TempDir()
	variables := []string{homeEnv() + "=" + home, "GEMINI_API_KEY=user-key", "AGY_ADC_AUTH=1"}
	env, err := antigravitySignInEnvironment(variables, t.TempDir(), dir)
	require.NoError(t, err)
	assert.Contains(t, env, homeEnv()+"="+home)
	for _, entry := range env {
		assert.NotRegexp(t, "^(GEMINI_API_KEY|AGY_ADC_AUTH)=", entry)
	}
	link := filepath.Join(dir, "antigravity-cli", "antigravity-oauth-token")
	assert.NoFileExists(t, link)

	file := filepath.Join(home, ".gemini", "antigravity-cli", "antigravity-oauth-token")
	require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o700))
	require.NoError(t, os.WriteFile(file, nil, 0o600))
	if _, err = antigravitySignInEnvironment(variables, t.TempDir(), dir); err != nil && runtime.GOOS == "windows" {
		t.Skip("this host makes no links: ", err)
	}
	require.NoError(t, err)
	target, err := os.Readlink(link)
	require.NoError(t, err)
	assert.Equal(t, file, target)
}

// antigravityAgentOf returns the definition of the one agent in files, and its
// system text.
func antigravityAgentOf(t *testing.T, files memFiles) (map[string]any, string) {
	t.Helper()
	for name, content := range files {
		if !strings.HasPrefix(name, "config/agents/") {
			continue
		}
		parts := strings.SplitN(string(content), "---\n", 3)
		require.Len(t, parts, 3)
		var header map[string]any
		require.NoError(t, json.Unmarshal([]byte(parts[1]), &header))
		assert.Equal(t, "config/agents/"+header["name"].(string)+".md", name)
		return header, parts[2]
	}
	require.Fail(t, "no agent was written")
	return nil, ""
}

// An attempt of agy on its model connection runs the prompt from stdin in a
// folder that holds the model and an agent with only the tools of the step.
// excludeDefaultComponents keeps the system text of the CLI and the
// instructions of the project out of it.
func TestAntigravityCommand(t *testing.T) {
	t.Parallel()
	route := Route{
		Protocol: connection.ProtocolGeminiGenerateContent, BaseURL: "http://127.0.0.1:4242", ConfigDir: "/config",
		Model: "gemini-3-pro-preview", Effort: "medium",
	}
	attempt := Attempt{Options: map[string]any{}}
	useAntigravityConnection(&attempt, route)
	assert.Equal(t, Attempt{Options: map[string]any{"model": "dagu", "effort": "medium"}, Args: []string{"--gemini_dir=/config"}}, attempt)
	files := memFiles{}
	for name, content := range antigravityConfig(route) {
		_, err := files.Private(name, content)
		require.NoError(t, err)
	}
	assert.JSONEq(t, `{"modelProvider":"gemini","customModelsConfig":{"customModels":{"dagu":{"modelName":"gemini-api://gemini-3-pro-preview"}}}}`,
		string(files["antigravity-cli/settings.json"]))

	command, err := antigravityCommand(Input{
		Attempt: attempt, ConfigDir: "/config", WorkDir: "/work", Files: files,
		Prompt: "/review", Model: "gemini-3-pro-preview", Effort: "medium", System: "Be brief.", SchemaJSON: `{"type":"object"}`,
		Tools:   &ir.AgentCLIConfig{Builtin: &ir.BuiltinTools{Read: true, Shell: &ir.BuiltinShell{Allow: []string{"make"}}}},
		Servers: []Server{{Name: BridgeServer, URL: "http://127.0.0.1:1/mcp", Secret: "s1", Tools: []string{"lookup"}}},
	})
	require.NoError(t, err)
	agent, system := antigravityAgentOf(t, files)
	assert.Equal(t, []string{
		"--gemini_dir=/config", "--output-format", "stream-json", "--disable-slash-commands", "--settings", "/read-only/settings.json",
		"--model", "dagu", "--effort", "medium", "--agent", agent["name"].(string), "--json-schema", `{"type":"object"}`,
	}, command.Args)
	assert.Equal(t, "/review", string(command.Stdin))
	assert.Equal(t, "Be brief.\n\nThe working directory is /work", system)
	assert.Equal(t, []any{"read_file", "run_command", "finish"}, agent["tools"])
	assert.Equal(t, true, agent["excludeDefaultComponents"])
	assert.Equal(t, false, agent["inheritCustomizations"])
	assert.Equal(t, false, agent["inheritMcp"])
	assert.JSONEq(t, `{"agentMode":"","permissions":{
		"allow":["mcp(dagu/*)","read_file(*)","command(regex:make)"],
		"deny":["command(regex:(?s:(?:|[^\\x{6d}].*|m(?:|[^\\x{61}].*|a(?:|[^\\x{6b}].*|k(?:|[^\\x{65}].*|e.+))))))"]}}`,
		string(files["settings.json"]))
}

// An attempt without tools gets an agent without tools.
func TestAntigravityCommandNoTools(t *testing.T) {
	t.Parallel()
	files := memFiles{}
	command, err := antigravityCommand(Input{ConfigDir: "/config", Files: files, Prompt: "Hi."})
	require.NoError(t, err)
	assert.NotContains(t, command.Args, "--model", "the CLI picks its model")
	agent, system := antigravityAgentOf(t, files)
	assert.Empty(t, system)
	assert.Equal(t, []any{}, agent["tools"])
	assert.JSONEq(t, `{"agentMode":"","permissions":{"allow":[],"deny":[]}}`, string(files["settings.json"]))
}

// The folder of an attempt gets the servers of Dagu, and an empty list without
// one, so that the CLI reads none of the user. In harness.run, one settings
// option allows their tools and no other.
func TestAntigravityServers(t *testing.T) {
	t.Parallel()
	files := memFiles{}
	_, err := antigravityDeliver(nil, files)
	require.NoError(t, err)
	assert.JSONEq(t, `{"mcpServers":{}}`, string(files["config/mcp_config.json"]))

	files, servers := memFiles{}, []Server{
		{Name: GatewayServer, URL: "http://127.0.0.1:1/mcp", Secret: "s1", Tools: []string{"docs_search"}},
		{Name: BridgeServer, URL: "http://127.0.0.1:2/mcp", Secret: "s2", Tools: []string{"ask_user"}},
	}
	assert.Equal(t, []string{"--settings", `{"permissions":{"allow":["mcp(dagu-gateway/*)","mcp(dagu/*)"],"deny":[]}}`}, antigravityApprove(servers))
	_, err = antigravityDeliver(servers, files)
	require.NoError(t, err)
	assert.JSONEq(t, `{"mcpServers":{
		"dagu-gateway":{"serverUrl":"http://127.0.0.1:1/mcp","headers":{"Authorization":"Bearer s1"},"timeoutSeconds":-1,"tools":{"docs_search":{"eager":true}}},
		"dagu":{"serverUrl":"http://127.0.0.1:2/mcp","headers":{"Authorization":"Bearer s2"},"timeoutSeconds":-1,"tools":{"ask_user":{"eager":true}}}}}`,
		string(files["config/mcp_config.json"]))
}

// A conversation keeps the agent of its first turn. So that agent has every
// tool, the rules of each turn deny those that its step does not turn on, and
// the system text of a later turn goes before its prompt.
func TestAntigravityCommandTurn(t *testing.T) {
	t.Parallel()
	read := &ir.AgentCLIConfig{Builtin: &ir.BuiltinTools{Read: true}}
	files := memFiles{}
	command, err := antigravityCommand(Input{
		ConfigDir: "/config", WorkDir: "/work", Files: files, Prompt: "Hi.", System: "Be brief.", Tools: read, SchemaJSON: "{}", Turn: &Turn{},
	})
	require.NoError(t, err)
	agent, _ := antigravityAgentOf(t, files)
	assert.Equal(t, []any{"read_file", "write_file", "edit_file", "run_command"}, agent["tools"])
	assert.NotContains(t, command.Args, "--json-schema")
	assert.JSONEq(t, `{"agentMode":"","permissions":{"allow":["read_file(*)"],"deny":["write_file(*)","command(*)"]}}`, string(files["settings.json"]))

	const id = "0b3a8e0e-6f0b-4c47-9d64-1f1f7c1a2b3c"
	files = memFiles{}
	command, err = antigravityCommand(Input{ConfigDir: "/config", Files: files, Prompt: "More.", System: "Be long.", Turn: &Turn{ID: id, Resume: true}})
	require.NoError(t, err)
	assert.Equal(t, []string{"--conversation", id}, command.Args[len(command.Args)-2:])
	assert.Equal(t, "Be long.\n\nMore.", string(command.Stdin))
	assert.JSONEq(t, `{"agentMode":"","permissions":{"allow":[],"deny":["read_file(*)","write_file(*)","command(*)"]}}`, string(files["settings.json"]))
}

// decideAntigravity returns what agy decides about a command of words by the
// rules allow and deny: "ask" when no rule matches. The words of a rule are
// regular expressions that match the first words of the command.
func decideAntigravity(t *testing.T, words, allow, deny []string) string {
	t.Helper()
	matches := func(rule string) bool {
		if rule == "command(*)" {
			return true
		}
		expr, ok := strings.CutPrefix(strings.TrimSuffix(rule, ")"), "command(regex:")
		require.True(t, ok, rule)
		exprs := strings.Split(expr, " ")
		for i, expr := range exprs {
			if i >= len(words) || !regexp.MustCompile("^(?:"+expr+")$").MatchString(words[i]) {
				return false
			}
		}
		return true
	}
	switch {
	case slices.ContainsFunc(deny, matches):
		return "deny"
	case slices.ContainsFunc(allow, matches):
		return "allow"
	}
	return "ask"
}

// The rules are the only guard against a command, and a run ends at a command
// that no rule decides. commands are those that agy 1.6.7 reads in a line: one
// whose commands it cannot tell is one word.
func TestAntigravityShellRules(t *testing.T) {
	t.Parallel()
	allow, deny, err := antigravityShellRules(&ir.BuiltinShell{
		Allow: []string{"git status", "git log *", "echo *", "gist"}, Deny: []string{"git log --all *"},
	}, false)
	require.NoError(t, err)
	for _, tc := range []struct {
		line     string
		commands [][]string
		want     string
	}{
		{line: "git status", want: "allow"},
		{line: "git status --short", want: "allow"},
		{line: "git log -3", want: "allow"},
		{line: "gist", want: "allow"},
		{line: `echo "a b"`, commands: [][]string{{"echo", "a b"}}, want: "allow"},
		{line: "echo a; echo b", commands: [][]string{{"echo", "a"}, {"echo", "b"}}, want: "allow"},
		{line: "git log --all", want: "deny"},
		{line: `git log "--all"`, commands: [][]string{{"git", "log", "--all"}}, want: "deny"},
		{line: "git push", want: "deny"},
		{line: "git -C . push", want: "deny"},
		{line: "git -c core.pager=x log", want: "deny"},
		{line: "echox", want: "deny"},
		{line: "ech", want: "deny"},
		{line: "gi", want: "deny"},
		{line: "git", want: "ask"},
		{line: "rm -rf x", want: "deny"},
		{line: "*", want: "deny"},
		{line: "/usr/bin/git status", want: "deny"},
		{line: "./echo hi", want: "deny"},
		{line: "FOO=1 echo hi", want: "deny"},
		{line: "env A=1 git status", want: "deny"},
		{line: "timeout 5 git push", want: "deny"},
		{line: `bash -c "echo a"`, commands: [][]string{{"bash", "-c", "echo a"}}, want: "deny"},
		{line: "$X push", want: "deny"},
		{line: "echo a; touch x", commands: [][]string{{"echo", "a"}, {"touch", "x"}}, want: "deny"},
		{line: "echo a\ntouch x", commands: [][]string{{"echo", "a"}, {"touch", "x"}}, want: "deny"},
		{line: "echo a | tee x", commands: [][]string{{"echo", "a"}, {"tee", "x"}}, want: "deny"},
		{line: "echo $(touch x)", commands: [][]string{{"echo $(touch x)"}}, want: "deny"},
		{line: "echo `touch x`", commands: [][]string{{"echo `touch x`"}}, want: "deny"},
		{line: "echo <(touch x)", commands: [][]string{{"echo <(touch x)"}}, want: "deny"},
		{line: "echo a > x", commands: [][]string{{"echo a > x"}}, want: "deny"},
		{line: "cat <<X\ntouch x\nX", commands: [][]string{{"cat <<X\ntouch x\nX"}}, want: "deny"},
		{line: "echo <<X\n$(touch x)\nX", commands: [][]string{{"echo <<X\n$(touch x)\nX"}}, want: "deny"},
		{line: "git\nstatus", commands: [][]string{{"git\nstatus"}}, want: "deny"},
	} {
		commands := tc.commands
		if commands == nil {
			commands = [][]string{strings.Fields(tc.line)}
		}
		got := "allow"
		for _, words := range commands {
			if decision := decideAntigravity(t, words, allow, deny); got == "allow" || decision == "deny" {
				got = decision
			}
		}
		assert.Equal(t, tc.want, got, tc.line)
	}

	for _, pattern := range []string{"*", "git", "git *"} {
		allow, deny, err := antigravityShellRules(&ir.BuiltinShell{Allow: []string{pattern, "git status"}}, false)
		require.NoError(t, err)
		assert.Equal(t, "allow", decideAntigravity(t, []string{"git", "push"}, allow, deny), pattern)
		assert.Equal(t, "allow", decideAntigravity(t, []string{"git"}, allow, deny), pattern)
		want := "deny"
		if pattern == "*" {
			want = "allow"
		}
		assert.Equal(t, want, decideAntigravity(t, []string{"make"}, allow, deny), pattern)
	}
}

// On Windows, agy compares only whole command lines, so a pattern is one, and
// no longer line passes.
func TestAntigravityShellWholeLine(t *testing.T) {
	t.Parallel()
	allow, deny, err := antigravityShellRules(&ir.BuiltinShell{Allow: []string{"git status"}}, true)
	require.NoError(t, err)
	assert.Equal(t, "allow", decideAntigravity(t, []string{"git status"}, allow, deny))
	for _, line := range []string{"git status --short", "git status; rm x", "git", "rm x"} {
		assert.Equal(t, "deny", decideAntigravity(t, []string{line}, allow, deny), line)
	}
	_, _, err = antigravityShellRules(&ir.BuiltinShell{Allow: []string{"git log *"}}, true)
	assert.ErrorContains(t, err, `takes a shell pattern as a whole command line with no quote, backslash or "*" on Windows: "git log *"`)
}

func TestAntigravityShellPatternErrors(t *testing.T) {
	t.Parallel()
	for _, pattern := range []string{"git * push", "git log*", `echo "a b"`, `C:\bin\git status`, "echo 'a'"} {
		for _, shell := range []*ir.BuiltinShell{{Allow: []string{pattern}}, {Allow: []string{"make"}, Deny: []string{pattern}}} {
			_, _, err := antigravityShellRules(shell, false)
			assert.ErrorContains(t, err, `takes a shell pattern as words with no quote, backslash or "*" but a final " *"`, pattern)
		}
	}
}

// Every request counts against max_tool_iterations but the one that compacts
// the conversation.
func TestAntigravityTurnRequest(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		body string
		want bool
	}{
		"prompt":     {`{"contents":[{"role":"user","parts":[{"text":"Hi."}]}]}`, true},
		"tool":       {`{"contents":[{"parts":[{"text":"Hi."}]},{"parts":[{"functionResponse":{}}]}]}`, true},
		"compaction": {`{"contents":[{"parts":[{"text":"Hi."}]},{"parts":[{"text":"` + antigravityCompactionPrompt + ` it."}]}]}`, false},
		"lookalike":  {`{"contents":[{"parts":[{"text":"` + antigravityCompactionPrompt + ` it."}]}]}`, true},
		"unreadable": {`{`, true},
	} {
		assert.Equal(t, tc.want, antigravityTurnRequest(nil, []byte(tc.body)), name)
	}
}

// A conversation is its database, and nothing else of the folder. One whose
// write-ahead log still holds changes is not whole.
func TestAntigravityConversationFiles(t *testing.T) {
	t.Parallel()
	const id = "0b3a8e0e-6f0b-4c47-9d64-1f1f7c1a2b3c"
	fsys := fstest.MapFS{id + ".db": {}, id + ".db-wal": {}, id + ".db-shm": {Data: []byte("x")}, "dagu-setup.json": {}}
	found, folder, err := antigravityFind(fsys)
	require.NoError(t, err)
	assert.Equal(t, id, found)
	assert.Empty(t, folder)
	files, err := antigravityConversationFiles(fsys, id)
	require.NoError(t, err)
	assert.Equal(t, []string{id + ".db"}, files)

	fsys[id+".db-wal"].Data = []byte("x")
	_, err = antigravityConversationFiles(fsys, id)
	require.ErrorContains(t, err, "agy did not finish the database")
	_, err = antigravityConversationFiles(fsys, "../x")
	require.ErrorContains(t, err, "is no UUID")

	fsys["1b3a8e0e-6f0b-4c47-9d64-1f1f7c1a2b3c.db"] = &fstest.MapFile{}
	_, _, err = antigravityFind(fsys)
	require.ErrorContains(t, err, "2 conversations")
	_, _, err = antigravityFind(fstest.MapFS{})
	require.ErrorContains(t, err, "agy wrote no database")

	placement, err := antigravityPlace([]string{"AGY_GEMINI_DIR=/config"}, "/work")
	require.NoError(t, err)
	assert.Equal(t, filepath.Join("/config", "antigravity-cli", "conversations"), placement.Dir)
}
