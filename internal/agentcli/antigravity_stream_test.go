// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

package agentcli

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/dagucloud/dagu/v3/internal/ir"
)

// Lines in the form that agy 1.6.7 writes with --output-format stream-json.
const (
	antigravityInit      = `{"event":"init","conversation_id":"ed1106d1-9f33-48c4-b342-e238f2dea63c","init":{"model":"dagu","cwd":"/work","agent":"dagu","tools":["read_file"],"permission_mode":"request-review"}}`
	antigravityNarrate   = `{"event":"step_update","step_update":{"step_index":1,"state":"ACTIVE","step_type":"agent_response","text_delta":"I look "}}`
	antigravityNarrated  = `{"event":"step_update","step_update":{"step_index":1,"state":"DONE","step_type":"agent_response","text_delta":"it up.\n","usage":{"input_tokens":80,"output_tokens":13}}}`
	antigravityShell     = `{"event":"step_update","step_update":{"step_index":2,"state":"ACTIVE","step_type":"tool","tool_name":"run_command","tool_info":{"name":"run_command","parameters":{"CommandLine":"make test"}}}}`
	antigravityShellDone = `{"event":"step_update","step_update":{"step_index":2,"state":"DONE","step_type":"tool","tool_name":"run_command","duration_seconds":0.1,"tool_info":{"name":"run_command","parameters":{"CommandLine":"make test"}}}}`
	antigravityLookup    = `{"event":"step_update","step_update":{"step_index":3,"state":"ACTIVE","step_type":"tool","tool_name":"mcp_dagu_lookup","tool_info":{"name":"mcp_dagu_lookup","parameters":{"q":"x"}}}}`
	antigravityRefused   = `{"event":"step_update","step_update":{"step_index":3,"state":"ERROR","step_type":"tool","tool_name":"mcp_dagu_lookup","tool_info":{"name":"mcp_dagu_lookup","parameters":{"q":"x"},"error":{"type":"TOOL_ERROR","message":"no ticket"}}}}`
	antigravityRead      = `{"event":"step_update","step_update":{"step_index":4,"state":"ACTIVE","step_type":"tool","tool_name":"read_file","tool_info":{"name":"read_file","parameters":{"Path":"/work/src/a.go"}}}}`
	antigravityDelegate  = `{"event":"step_update","step_update":{"step_index":5,"state":"ACTIVE","step_type":"subagent","tool_name":"invoke_subagent","subagent_info":{"subagents":[{"type_name":"self","role":"Researcher","initial_prompt":"Find it."}]}}}`
	antigravityLast      = `{"event":"step_update","step_update":{"step_index":6,"state":"DONE","step_type":"agent_response","text_delta":"All\n\ndone.\n"}}`
	antigravityEnd       = `{"event":"result","result":{"status":"SUCCESS","response":"I look it up.\nAll\n\ndone.\n","num_turns":2,"usage":{"input_tokens":160}}}`
)

