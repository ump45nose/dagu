// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

package agentcli

import (
	"bytes"
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/dagucloud/dagu/v3/internal/ir"
)

// The stream of Kimi Code 2.11.0 for a run with one call.
const (
	kimiStart = `{"role":"meta","type":"system.version","version":"2.11.0"}` + "\n"
	kimiCall  = `{"role":"assistant","content":"Let me look first.","tool_calls":[{"type":"function","id":"call_1","function":{"name":"Bash","arguments":"{\"command\":\"echo hi\",\"description\":\"run it\"}"}}]}` + "\n" +
		`{"role":"tool","tool_call_id":"call_1","content":"hi\n"}` + "\n"
	// kimiCalls holds two calls, of which the CLI lists the second one again.
	kimiCalls = `{"role":"assistant","content":"Both.","tool_calls":[{"type":"function","id":"call_7","function":{"name":"Glob","arguments":"{\"pattern\":\"*.go\"}"}},{"type":"function","id":"call_8","function":{"name":"Bash","arguments":"{\"command\":\"ls\"}"}}]}` + "\n" +
		`{"role":"tool","tool_call_id":"call_7","content":"a.go"}` + "\n" +
		`{"role":"assistant","tool_calls":[{"type":"function","id":"call_8","function":{"name":"Bash","arguments":"{\"command\":\"ls\"}"}}]}` + "\n" +
		`{"role":"tool","tool_call_id":"call_8","content":"a.go"}` + "\n"
	kimiReply = `{"role":"assistant","content":"Done:\n\n  - \"OK\"  \n\tnext"}` + "\n"
	kimiEnd   = `{"role":"meta","type":"session.resume_hint","session_id":"s","command":"kimi -r s","content":"To resume this session: kimi -r s"}` + "\n"
)

// kimiGoalCall is a message that completes a goal, with the field content, and
// the lines after it.
func kimiGoalCall(content string) string {
	return `{"role":"assistant",` + content + `"tool_calls":[{"type":"function","id":"call_9","function":{"name":"UpdateGoal","arguments":"{\"status\":\"complete\"}"}}]}` + "\n" +
		`{"role":"tool","tool_call_id":"call_9","content":"Goal completed successfully."}` + "\n" +
		`{"type":"goal.summary","status":"complete"}` + "\n"
}

func TestKimiText(t *testing.T) {
	t.Parallel()
	const reply = "Done:\n\n  - \"OK\"  \n\tnext\n"
	for name, tc := range map[string]struct{ stdout, want string }{
		"Reply": {kimiStart + kimiCall + kimiReply + kimiEnd, reply},
		// A task in the background ends after the first reply.
		"LastReply": {kimiStart + kimiReply + `{"role":"assistant","content":"The build is done.\n"}` + "\n" + kimiEnd, "The build is done.\n"},
		"Goal":      {kimiStart + kimiReply + `{"type":"goal.summary","content":"Goal complete"}` + "\n" + kimiEnd, reply},
		// At its step limit, a goal can end with a call and no message after it.
		"OnlyCall":     {kimiStart + kimiCall + kimiGoalCall("") + kimiEnd, ""},
		"Calls":        {kimiStart + kimiCall + kimiCalls + kimiEnd, "Both.\n"},
		"TextWithCall": {kimiStart + kimiCall + kimiGoalCall(`"content":"Done.",`) + kimiEnd, "Done.\n"},
		"Failed":       {kimiStart, ""},
		"Killed":       {kimiStart + kimiReply + `{"role":"assistant","con`, "{\"role\":\"assistant\",\"con"},
		// The CLI tells this on stdout alone.
		"Error": {`{"type":"error","code":"session.held","message":"held"}` + "\n", `{"type":"error","code":"session.held","message":"held"}` + "\n"},
	} {
		var out bytes.Buffer
		require.NoError(t, kimiText(strings.NewReader(tc.stdout), &out), name)
		assert.Equal(t, tc.want, out.String(), name)
	}

	// A lost line can be the reply, so no message before it is.
	lost := strings.Repeat("a", maxStreamLine+1) + "\n"
	assert.ErrorContains(t, kimiText(strings.NewReader(kimiStart+kimiCall+lost+kimiEnd), io.Discard), "over the limit of 64 MiB")
	var out bytes.Buffer
	require.NoError(t, kimiText(strings.NewReader(kimiStart+kimiCall+lost+kimiReply+kimiEnd), &out))
	assert.Equal(t, reply, out.String())
}

