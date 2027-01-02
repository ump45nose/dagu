// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

package agentcli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const grokLiveStart = `{"type":"system","subtype":"init","cwd":"/work","session_id":"s"}` + "\n"

// grokSays and grokResults are the events of a message and of the end of a run.
func grokSays(text string) string {
	quoted, _ := json.Marshal(text)
	return fmt.Sprintf(`{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":%s}]},"session_id":"s"}`+"\n", quoted)
}

func grokResults(text string) string {
	quoted, _ := json.Marshal(text)
	return fmt.Sprintf(`{"type":"result","subtype":"success","is_error":false,"result":%s,"session_id":"s"}`+"\n", quoted)
}

func TestGrokLiveActivities(t *testing.T) {
	t.Parallel()
	call := func(subtype, id, call string) string {
		return fmt.Sprintf(`{"type":"tool_call","subtype":%q,"call_id":%q,"tool_call":{%s},"session_id":"s"}`, subtype, id, call)
	}
	const shell = `"shellToolCall":{"args":{"command":"npm test","description":"d"}`
	read := grokLiveActivities()
	for _, tc := range []struct {
		name, line string
		want       []Activity
	}{
		{"Start", grokLiveStart, nil},
		{"Prompt", `{"type":"user","message":{"role":"user","content":[{"type":"text","text":"Do it"}]},"session_id":"s"}`, nil},
		{"Message", grokSays("I look."), []Activity{{Kind: ActivityMessage, Text: "I look."}}},
		{"Shell", call("started", "1", shell+"}"), []Activity{{Kind: ActivityCall, Tool: "run_terminal_command", Text: "npm test"}}},
		{"ShellFailed", call("completed", "1", shell+`,"result":{"failure":{"exitCode":3,"stdout":"3 tests failed\n"}}}`),
			[]Activity{{Kind: ActivityCallFailed, Tool: "run_terminal_command", Text: "Exit code 3\n3 tests failed\n"}}},
		{"RepeatedID", call("started", "1", shell+"}"), []Activity{{Kind: ActivityCall, Tool: "run_terminal_command", Text: "npm test"}}},
		{"ShellKilled", call("completed", "1", shell+`,"result":{"failure":{"signal":"SIGKILL"}}}`),
			[]Activity{{Kind: ActivityCallFailed, Tool: "run_terminal_command", Text: "SIGKILL\n"}}},
		{"ShellAgain", call("started", "2", shell+"}"), []Activity{{Kind: ActivityCall, Tool: "run_terminal_command", Text: "npm test"}}},
		{"ShellDenied", call("completed", "2", shell+`,"result":{"spawnError":{"error":"Denied by permission policy"}}}`),
			[]Activity{{Kind: ActivityCallFailed, Tool: "run_terminal_command", Text: "Denied by permission policy"}}},
		{"Read", call("started", "3", `"readToolCall":{"args":{"path":"/work/src/a.go"}}`), []Activity{{Kind: ActivityCall, Tool: "read_file", Text: "src/a.go"}}},
		{"ReadFailed", call("completed", "3", `"readToolCall":{"args":{"path":"/work/src/a.go"},"result":{"error":{"errorMessage":"no such file"}}}`),
			[]Activity{{Kind: ActivityCallFailed, Tool: "read_file", Text: "no such file"}}},
		{"Other", call("started", "4", `"function":{"name":"list_dir","arguments":"{\"target_directory\":\"/work/src\"}"}`),
			[]Activity{{Kind: ActivityCall, Tool: "list_dir", Text: "src"}}},
		{"OtherDone", call("completed", "4", `"function":{"name":"list_dir","arguments":"{}","result":{"success":{"type":"ListDir"}}}`), nil},
		{"Server", call("started", "5", `"function":{"name":"use_tool","arguments":"{\"tool_name\":\"github__create_issue\",\"tool_input\":{\"title\":\"x\"}}"}`),
			[]Activity{{Kind: ActivityCall, Tool: "github/create_issue", Text: `{"title":"x"}`}}},
		{"ServerFailed", call("completed", "5", `"function":{"name":"use_tool","arguments":"{}","result":{"error":{"type":"MCP","output":{"Error":"no such repository"}}}}`),
			[]Activity{{Kind: ActivityCallFailed, Tool: "github/create_issue", Text: "no such repository"}}},
		{"Gateway", call("started", "6", `"function":{"name":"use_tool","arguments":"{\"tool_name\":\"dagu_gateway__docs-search\",\"tool_input\":{\"q\":\"x\"}}"}`),
			[]Activity{{Kind: ActivityCall, Tool: "docs-search", Text: `{"q":"x"}`}}},
		{"GatewayRefused", call("completed", "6", `"function":{"name":"use_tool","arguments":"{}","result":{"error":[{"type":"content","content":{"type":"text","text":"User cancelled the execution"}}]}}`),
			[]Activity{{Kind: ActivityCallFailed, Tool: "docs-search", Text: "User cancelled the execution"}}},
		{"Unstarted", call("completed", "7", shell+`,"result":{"failure":{"exitCode":1}}}`), nil},
		{"Retry", `{"type":"retry","subtype":"starting","attempt":2,"is_resume":false,"session_id":"s"}`, []Activity{{Kind: ActivityNotice, Text: "Model request failed: retry 2"}}},
		{"Plain", "Loading", nil},
		{"Last", grokSays("Done."), []Activity{{Kind: ActivityMessage, Text: "Done."}}},
		// The stdout of the step shows the last message as the end of the reply.
		{"Result", grokResults("I look.Done."), []Activity{{Kind: ActivityReply, Text: "Done."}}},
	} {
		assert.Equal(t, tc.want, read([]byte(strings.TrimSuffix(tc.line, "\n"))), tc.name)
	}
}