// The text result is the last message of the agent, without the line end that
// agy adds, and tool_calls names each call as the step knows the tool. A
// failed model request tells its status in the error of the result, and a
// success with a refused call, or with a lost part of the answer, is none.
func TestAntigravityStream(t *testing.T) {
	t.Parallel()
	failed := func(message string) string {
		return `{"event":"result","result":{"status":"ERROR","response":"","error":"` + message + `"}}`
	}
	for _, tc := range []struct {
		name    string
		lines   []string
		exit    int
		outcome Outcome
		detail  string
		text    string
		calls   []string
		typed   string
	}{
		{
			name: "answer after tools",
			lines: []string{antigravityInit, antigravityNarrate, antigravityNarrated, antigravityShell, antigravityShellDone,
				antigravityLookup, antigravityRefused, antigravityRead, antigravityLast, antigravityEnd},
			outcome: Outcome{Kind: ir.AgentKindOK}, text: "All\n\ndone.", calls: []string{"shell", "lookup", "read"},
		},
		{
			name:    "typed",
			lines:   []string{antigravityInit, `{"event":"result","result":{"status":"SUCCESS","response":"{\"n\":4}\n","structured_output":{"n":4}}}`},
			outcome: Outcome{Kind: ir.AgentKindOK}, typed: `{"n":4}`,
		},
		{
			name:    "key refused",
			lines:   []string{antigravityInit, failed(`agent executor error: generating and executing: Error 401, Message: bad key, Status: UNAUTHENTICATED, Details: []`)},
			exit:    1,
			outcome: Outcome{Kind: ir.AgentKindAuthRequired, Reason: "auth_required"},
		},
		{
			name:    "sign-in refused",
			lines:   []string{failed(`UNAUTHENTICATED (code 401): bad token`)},
			exit:    1,
			outcome: Outcome{Kind: ir.AgentKindAuthRequired, Reason: "auth_required"},
		},
		{
			name:    "no sign-in",
			lines:   []string{failed(`authentication failed or timed out`)},
			exit:    1,
			outcome: Outcome{Kind: ir.AgentKindAuthRequired, Reason: "auth_required"},
		},
		{
			name:    "rate limited",
			lines:   []string{antigravityInit, failed(`RESOURCE_EXHAUSTED (code 429): quota`)},
			exit:    1,
			outcome: Outcome{Kind: ir.AgentKindRateLimited, Reason: "rate_limited"},
		},
		{
			// The CLI names the model of the step, which can be any text.
			name:    "model with the words of a status",
			lines:   []string{failed(`invalid model selection (--model \"Error 429\" --effort \"\"): model Error 429 is not recognized, UNAUTHENTICATED (code 401)`)},
			exit:    1,
			outcome: Outcome{Kind: ir.AgentKindError, Reason: "turn_failed"},
		},
		{
			name:    "request refused",
			lines:   []string{antigravityInit, failed(`agent executor error: generating and executing: Error 400, Message: see 401, Status: INVALID_ARGUMENT, Details: []`)},
			exit:    1,
			outcome: Outcome{Kind: ir.AgentKindError, Reason: "turn_failed"}, detail: "did not finish its answer and exited with the code 1",
		},
		{
			name: "undecided command",
			lines: []string{antigravityInit, antigravityNarrate, antigravityNarrated,
				`{"event":"result","result":{"status":"SUCCESS","response":"","denied_actions":[{"action":"command","display_name":"Bash"}]}}`},
			outcome: Outcome{Kind: ir.AgentKindError, Reason: "turn_failed"}, detail: `only the first words of a pattern of tools.builtin.shell.allow`, text: "I look it up.",
		},
		{
			name:    "killed",
			lines:   []string{antigravityInit, antigravityNarrate},
			exit:    137,
			outcome: Outcome{Kind: ir.AgentKindError, Reason: "exit"}, detail: "exited with the code 137 and wrote no result", text: "I look ",
		},
		{
			name:    "no result",
			lines:   []string{antigravityInit},
			outcome: Outcome{Kind: ir.AgentKindError, Reason: "no_result"},
		},
		{
			name:    "lost part of the answer",
			lines:   []string{antigravityInit, antigravityNarrate, `{"event":"step_up`, antigravityNarrated, antigravityEnd},
			outcome: Outcome{Kind: ir.AgentKindError, Reason: "no_result"}, text: "I look it up.",
		},
		{
			name:    "lost start of the answer",
			lines:   []string{antigravityInit, antigravityNarrated, `"text_delta":"Not "}}`, antigravityLast, antigravityEnd},
			outcome: Outcome{Kind: ir.AgentKindError, Reason: "no_result"}, text: "All\n\ndone.",
		},
		{
			name: "lost end of a message",
			lines: []string{antigravityInit, antigravityNarrate,
				`{"event":"step_update","step_update":{"step_index":2,"state":"DONE","step_type":"agent_response","text_delta":"Done.\n"}}`, antigravityEnd},
			outcome: Outcome{Kind: ir.AgentKindOK}, text: "Done.",
		},
		{
			name:    "lost end of the answer",
			lines:   []string{antigravityInit, antigravityNarrate, antigravityEnd},
			outcome: Outcome{Kind: ir.AgentKindError, Reason: "no_result"}, detail: "did not end its last message", text: "I look ",
		},
		{
			name:    "lost start of a call",
			lines:   []string{antigravityInit, antigravityShellDone, antigravityLast, antigravityEnd},
			outcome: Outcome{Kind: ir.AgentKindOK}, text: "All\n\ndone.", calls: []string{"shell"},
		},
		{
			name:    "message after the result",
			lines:   []string{antigravityInit, antigravityEnd, antigravityLast},
			outcome: Outcome{Kind: ir.AgentKindError, Reason: "no_result"}, text: "All\n\ndone.",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			transcript, err := parseAntigravityStream(strings.NewReader(strings.Join(tc.lines, "\n")+"\n"), tc.exit)
			require.NoError(t, err)
			assert.Contains(t, transcript.Outcome.Detail, tc.detail)
			transcript.Outcome.Detail = ""
			assert.Equal(t, tc.outcome, transcript.Outcome)
			assert.Equal(t, tc.text, transcript.Text)
			assert.Equal(t, tc.calls, transcript.Calls)
			assert.Equal(t, tc.typed, string(transcript.Structured))
			assert.True(t, transcript.RelayConfirms, "only the relay tells an answer that was cut")
		})
	}
}

