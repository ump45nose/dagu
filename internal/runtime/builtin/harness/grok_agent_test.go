// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

package harness

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/dagucloud/dagu/v3/internal/ir"
	"github.com/dagucloud/dagu/v3/internal/runtime"
	"github.com/dagucloud/dagu/v3/internal/runtime/executor"
)

// grokServer matches an MCP server of the config of grok, and gives its name,
// its URL, and its secret.
var grokServer = regexp.MustCompile(`(?m)^mcp_servers\.(\w+)=\{url="([^"]+)",headers=\{Authorization="Bearer ([^"]+)"\}`)

// An attempt of grok gives each tool of Dagu under a name that the CLI takes.
// The name of the step stands in the step log, in tool_calls, and in the child
// run of the tool.
func TestAgentRunGrokTools(t *testing.T) {
	t.Parallel()
	step := agentRunStepOf("grok", ir.AgentRun{
		Connection: "anthropic-main", Model: "grok-4", Prompt: "Review.",
		CLI:        &ir.AgentCLIConfig{Tools: []ir.ToolEntry{{Kind: ir.ToolEntryDAG, Name: "look__up", DAG: "look__up"}}},
		MCPServers: []ir.MCPServer{{Connection: gatewayConnection, Unattended: []string{"search"}}},
	})
	run, err := setUpStep(t, "grok", step, nil,
		runtime.WithDAGLoader(toolDAGs{"look__up": {Name: "look__up", YamlData: []byte("steps:\n  - run: echo\n")}}),
		runtime.WithRootDAGRun(ir.NewDAGRunRef("release", "run-1")),
		runtime.WithMCPGateway(&fakeMCPGateway{tools: []string{"search"}}))
	require.NoError(t, err)
	env, done := run.start(t, executor.WithSubWorkflowRunner(run.ctx, toolRuns{params: make(chan string, 1)}))

	config, err := os.ReadFile(filepath.Join(env["GROK_HOME"], "config.toml"))
	require.NoError(t, err)
	servers := grokServer.FindAllStringSubmatch(string(config), -1)
	require.Len(t, servers, 2, string(config))
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	for i, want := range []struct{ server, tool string }{{"dagu", "look-up"}, {"dagu_gateway", "docs-search"}} {
		assert.Equal(t, want.server, servers[i][1])
		session := connectCodexBridge(t, ctx, servers[i][2], map[string]string{codexBridgeAuthVar: servers[i][3]})
		result, err := session.CallTool(ctx, &mcpsdk.CallToolParams{Name: want.tool, Arguments: map[string]any{}})
		require.NoError(t, err)
		assert.False(t, result.IsError)
		_ = session.Close()
	}

	run.finish(t, `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"1","name":"use_tool","input":{"tool_name":"dagu__look-up","tool_input":{}}}]}}
{"type":"assistant","message":{"content":[{"type":"tool_use","id":"2","name":"use_tool","input":{"tool_name":"dagu_gateway__docs-search","tool_input":{}}}]}}
{"type":"result","subtype":"success","is_error":false,"result":"Looks good."}`, "0")
	require.NoError(t, <-done)
	assert.Equal(t, "Looks good.\n", run.stdout.String())
	assert.Equal(t, map[string]any{"tool_calls": []string{"look__up", "docs__search"}}, run.exec.(executor.OutputsProvider).GetOutputs())
}

// grokAgentServer matches the gateway in an agent file of grok, and gives its
// URL and its secret.
var grokAgentServer = regexp.MustCompile(`"mcpServers":\[\{"dagu_gateway":\{"type":"http","url":"([^"]+)","headers":\{"Authorization":"Bearer ([^"]+)"\}\}\}\]`)