// The step gets the stdout that grok writes without its events, and the output
// of a CLI that writes none stays as it is.
func TestGrokText(t *testing.T) {
	t.Parallel()
	const damaged = `{"type":"assistant","message":{"content":[{"ty`
	lost := strings.Repeat("a", maxStreamLine+1) + "\n"
	for name, tc := range map[string]struct{ stdout, want string }{
		"Reply":      {grokLiveStart + grokSays("Done.\n\n  Two lines.") + grokResults("Done.\n\n  Two lines."), "Done.\n\n  Two lines.\n"},
		"Paragraphs": {grokLiveStart + grokSays("I look.") + grokSays("Done.") + grokResults("I look.Done."), "I look.\n\nDone.\n"},
		"LineEnds":   {grokLiveStart + grokSays("\nI look.\n") + grokSays("More.") + grokSays("\n\n\nDone.\n") + grokResults("\nI look.\nMore.\n\n\nDone.\n"), "\nI look.\n\nMore.\n\n\nDone.\n\n"},
		// The end of work in the background wakes the agent, and the events join
		// its second answer to the first (Spec 067, "Live progress").
		"Background": {grokLiveStart + grokSays("Started.Done.") + grokResults("Started.Done."), "Started.Done.\n"},
		"EmptyReply": {grokLiveStart + grokResults(""), "\n"},
		"Refused":    {grokLiveStart + grokSays("I write."), "I write.\n"},
		"Failed":     {grokLiveStart, ""},
		// The last event gives the text of a message that is lost.
		"LostMessage":    {grokLiveStart + lost + grokSays("Done.") + grokResults("I look.Done."), "I look.Done.\n"},
		"DamagedMessage": {grokLiveStart + damaged + "\n" + grokSays("Done.") + grokResults("I look.Done."), damaged + "\nI look.Done.\n"},
		"NotLast":        {grokLiveStart + grokSays("One") + grokResults("One") + grokSays("Two"), "One\n\nTwo\n"},
		"NewerEvent":     {grokLiveStart + `{"type":"heartbeat"}` + "\n" + grokSays("ok") + grokResults("ok"), "ok\n"},
		"Wrapper":        {"Loading\n" + grokLiveStart + grokSays("ok") + grokResults("ok"), "Loading\nok\n"},
		"Text":           {"plain\n\n  text", "plain\n\n  text"},
		"JSONOfOther":    {`{"type":"result","result":"x"}` + "\n", `{"type":"result","result":"x"}` + "\n"},
	} {
		var out bytes.Buffer
		require.NoError(t, grokText(strings.NewReader(tc.stdout), &out), name)
		assert.Equal(t, tc.want, out.String(), name)
	}
	assert.ErrorContains(t, grokText(strings.NewReader(grokLiveStart+grokSays("I look.")+lost), io.Discard), "over the limit of 64 MiB")
}