// The usage is that of the steps of the attempt, since the result also counts
// the earlier turns of a conversation.
func TestAntigravityUsage(t *testing.T) {
	t.Parallel()
	step := func(index, kind, state string) string {
		return `{"event":"step_update","step_update":{"step_index":` + index + `,"state":"` + state + `","step_type":"` + kind +
			`","usage":{"input_tokens":80,"output_tokens":13,"thinking_tokens":3,"cache_read_tokens":20,"total_tokens":93}}}`
	}
	usage := func(lines ...string) *ir.ModelUsage {
		transcript, err := parseAntigravityStream(strings.NewReader(strings.Join(lines, "\n")), 0)
		require.NoError(t, err)
		return transcript.Usage
	}
	assert.Equal(t, &ir.ModelUsage{Calls: 2, InputTokens: 200, CachedInputTokens: 40, OutputTokens: 26, ReasoningTokens: 6},
		usage(antigravityInit, step("7", "agent_response", "DONE"), step("8", "checkpoint", "DONE"), antigravityEnd))
	assert.Nil(t, usage(antigravityInit, antigravityLast, antigravityEnd), "the steps tell no counts")
}

func TestAntigravityActivities(t *testing.T) {
	t.Parallel()
	read := antigravityActivities()
	for _, tc := range []struct {
		name, line string
		want       []Activity
	}{
		{"Plain", "warning: no git", nil},
		{"Start", antigravityInit, nil},
		{"Part", antigravityNarrate, nil},
		{"Message", antigravityNarrated, []Activity{{Kind: ActivityMessage, Text: "I look it up."}}},
		{"Command", antigravityShell, []Activity{{Kind: ActivityCall, Tool: "run_command", Text: "make test"}}},
		{"CommandDone", antigravityShellDone, nil},
		{"BridgeTool", antigravityLookup, []Activity{{Kind: ActivityCall, Tool: "lookup", Text: `{"q":"x"}`}}},
		{"BridgeToolFailed", antigravityRefused, []Activity{{Kind: ActivityCallFailed, Tool: "lookup", Text: "no ticket"}}},
		{"File", antigravityRead, []Activity{{Kind: ActivityCall, Tool: "read_file", Text: "src/a.go"}}},
		{"GatewayTool", `{"event":"step_update","step_update":{"step_index":7,"state":"DONE","step_type":"tool","tool_info":{"name":"mcp_dagu-gateway_docs_search","parameters":{"Query":"x","limit":2}}}}`,
			[]Activity{{Kind: ActivityCall, Tool: "docs_search", Text: `{"Query":"x","limit":2}`}}},
		{"Subagent", antigravityDelegate, []Activity{{Kind: ActivityCall, Tool: "invoke_subagent", Text: "Find it."}}},
		{"NoText", `{"event":"step_update","step_update":{"step_index":5,"state":"DONE","step_type":"agent_response"}}`, nil},
		{"LastMessage", antigravityLast, []Activity{{Kind: ActivityMessage, Text: "All\n\ndone."}}},
		// The response holds every message, and only the last one is the reply.
		{"Reply", antigravityEnd, []Activity{{Kind: ActivityReply, Text: "All\n\ndone."}}},
	} {
		assert.Equal(t, tc.want, read([]byte(tc.line)), tc.name)
	}
}

// harness.run publishes what agy writes without its events: the response, with
// its line end, or nothing. Output that is no stream passes as it is, and a
// stream that was cut is an error.
func TestAntigravityText(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ stdout, want, err string }{
		"reply":        {stdout: antigravityInit + "\n" + antigravityLast + "\n\n" + antigravityEnd + "\n", want: "I look it up.\nAll\n\ndone.\n"},
		"no text":      {stdout: antigravityInit + "\n" + `{"event":"result","result":{"status":"SUCCESS","response":""}}` + "\n"},
		"failed":       {stdout: `{"event":"result","result":{"status":"ERROR","response":"","error":"no sign-in"}}` + "\n"},
		"no event":     {stdout: "1.6.7\n", want: "1.6.7\n"},
		"json":         {stdout: `{"event":"step_update"}` + "\n", want: `{"event":"step_update"}` + "\n"},
		"no result":    {stdout: antigravityInit + "\n" + antigravityLast + "\n", err: "the CLI did not end with a result"},
		"after result": {stdout: antigravityInit + "\n" + antigravityEnd + "\n" + antigravityLast + "\n", err: "the CLI did not end with a result"},
		"cut result":   {stdout: antigravityInit + "\n" + antigravityLast + "\n" + antigravityEnd[:20], err: "the CLI wrote a line among its events that is none"},
		"cut step":     {stdout: antigravityInit + "\n" + antigravityLast[:20] + "\n" + antigravityEnd + "\n", err: "the CLI wrote a line among its events that is none"},
	} {
		var out strings.Builder
		err := antigravityText(strings.NewReader(tc.stdout), &out)
		if tc.err != "" {
			require.EqualError(t, err, tc.err, name)
			continue
		}
		require.NoError(t, err, name)
		assert.Equal(t, tc.want, out.String(), name)
	}
}
