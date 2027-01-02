// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

package agentcli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/dagucloud/dagu/v3/internal/ir"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The lines of these tests have the form of Grok Build 1.0.122.

const grokInit = `{"type":"system","subtype":"init","session_id":"s","cwd":"/work","tools":["read_file","search_tool","use_tool"],"mcp_servers":[{"name":"dagu","status":"pending"}]}`

// The model calls a tool of an MCP server by itself or through use_tool. One of
// a server that is not Dagu's keeps its whole name. The tool of the CLI for a
// typed reply is no call of the agent.
func TestGrokStream(t *testing.T) {
	t.Parallel()
	transcript, err := parseGrokStream(strings.NewReader(grokInit+`
not json at all
{"type":"assistant","message":{"content":[{"type":"text","text":"x"},{"type":"tool_use","id":"1","name":"use_tool","input":{"tool_name":"dagu__find-tickets","tool_input":{"q":"a"}}}]}}
{"type":"assistant","message":{"content":[{"type":"tool_use","id":"2","name":"dagu__load_skill","input":{}},{"type":"tool_use","id":"3","name":"run_terminal_command","input":{}},{"type":"tool_use","id":"4","name":"list_dir","input":{}},{"type":"tool_use","id":"5","name":"StructuredOutput","input":{}}]}}
{"type":"assistant","message":{"content":[{"type":"tool_use","id":"6","name":"search_tool","input":{"query":"q"}},{"type":"tool_use","id":"7","name":"search_replace","input":{}},{"type":"tool_use","id":"8","name":"other__find-tickets","input":{}}]}}
{"type":"result","subtype":"success","is_error":false,"result":"done","structured_output":{"a":1}}`), 0)
	require.NoError(t, err)
	assert.Equal(t, Transcript{
		Text:       "done",
		Structured: []byte(`{"a":1}`),
		Calls:      []string{"find-tickets", "load_skill", "shell", "search", "search_tool", "edit", "other__find-tickets"},
		Outcome:    Outcome{Kind: ir.AgentKindOK},
	}, transcript)
}

// The CLI tells the cause of a failure only in the text of its result.
func TestGrokFailures(t *testing.T) {
	t.Parallel()
	failure := func(text string) string {
		return `{"type":"result","subtype":"error_during_execution","is_error":true,"errors":[` + text + `]}`
	}
	tests := map[string]struct {
		stdout   string
		exitCode int
		kind     ir.AgentFailureKind
		reason   string
	}{
		"NoLogin": {
			failure(`"Not signed in. To authenticate without a browser, run:\n  grok login --device-code"`), 1,
			ir.AgentKindAuthRequired, "auth_required",
		},
		"WrongKey": {
			failure(`"Internal error: {\n  \"message\": \"Unauthorized (401) from https://x/v1/responses: bad key\",\n  \"http_status\": 401\n}"`), 1,
			ir.AgentKindAuthRequired, "auth_required",
		},
		"RateLimit":  {failure(`"rate_limit_error: slow down"`), 1, ir.AgentKindRateLimited, "rate_limited"},
		"UsageLimit": {failure(`"You’ve reached your free Grok Build usage limit for now."`), 1, ir.AgentKindRateLimited, "rate_limited"},
		"Server": {
			failure(`"Internal error: {\n  \"message\": \"API error (status 500): the rate limiter is down\",\n  \"http_status\": 500\n}"`), 1,
			ir.AgentKindError, "error_during_execution",
		},
		"Turns": {
			`{"type":"result","subtype":"error_max_turns","is_error":true,"errors":["Reached the maximum number of turns"]}`, 1,
			ir.AgentKindError, "max_tool_iterations",
		},
		"Schema": {
			`{"type":"result","subtype":"error_max_structured_output_retries","is_error":true,"errors":["no"]}`, 0,
			ir.AgentKindError, "schema_mismatch",
		},
		// The CLI was killed after it began another message.
		"NotLast": {
			`{"type":"result","subtype":"success","result":"done"}` + "\n" + `{"type":"assistant","message":{"content":[]}}`, 137,
			ir.AgentKindError, "exit",
		},
		"CutResult": {`{"type":"result","subtype":"success","result":"do`, 0, ir.AgentKindError, "no_result"},
		"Killed":    {grokInit, 137, ir.AgentKindError, "exit"},
		"NoResult":  {grokInit, 0, ir.AgentKindError, "no_result"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			transcript, err := parseGrokStream(strings.NewReader(tt.stdout), tt.exitCode)
			require.NoError(t, err)
			assert.Equal(t, tt.kind, transcript.Outcome.Kind)
			assert.Equal(t, tt.reason, transcript.Outcome.Reason)
		})
	}
}

