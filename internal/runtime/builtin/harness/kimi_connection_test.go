// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

package harness

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/dagucloud/dagu/v3/internal/cmn/config"
	"github.com/dagucloud/dagu/v3/internal/connection"
	"github.com/dagucloud/dagu/v3/internal/ir"
	"github.com/dagucloud/dagu/v3/internal/runtime"
	"github.com/dagucloud/dagu/v3/internal/runtime/executor"
)

// kimiBaseURL matches the address of the relay in the config.toml of kimi.
var kimiBaseURL = regexp.MustCompile(`providers\.dagu\.base_url = "(http://127\.0\.0\.1:\d+)"`)

// A harness.run attempt of kimi on a model connection runs in a
// KIMI_CODE_HOME of its own, which holds only the settings of the adapter and
// the MCP servers of the step. Its requests reach the provider with the key of
// the connection, and the home ends with the attempt (Spec 093 "Adapters").
func TestKimiConnection(t *testing.T) {
	t.Parallel()
	step := gatewayHarnessStep(map[string]any{"provider": "kimi", "connection": "anthropic-main", "effort": "high"})
	run, err := setUpStep(t, "kimi", step, nil, runtime.WithMCPGateway(&fakeMCPGateway{tools: []string{"search"}}),
		runtime.WithEnvVars("KIMI_CODE_HOME=/home/user/.kimi-code", "Kimi_Model_Name=other"))
	require.NoError(t, err)
	env, done := run.start(t, run.ctx)

	assert.Equal(t, "--output-format\nstream-json\n-p\n--stdin\n", run.file(t, "args"))
	assert.Equal(t, "Review.", run.file(t, "stdin"))
	assert.Equal(t, "config.toml\nmcp.json\n", run.file(t, "config"), "the home holds no login and no other settings")
	assert.NotContains(t, env, "Kimi_Model_Name")
	assert.NotContains(t, env, "OPENAI_API_KEY")
	home, secret := env["KIMI_CODE_HOME"], env["MODEL_RELAY_API_KEY"]
	servers, err := os.ReadFile(filepath.Join(home, "mcp.json")) //nolint:gosec // the test's own folder
	require.NoError(t, err)
	assert.NotContains(t, string(servers), env["MCP_GATEWAY_AUTH"])
	config, err := os.ReadFile(filepath.Join(home, "config.toml")) //nolint:gosec // the test's own folder
	require.NoError(t, err)
	assert.NotContains(t, string(config), secret)
	assert.Contains(t, string(config), `thinking.effort = "high"`)
	match := kimiBaseURL.FindSubmatch(config)
	require.NotNil(t, match, string(config))

	resp := respond(t, string(match[1]), secret, "claude-sonnet-4-6")
	_ = resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, connectionKey, <-run.keys, "the provider gets the connection's key")

	run.exit(t, "0")
	require.ErrorContains(t, <-done, "gateway_unavailable", "the fake CLI called no MCP server")
	assert.NoDirExists(t, home)
}

// harness.run takes MCP servers and a conversation with kimi only on a model
// connection. Under ai.require_connections, that of the DAG is one.
func TestKimiTakesLLMConnectionUnderPolicy(t *testing.T) {
	t.Parallel()
	required := config.WithConfig(context.Background(), &config.Config{AI: config.AIConfig{RequireConnections: true}})
	for name, set := range map[string]func(*ir.Step){
		"mcp_servers":  func(s *ir.Step) { s.HarnessMCPServers = []ir.MCPServer{{Connection: gatewayConnection}} },
		"ask_user":     func(s *ir.Step) { s.AskUser = true },
		"chat":         func(s *ir.Step) { s.Chat = true },
		"conversation": func(s *ir.Step) { s.Conversation = "main" },
	} {
		step := ir.Step{
			Name: "review", Commands: []ir.CommandEntry{{Command: "Review."}},
			ExecutorConfig: ir.ExecutorConfig{Type: "harness", Config: map[string]any{"provider": "kimi"}},
		}
		set(&step)
		_, err := setUpStepIn(t, required, "kimi", step, nil)
		require.NoError(t, err, name)
		_, err = setUpStep(t, "kimi", step, nil)
		require.ErrorIs(t, err, connection.ErrConnectionRequired, name)
	}
}