// harness.run gives grok the gateway in an agent file, beside the servers of
// the user, and approves the tools of the gateway alone.
func TestHarnessRunGrokMCPGateway(t *testing.T) {
	t.Parallel()
	gateway := runtime.WithMCPGateway(&fakeMCPGateway{tools: []string{"search"}})
	run, err := setUpStep(t, "grok", gatewayHarnessStep(map[string]any{"provider": "grok"}), nil, gateway)
	require.NoError(t, err)
	env, done := run.start(t, run.ctx)

	args := argsOf(t, run)
	require.GreaterOrEqual(t, len(args), 3)
	path := args[1]
	assert.Equal(t, []string{"--agent", path, "--allow=MCPTool(dagu_gateway__docs-search)"}, args[:3])
	file, err := os.ReadFile(path) //nolint:gosec // the test's own folder
	require.NoError(t, err)
	server := grokAgentServer.FindStringSubmatch(string(file))
	require.NotNil(t, server, string(file))
	assert.NotContains(t, strings.Join(args, "\n"), server[2], "the secret is in no argument")
	for name, value := range env {
		assert.NotContains(t, value, server[2], "the variable %s", name)
	}
	ctx, session := connectGateway(t, server[1], server[2])
	result, err := session.CallTool(ctx, &mcpsdk.CallToolParams{Name: "docs-search"})
	require.NoError(t, err)
	assert.False(t, result.IsError)

	run.exit(t, "0")
	require.NoError(t, <-done)
	assert.NoFileExists(t, path)

	for _, arg := range []string{"--agent=x", "--agents={}", "--tools=read_file", "--disallowed-tools=use_tool", "--exclude-tools=use_tool"} {
		step := gatewayHarnessStep(map[string]any{"provider": "grok", "args": []any{arg}})
		_, err := setUpStep(t, "grok", step, nil, gateway)
		require.ErrorContains(t, err, "option_conflict", arg)
	}
	step := gatewayHarnessStep(map[string]any{"provider": "grok"})
	step.Env = []string{"GROK_AGENT=x"}
	_, err = setUpStep(t, "grok", step, nil, gateway)
	require.ErrorContains(t, err, "option_conflict: the variable GROK_AGENT")
}

// Two tools of one server that grok would get under one name fail the step
// before the CLI starts.
func TestAgentRunGrokOneName(t *testing.T) {
	t.Parallel()
	dags := toolDAGs{}
	var tools []ir.ToolEntry
	for _, name := range []string{"look__up", "look-up"} {
		dags[name] = &ir.DAG{Name: name, YamlData: []byte("steps:\n  - run: echo\n")}
		tools = append(tools, ir.ToolEntry{Kind: ir.ToolEntryDAG, Name: name, DAG: name})
	}
	for name, tc := range map[string]struct {
		run ir.AgentRun
		err string
	}{
		"Bridge": {
			ir.AgentRun{CLI: &ir.AgentCLIConfig{Tools: tools}},
			`the CLI gets the tools "look__up" and "look-up" under one name, "look-up"`,
		},
		"Gateway": {
			ir.AgentRun{MCPServers: []ir.MCPServer{{Connection: gatewayConnection, Unattended: []string{"a__b", "a-b"}}}},
			`the tool name "docs-a-b" comes from both the tool "a__b" of mcp:docs and the tool "a-b" of mcp:docs`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			tc.run.Connection, tc.run.Model, tc.run.Prompt = "anthropic-main", "grok-4", "Review."
			run, err := setUpStep(t, "grok", agentRunStepOf("grok", tc.run), nil, runtime.WithDAGLoader(dags),
				runtime.WithRootDAGRun(ir.NewDAGRunRef("release", "run-1")),
				runtime.WithMCPGateway(&fakeMCPGateway{tools: []string{"a__b", "a-b"}}))
			require.NoError(t, err)
			run.exit(t, "0") // Ends a CLI that starts anyway.
			require.ErrorContains(t, run.exec.Run(run.ctx), tc.err)
			assert.NoFileExists(t, filepath.Join(run.out, "args"), "the CLI did not start")
		})
	}
}

// grok gives a message in chunks. The step log shows a message and a call once
// they are whole, so it hides a secret that two chunks share, and the stream
// file has no chunk.
func TestAgentRunGrokSecretInChunks(t *testing.T) {
	t.Parallel()
	const secret = "s3cr3t-value"
	stdoutLog := filepath.Join(t.TempDir(), "review.out")
	run, err := setUpStep(t, "grok", agentRunStepOf("grok", ir.AgentRun{Connection: "anthropic-main", Model: "grok-4", Prompt: "Review."}), nil,
		runtime.WithSecrets([]string{"TOKEN=" + secret}))
	require.NoError(t, err)
	run.exec.(executor.StdoutLogAware).SetStdoutLog(stdoutLog)
	_, done := run.start(t, run.ctx)
	chunk := func(event string) string {
		return `{"type":"stream_event","event":` + event + `,"session_id":"s"}` + "\n"
	}
	run.finish(t, chunk(`{"type":"content_block_start","content_block":{"type":"text","text":""}}`)+
		chunk(`{"type":"content_block_delta","delta":{"type":"text_delta","text":"The key is s3cr3t"}}`)+
		chunk(`{"type":"content_block_delta","delta":{"type":"text_delta","text":"-value."}}`)+
		chunk(`{"type":"content_block_stop"}`)+
		chunk(`{"type":"content_block_start","content_block":{"type":"tool_use","id":"1","name":"read_file","input":{}}}`)+
		chunk(`{"type":"content_block_delta","delta":{"type":"input_json_delta","partial_json":"{\"target_file\":\"s3cr3t"}}`)+
		chunk(`{"type":"content_block_delta","delta":{"type":"input_json_delta","partial_json":"-value\"}"}}`)+
		chunk(`{"type":"content_block_stop"}`)+
		`{"type":"result","subtype":"success","is_error":false,"result":"Done."}`, "0")
	require.NoError(t, <-done)
	assert.Equal(t, "The key is *******.\n[read_file] *******\n", run.stderr.String())
	stream, err := os.ReadFile(stdoutLog + agentStreamSuffix)
	require.NoError(t, err)
	assert.Equal(t, `{"type":"result","subtype":"success","is_error":false,"result":"Done."}`+"\n", string(stream))
}