// grok tells a call in parts when it starts, and whole once it ended. A message
// shows only when it is whole, as one text.
func TestGrokActivities(t *testing.T) {
	t.Parallel()
	block := func(start string, deltas ...string) string {
		part := func(event string) string { return `{"type":"stream_event","event":` + event + `,"session_id":"s"}` }
		lines := []string{part(`{"type":"content_block_start","index":0,"content_block":` + start + `}`)}
		for _, delta := range deltas {
			lines = append(lines, part(`{"type":"content_block_delta","index":0,"delta":`+delta+`}`))
		}
		return strings.Join(append(lines, part(`{"type":"content_block_stop","index":0}`)), "\n")
	}
	quote := func(text string) string {
		data, err := json.Marshal(text)
		require.NoError(t, err)
		return string(data)
	}
	call := func(id, name, input string) string {
		return block(`{"type":"tool_use","id":"`+id+`","name":"`+name+`","input":{}}`, `{"type":"input_json_delta","partial_json":`+quote(input)+`}`)
	}
	result := func(id, content, isError string) string {
		return `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"` + id + `","content":` + quote(content) + `,"is_error":` + isError + `}]}}`
	}
	message := block(`{"type":"text","text":""}`, `{"type":"text_delta","text":"I look at s3c"}`, `{"type":"text_delta","text":"r3t."}`)
	read := grokActivities()
	for _, tc := range []struct {
		name, lines string
		want        []Activity
	}{
		{"Init", grokInit, nil},
		{"Thinking", block(`{"type":"thinking","thinking":""}`, `{"type":"thinking_delta","thinking":"hm"}`), nil},
		{"Message", message, []Activity{{Kind: ActivityMessage, Text: "I look at s3cr3t."}}},
		{"File", call("1", "read_file", `{"target_file":"/work/src/a.go"}`), []Activity{{Kind: ActivityCall, Tool: "read_file", Text: "src/a.go"}}},
		{"Whole", `{"type":"assistant","message":{"content":[{"type":"text","text":"I look."},{"type":"tool_use","id":"1","name":"read_file","input":{}}]}}`, nil},
		{"Success", result("1", `{"type":"ReadFile","FileContent":{"content":"x"}}`, "false"), nil},
		{"Command", call("2", "run_terminal_command", `{"command":"npm test","description":"Test"}`),
			[]Activity{{Kind: ActivityCall, Tool: "run_terminal_command", Text: "npm test"}}},
		// The CLI gives a command that fails as a call that worked.
		{"CommandFailed", result("2", `{"type":"Bash","output":[49],"output_for_prompt":"exit: 3\n1\n","exit_code":3}`, "false"),
			[]Activity{{Kind: ActivityCallFailed, Tool: "run_terminal_command", Text: "exit: 3\n1"}}},
		{"ServerTool", call("3", "use_tool", `{"tool_name":"dagu_gateway__docs-search","tool_input":{"q":"a"}}`),
			[]Activity{{Kind: ActivityCall, Tool: "docs-search", Text: `{"q":"a"}`}}},
		{"ServerToolFailed", result("3", `{"type":"MCP","output":{"Error":"no page"}}`, "true"),
			[]Activity{{Kind: ActivityCallFailed, Tool: "docs-search", Text: "no page"}}},
		{"Refused", call("4", "write", `{"file_path":"b","content":"x"}`), []Activity{{Kind: ActivityCall, Tool: "write", Text: "b"}}},
		{"RefusedResult", result("4", `[{"type":"content","content":{"type":"text","text":"Tool was not executed"}}]`, "true"),
			[]Activity{{Kind: ActivityCallFailed, Tool: "write", Text: "Tool was not executed"}}},
		{"MissingFile", call("5", "read_file", `{"target_file":"c"}`) + "\n" + result("5", `{"type":"ReadFile","FileNotFound":"no c"}`, "true"),
			[]Activity{{Kind: ActivityCall, Tool: "read_file", Text: "c"}, {Kind: ActivityCallFailed, Tool: "read_file", Text: "no c"}}},
		// The CLI can use an ID again after it shortened its history.
		{"RepeatedID", call("1", "grep", `{"pattern":"x"}`) + "\n" + result("1", `{"type":"Grep"}`, "true"),
			[]Activity{{Kind: ActivityCall, Tool: "grep", Text: "x"}, {Kind: ActivityCallFailed, Tool: "grep", Text: `{"type":"Grep"}`}}},
		{"StructuredOutput", call("6", "StructuredOutput", `{"a":1}`), nil},
		// A message that the CLI did not finish does not show.
		{"Unfinished", strings.Join(strings.Split(message, "\n")[:2], "\n"), nil},
		{"Reply", `{"type":"result","subtype":"success","result":"done"}`, []Activity{{Kind: ActivityReply, Text: "done"}}},
	} {
		var got []Activity
		for line := range strings.SplitSeq(tc.lines, "\n") {
			got = append(got, read([]byte(line))...)
		}
		assert.Equal(t, tc.want, got, tc.name)
	}
}