// Of two tools that kimi gives one name, it would offer the model one alone. So
// the step fails before the CLI starts.
func TestKimiOneNameForTwoTools(t *testing.T) {
	t.Parallel()
	dags := toolDAGs{}
	var tools []ir.ToolEntry
	for _, name := range []string{"look__up", "look_up"} {
		dags[name] = &ir.DAG{Name: name, YamlData: []byte("steps:\n  - run: echo\n")}
		tools = append(tools, ir.ToolEntry{Kind: ir.ToolEntryDAG, Name: name, DAG: name})
	}
	servers := []ir.MCPServer{{Connection: gatewayConnection, Unattended: []string{"a__b", "a_b"}}}
	agentRun := ir.AgentRun{Connection: "anthropic-main", Model: "gpt-5", Prompt: "Review."}
	withDAGs, withServers := agentRun, agentRun
	withDAGs.CLI, withServers.MCPServers = &ir.AgentCLIConfig{Tools: tools}, servers
	harnessRun := gatewayHarnessStep(map[string]any{"provider": "kimi", "connection": "anthropic-main"})
	harnessRun.HarnessMCPServers = servers
	question := gatewayHarnessStep(map[string]any{"provider": "kimi", "connection": "anthropic-main"})
	question.HarnessMCPServers = []ir.MCPServer{{Connection: "ask", Tools: []string{"user"}, Unattended: []string{"user"}}}
	question.AskUser = true
	const gatewayError = `the tool name "docs_a_b" comes from both the tool "a__b" of mcp:docs and the tool "a_b" of mcp:docs`
	for name, tc := range map[string]struct {
		step ir.Step
		want string
	}{
		"DAGs":       {agentRunStepOf("kimi", withDAGs), `the CLI gets the tools "look__up" and "look_up" under one name, "look_up"`},
		"Servers":    {agentRunStepOf("kimi", withServers), gatewayError},
		"HarnessRun": {harnessRun, gatewayError},
		"AskUser":    {question, `the tool name "ask_user" comes from both ask_user and the tool "user" of mcp:ask`},
	} {
		run, err := setUpStep(t, "kimi", tc.step, nil, runtime.WithDAGLoader(dags), runtime.WithRootDAGRun(ir.NewDAGRunRef("release", "run-1")),
			runtime.WithMCPGateway(&fakeMCPGateway{tools: []string{"a__b", "a_b", "user"}}), runtime.WithConversations(nil, &memoryConversations{}))
		require.NoError(t, err, name)
		run.exit(t, "0") // Ends a CLI that starts anyway.
		require.ErrorContains(t, run.exec.Run(run.ctx), tc.want, name)
		assert.NoFileExists(t, filepath.Join(run.out, "args"), name)
	}
}

// kimiSessions connects to each MCP server in the home of an attempt with env and
// lists its tools, as kimi does before its first request.
func kimiSessions(t *testing.T, env map[string]string) map[string]*mcpsdk.ClientSession {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(env["KIMI_CODE_HOME"], "mcp.json"))
	require.NoError(t, err)
	var config struct {
		MCPServers map[string]struct{ URL, BearerTokenEnvVar string }
	}
	require.NoError(t, json.Unmarshal(data, &config))
	sessions := map[string]*mcpsdk.ClientSession{}
	for name, server := range config.MCPServers {
		ctx, session := connectGateway(t, server.URL, env[server.BearerTokenEnvVar])
		_, err = session.ListTools(ctx, nil)
		require.NoError(t, err)
		sessions[name] = session
	}
	return sessions
}

// The list of tool calls gives each call the name of the step: a call that kimi
// refuses itself, and so reaches no server, and one of a tool whose own name
// looks like the name that kimi gives another tool.
func TestAgentRunKimiToolCallNames(t *testing.T) {
	t.Parallel()
	dags := toolDAGs{}
	var tools []ir.ToolEntry
	for _, name := range []string{"ping", "mcp__dagu__ping"} {
		dags[name] = &ir.DAG{Name: name, YamlData: []byte("steps:\n  - run: echo\n")}
		tools = append(tools, ir.ToolEntry{Kind: ir.ToolEntryDAG, Name: name, DAG: name})
	}
	step := agentRunStepOf("kimi", ir.AgentRun{Connection: "anthropic-main", Model: "gpt-5", Prompt: "Review.",
		CLI:        &ir.AgentCLIConfig{Tools: tools},
		MCPServers: []ir.MCPServer{{Connection: gatewayConnection, Unattended: []string{"search"}}}})
	run, err := setUpStep(t, "kimi", step, nil, runtime.WithDAGLoader(dags), runtime.WithRootDAGRun(ir.NewDAGRunRef("release", "run-1")),
		runtime.WithMCPGateway(&fakeMCPGateway{tools: []string{"search"}}))
	require.NoError(t, err)
	env, done := run.start(t, run.ctx)
	sessions := kimiSessions(t, env)
	_, err = sessions["dagu"].CallTool(t.Context(), &mcpsdk.CallToolParams{Name: "mcp_dagu_ping"})
	require.NoError(t, err)
	run.finish(t, `{"role":"assistant","tool_calls":[{"id":"a","function":{"name":"mcp__dagu__mcp_dagu_ping","arguments":"{}"}},`+
		`{"id":"b","function":{"name":"mcp__dagu__ping","arguments":"{}"}},{"id":"c","function":{"name":"mcp__dagu_gateway__docs_search","arguments":"{}"}}]}
{"role":"tool","tool_call_id":"a","content":"failed"}
{"role":"tool","tool_call_id":"b","content":"Invalid args"}
{"role":"tool","tool_call_id":"c","content":"Invalid args"}
{"role":"assistant","content":"Done."}
{"role":"meta","type":"session.resume_hint"}`, "0")
	require.NoError(t, <-done)
	assert.Equal(t, map[string]any{"tool_calls": []string{"mcp__dagu__ping", "ping", "docs__search"}}, run.exec.(executor.OutputsProvider).GetOutputs())
}