// grok keeps the system text of the first turn in the history of the session. A
// turn of agent.run gets the history without it, and a turn of harness.run as the
// CLI wrote it, also after a turn whose CLI ended before it read the history. A
// CLI that goes on in another directory ends before it answers, and its stream
// stays.
func TestConversationGrok(t *testing.T) {
	t.Parallel()
	const (
		system  = `{"type":"system","content":"You are Grok"}` + "\n"
		history = `{"type":"user","content":[]}` + "\n"
	)
	store := &memoryConversations{}
	home := t.TempDir()
	agentStep := agentRunStepOf("grok", ir.AgentRun{Connection: "anthropic-main", Model: "grok-4", Prompt: "Plan."})
	agentStep.Conversation = "main"
	harnessStep := ir.Step{
		Name: "harness", Conversation: "main",
		Commands:       []ir.CommandEntry{{Command: "Plan."}},
		ExecutorConfig: ir.ExecutorConfig{Type: "harness", Config: map[string]any{"provider": "grok"}},
	}
	id := ""
	for i, turn := range []struct {
		step   ir.Step
		placed string
		exit   string
	}{
		{harnessStep, "", "0"},
		{agentStep, history, "1"},
		{agentStep, history, "0"},
		{harnessStep, system + history, "0"},
	} {
		run := chatRun(t, store, "grok", turn.step, nil, runtime.WithEnvVars("GROK_HOME="+home))
		env, done := run.start(t, run.ctx)
		assert.Equal(t, "0", env["GROK_SESSION_SEARCH"])
		dir := placement(t, run, "grok", env).Dir
		if i == 0 {
			id = argAfter(argsOf(t, run), "--session-id")
			require.NotEmpty(t, id)
			require.NoError(t, os.MkdirAll(filepath.Join(dir, id), 0o700))
		} else {
			assert.Equal(t, id, argAfter(argsOf(t, run), "--resume"))
			data, err := os.ReadFile(filepath.Join(dir, id, "chat_history.jsonl"))
			require.NoError(t, err)
			assert.Equal(t, turn.placed, string(data), i)
		}
		if turn.exit == "0" {
			require.NoError(t, os.WriteFile(filepath.Join(dir, id, "chat_history.jsonl"), []byte(system+history), 0o600))
		}
		run.finish(t, `{"type":"result","subtype":"success","is_error":false,"result":"Ship it."}`, turn.exit)
		if err := <-done; turn.exit == "0" {
			require.NoError(t, err)
		} else {
			require.Error(t, err)
		}
		assert.NoDirExists(t, filepath.Join(dir, id))
	}

	run := chatRun(t, store, "grok", agentStep, nil)
	stdoutLog := filepath.Join(t.TempDir(), "plan.out")
	run.exec.(executor.StdoutLogAware).SetStdoutLog(stdoutLog)
	init := `{"type":"system","subtype":"init","session_id":"s","cwd":"` + filepath.ToSlash(t.TempDir()) + `","tools":[]}` + "\n"
	require.NoError(t, os.WriteFile(filepath.Join(run.out, "init"), []byte(init), 0o600))
	require.ErrorContains(t, run.exec.Run(run.ctx), "not in the working directory")
	assert.Len(t, keptTurns(t, store), 4)
	stream, err := os.ReadFile(stdoutLog + agentStreamSuffix)
	require.NoError(t, err)
	assert.Equal(t, init, string(stream))
}