func TestKimiActivities(t *testing.T) {
	t.Parallel()
	read := kimiActivities()
	for _, tc := range []struct {
		name, lines string
		want        []Activity
	}{
		{"Start", kimiStart, nil},
		{"Call", kimiCall, []Activity{
			{Kind: ActivityMessage, Text: "Let me look first."},
			{Kind: ActivityCall, Tool: "Bash", Text: "echo hi"},
		}},
		{"Calls", kimiCalls, []Activity{
			{Kind: ActivityMessage, Text: "Both."},
			{Kind: ActivityCall, Tool: "Glob", Text: "*.go"},
			{Kind: ActivityCall, Tool: "Bash", Text: "ls"},
		}},
		{"OtherCalls", `{"role":"assistant","tool_calls":[{"id":"call_2","function":{"name":"Read","arguments":"{\"path\":\"a.go\"}"}},{"id":"call_3","function":{"name":"mcp__github__get_issue","arguments":"{\"n\":1}"}}]}`, []Activity{
			{Kind: ActivityCall, Tool: "Read", Text: "a.go"},
			{Kind: ActivityCall, Tool: "github/get_issue", Text: `{"n":1}`},
		}},
		{"Retry", `{"role":"meta","type":"turn.step.retrying","failed_attempt":1,"next_attempt":2,"max_attempts":10,"delay_ms":512.3,"error_name":"APIStatusError","error_message":"overloaded","status_code":503}`,
			[]Activity{{Kind: ActivityNotice, Text: "Model request failed (503 overloaded): retry 1 of 9 in 500ms"}}},
		{"Plain", "Loading", nil},
		{"Cut", kimiCall[:30], nil},
		{"Reply", kimiReply, []Activity{{Kind: ActivityMessage, Text: "Done:\n\n  - \"OK\"  \n\tnext"}}},
		{"End", kimiEnd, []Activity{{Kind: ActivityReply, Text: "Done:\n\n  - \"OK\"  \n\tnext"}}},
		{"EndWithCall", kimiGoalCall("") + kimiEnd, []Activity{{Kind: ActivityCall, Tool: "UpdateGoal", Text: `{"status":"complete"}`}, {Kind: ActivityReply}}},
	} {
		var got []Activity
		for line := range strings.Lines(tc.lines) {
			got = append(got, read([]byte(strings.TrimSuffix(line, "\n")))...)
		}
		assert.Equal(t, tc.want, got, tc.name)
	}
}

// The reply of agent.run is the last message of a run that the CLI ended after
// it. An event that Dagu cannot read can be that message. A call is listed once,
// and a later call can have the ID of one that ended.
func TestKimiStream(t *testing.T) {
	t.Parallel()
	const reply = "Done:\n\n  - \"OK\"  \n\tnext"
	for name, tc := range map[string]struct {
		stdout   string
		exitCode int
		text     string
		calls    []string
		reason   string
	}{
		"Reply":       {stdout: kimiStart + kimiCall + kimiCalls + kimiReply + kimiEnd, text: reply, calls: []string{"Bash", "Glob", "Bash"}},
		"OnlyCall":    {stdout: kimiStart + kimiCall + kimiEnd, text: "Let me look first.", calls: []string{"Bash"}, reason: "turn_failed"},
		"NoEnd":       {stdout: kimiStart + kimiReply, text: reply, reason: "turn_failed"},
		"NoReply":     {stdout: kimiStart + kimiEnd, reason: "no_result"},
		"LostLine":    {stdout: kimiStart + kimiReply + strings.Repeat("a", maxStreamLine+1) + "\n" + kimiEnd, reason: "no_result"},
		"CutReply":    {stdout: kimiStart + kimiReply + kimiReply[:30] + "\n" + kimiEnd, reason: "no_result"},
		"OddReply":    {stdout: kimiStart + kimiReply + `{"role":"assistant","content":["a"]}` + "\n" + kimiEnd, reason: "no_result"},
		"OddRole":     {stdout: kimiStart + kimiReply + `{"role":["assistant"],"content":"new"}` + "\n" + kimiEnd, reason: "no_result"},
		"EmptyReply":  {stdout: kimiStart + kimiReply + `{"role":"assistant","content":null}` + "\n" + kimiEnd, reason: "no_result"},
		"Plain":       {stdout: kimiStart + kimiReply + "a plain line\n\n" + kimiEnd, text: reply},
		"NoSecondEnd": {stdout: kimiStart + kimiReply + kimiEnd + kimiReply, text: reply, reason: "turn_failed"},
		"SameID": {stdout: kimiCall + `{"role":"tool","tool_call_id":"call_1","content":"hi"}` + "\n" + strings.Replace(kimiCall, "Bash", "Glob", 1) + kimiReply + kimiEnd,
			text: reply, calls: []string{"Bash", "Glob"}},
		"Failed": {stdout: kimiStart, exitCode: 1, reason: "exit"},
	} {
		transcript, err := parseKimiStream(strings.NewReader(tc.stdout), tc.exitCode)
		require.NoError(t, err, name)
		assert.Equal(t, tc.text, transcript.Text, name)
		assert.Equal(t, tc.calls, transcript.Calls, name)
		assert.Equal(t, tc.reason, transcript.Outcome.Reason, name)
		assert.Equal(t, tc.reason == "", transcript.Outcome.Kind == ir.AgentKindOK, name)
	}
}

// A call of a tool of a loopback MCP server takes the name of the call that the
// server admitted, also when kimi changed the name.
func TestKimiToolCalls(t *testing.T) {
	t.Parallel()
	stream := Transcript{Calls: []string{"Grep", "mcp__dagu_gateway__docs_search", "mcp__dagu__a_b", "mcp__dagu__look_up", "mcp__dagu__gone", "Agent", "Glob"}}
	admitted := []Call{{Server: BridgeServer, Tool: "a.b"}, {Server: GatewayServer, Tool: "docs__search"}, {Server: BridgeServer, Tool: "look___up"}, {Server: BridgeServer, Tool: "late"}}
	assert.Equal(t, []string{"search", "docs__search", "a.b", "look___up", "mcp__dagu__gone", "Agent", "search", "late"}, kimiToolCalls(stream, admitted))
}