// kimi chooses the ID and the folder of its session, and binds the session to its
// first turn: a later turn gets the files in the folder of its own working
// directory, with that directory, the system text and effort level of its step or
// else those of the turn before, and the skills of its step alone, and without the
// tools of the turn before. A turn that fails before the CLI
// writes the tools again is kept, and the next one continues it. Each turn runs in
// a home and in a working directory of its own.
func TestAgentChatKimi(t *testing.T) {
	t.Parallel()
	store := &memoryConversations{}
	step := agentRunStepOf("kimi", ir.AgentRun{Connection: "anthropic-main", Model: "gpt-5", Prompt: "Plan the release."})
	const (
		id     = "session_065be679-8994-4242-ac82-e9c9840f2c73"
		state  = id + "/state.json"
		log    = id + "/agents/main/wire.jsonl"
		start  = "<!-- The system text of the Dagu step: -->"
		answer = `{"role":"assistant","content":"Looks good."}
{"role":"meta","type":"session.resume_hint"}`
	)

	first := chatRun(t, store, "kimi", step, nil)
	env, done := first.start(t, first.ctx)
	// In a Git repository, the folder is that of the main working tree.
	dir := filepath.Join(env["KIMI_CODE_HOME"], "sessions", "wd_repo_0dab8028dcfb")
	require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(dir, log)), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, state), []byte(`{"cwd":"/first"}`), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, log),
		[]byte(`{"type":"profile.bind","systemPrompt":"Base.`+start+`","thinkingEffort":"on"}`+"\n"+`{"type":"tools.settled"}`+"\n"), 0o600))
	first.finish(t, answer, "0")
	require.NoError(t, <-done)
	assert.Equal(t, "Looks good.\n", first.stdout.String())
	assert.Equal(t, id, keptTurns(t, store)[0].SessionID)
	assert.Equal(t, `{"cwd":"/first"}`, store.file(state), "the store keeps the files as the CLI wrote them")

	skillsDir := t.TempDir()
	guide := writeSkillFolder(t, skillsDir, "guide", guideFiles)
	for i, turn := range []struct {
		options      map[string]any
		system       string
		skills       []ir.SkillEntry
		stdout, exit string
	}{
		{options: map[string]any{"effort": "low"}, system: "Be brief.", exit: "1"},
		{skills: []ir.SkillEntry{guide}, stdout: answer, exit: "0"},
	} {
		delete(step.ExecutorConfig.Config, "effort")
		maps.Copy(step.ExecutorConfig.Config, turn.options)
		step.AgentRun.System = turn.system
		step.AgentRun.CLI = &ir.AgentCLIConfig{Skills: turn.skills}
		run := chatRun(t, store, "kimi", step, &ir.ChatMessage{Content: "Go on."}, runtime.WithSkillsDir(skillsDir))
		env, done = run.start(t, run.ctx)
		assert.Equal(t, id, argAfter(argsOf(t, run), "--session"))
		assert.Equal(t, "Go on.", run.file(t, "stdin"))
		kimiSessions(t, env)
		place := placement(t, run, "kimi", env)
		dir = filepath.Join(place.Dir, place.Folder)
		workDir, err := filepath.EvalSymlinks(env["PWD"])
		require.NoError(t, err)
		placed, err := os.ReadFile(filepath.Join(dir, state)) //nolint:gosec // the test's own folder
		require.NoError(t, err)
		assert.JSONEq(t, `{"cwd":"`+filepath.ToSlash(workDir)+`"}`, string(placed))
		placed, err = os.ReadFile(filepath.Join(dir, log)) //nolint:gosec // the test's own folder
		require.NoError(t, err)
		var bound struct{ SystemPrompt, ThinkingEffort string }
		require.NoError(t, json.Unmarshal(placed, &bound), "one record: %s", placed)
		assert.Equal(t, "low", bound.ThinkingEffort, i)
		system, skills, _ := strings.Cut(bound.SystemPrompt, "\n\n<!-- The skills of the Dagu step: -->\n")
		assert.Equal(t, "Base."+start+"\nBe brief.", system, i)
		assert.Equal(t, len(turn.skills) > 0, strings.Contains(skills, "guide: Read the guide."), i)
		run.finish(t, turn.stdout, turn.exit)
		if err := <-done; turn.exit == "0" {
			require.NoError(t, err)
		} else {
			require.Error(t, err)
		}
		assert.NoDirExists(t, dir)
	}
	assert.Len(t, keptTurns(t, store), 3)
}
