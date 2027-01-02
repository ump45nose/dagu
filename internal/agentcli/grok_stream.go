// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

package agentcli

import (
	"cmp"
	"encoding/json"
	"io"
	"regexp"
	"strings"

	"github.com/dagucloud/dagu/v3/internal/ir"
)

// Spec 091 reads the stream of `grok --output-format
// streaming-messages-json`, whose events have the form of those of claude. Its
// first event tells nothing certain of an MCP server: the status is pending, and
// the tools are there only when the agent starts with a tool call.

// grokStream collects what Dagu needs from the lines that the CLI wrote.
type grokStream struct {
	// calls are the names of the tool calls as tool_calls lists them.
	calls []string
	// result is the message of the type result that ended the stream, or nil
	// when a message of the agent came last.
	result *claudeEvent
}

// parseGrokStream is the Read of grok: stdout is the whole stream of an
// attempt.
func parseGrokStream(stdout io.Reader, exitCode int) (Transcript, error) {
	stream := &grokStream{}
	if err := eachLine(stdout, stream.readLine, func() {}); err != nil {
		return Transcript{}, err
	}
	transcript := Transcript{Calls: stream.calls, Outcome: classifyGrok(exitCode, stream.result)}
	if result := stream.result; result != nil {
		if result.Result != nil {
			transcript.Text = *result.Result
		}
		transcript.Structured = result.StructuredOutput
	}
	return transcript, nil
}

func (s *grokStream) readLine(line []byte) {
	event, ok := parseClaudeEvent(line)
	if !ok {
		return
	}
	switch event.Type {
	case "assistant":
		s.result = nil
		for _, block := range claudeBlocks(event.Message.Content) {
			if block.Type == "tool_use" && block.Name != claudeStructuredOutputTool {
				s.calls = append(s.calls, grokCallName(block))
			}
		}
	case "result":
		s.result = event
	}
}

// startsGrok reports whether e is the event system/init of a session of grok.
// A start that failed, such as one with no login, gives one with no session.
func (e *claudeEvent) startsGrok() bool { return e.isInit() && e.SessionID != "" }

// grokBuiltinNames are the names of the built-in tools of grok as tool_calls
// lists them. The CLI gives its shell the longer name when it runs without an
// agent file.
var grokBuiltinNames = map[string]string{
	grokReadTool: "read", grokWriteTool: "write", grokEditTool: "edit", "grep": "search", "list_dir": "search",
	grokShellTool: "shell", grokShellToolLong: "shell",
}

// grokShellToolLong is the other name of grokShellTool.
const grokShellToolLong = "run_terminal_command"

// grokCallName returns the name of the call block as the output tool_calls
// lists it (Spec 091, "Typed result").
func grokCallName(block claudeBlock) string {
	name, _ := grokCalled(block.Name, block.Input)
	if server, tool, ok := strings.Cut(name, grokServerSeparator); ok && (server == BridgeServer || server == GatewayServer) {
		return tool
	}
	if builtin, ok := grokBuiltinNames[name]; ok {
		return builtin
	}
	return name
}

// grokCalled returns the tool that a call of name with input calls, and the
// input of that tool: the model calls a tool of an MCP server by itself or
// through grokServerCallTool.
func grokCalled(name string, input json.RawMessage) (string, json.RawMessage) {
	if name != grokServerCallTool {
		return name, input
	}
	var call struct {
		Name  string          `json:"tool_name"`
		Input json.RawMessage `json:"tool_input"`
	}
	if json.Unmarshal(input, &call) != nil || call.Name == "" {
		return name, input
	}
	return call.Name, call.Input
}

// classifyGrok applies Spec 091, "Failure kinds", to an attempt that exited
// with exitCode and wrote result, or nil for none. The CLI gives the cause of a
// failure only as a text.
func classifyGrok(exitCode int, result *claudeEvent) Outcome {
	if result != nil && result.IsError {
		if kind := grokFailureKind(strings.Join(result.Errors, "\n")); kind != ir.AgentKindError {
			return Outcome{Kind: kind, Reason: string(kind), Detail: "the CLI ended with " + string(kind)}
		}
	}
	return classifyClaude(exitCode, &claudeStream{result: result})
}

// grokRateLimit matches the text of a request that the model API refused with
// the status 429. The CLI leaves the status out and gives the message of the
// API, or one of its own when there is none.
var grokRateLimit = regexp.MustCompile(`(?i)rate[ _-]?limit|usage limit|too many requests`)

// grokFailureKind returns the kind of a failure that the CLI tells with text.
func grokFailureKind(text string) ir.AgentFailureKind {
	switch {
	case strings.HasPrefix(text, grokNotSignedIn), strings.Contains(text, `"http_status": 401`):
		return ir.AgentKindAuthRequired
	case !strings.HasPrefix(text, "Internal error") && grokRateLimit.MatchString(text):
		return ir.AgentKindRateLimited
	default:
		return ir.AgentKindError
	}
}

// grokNotSignedIn starts the error of a run with no login and no key.
const grokNotSignedIn = "Not signed in."

// grokPartialLine is the PartialLine of grok, that of
// --include-partial-messages. grok gives a call whole only once it ended, and
// its parts before the tool runs.
const grokPartialLine = `{"type":"stream_event",`

// grokPartial is a line that gives a part of a message: the start of a block,
// a piece of it, or its end.
type grokPartial struct {
	Event struct {
		Type  string      `json:"type"`
		Block claudeBlock `json:"content_block"`
		Delta struct {
			Text  string `json:"text"`
			Input string `json:"partial_json"`
		} `json:"delta"`
	} `json:"event"`
}

// grokActivities is the Activities of the driver of grok. It takes the messages
// and the calls from their parts, and gives each once it is whole, since the
// masker of the step log cannot see a secret in two parts.
func grokActivities() func(line []byte) []Activity {
	// The names of the calls that have no result yet, by their ID.
	calls := map[string]string{}
	// The working directory of the agent.
	dir := ""
	// The block that the agent writes, with its text and its input so far.
	var block claudeBlock
	var text, input strings.Builder
	return func(line []byte) []Activity {
		event, ok := parseClaudeEvent(line)
		if !ok {
			return nil
		}
		var activities []Activity
		switch event.Type {
		case "system":
			if event.startsGrok() {
				dir = event.CWD
			}
		case "stream_event":
			var partial grokPartial
			if json.Unmarshal(line, &partial) != nil {
				return nil
			}
			switch partial.Event.Type {
			case "content_block_start":
				block = partial.Event.Block
				text.Reset()
				input.Reset()
			case "content_block_delta":
				text.WriteString(partial.Event.Delta.Text)
				input.WriteString(partial.Event.Delta.Input)
			case "content_block_stop":
				switch {
				case block.Type == "text":
					activities = append(activities, Activity{Kind: ActivityMessage, Text: text.String()})
				case block.Type == "tool_use" && block.Name != claudeStructuredOutputTool:
					tool, detail := grokCallActivity(block.Name, json.RawMessage(input.String()), dir)
					calls[block.ID] = tool
					activities = append(activities, Activity{Kind: ActivityCall, Tool: tool, Text: detail})
				}
			}
		case "user":
			for _, block := range claudeBlocks(event.Message.Content) {
				tool, ok := calls[block.ToolUseID]
				if block.Type != "tool_result" || !ok {
					continue
				}
				delete(calls, block.ToolUseID)
				if reason, failed := grokFailure(block); failed {
					activities = append(activities, Activity{Kind: ActivityCallFailed, Tool: tool, Text: reason})
				}
			}
		case "result":
			activities = append(activities, Activity{Kind: ActivityReply, Text: event.reply()})
		}
		return activities
	}
}

// grokDetailKeys are the fields of the input of a built-in tool that tell what
// a call does.
var grokDetailKeys = []string{
	"command", claudeFileKey, grokFileKey, "pattern", grokDirectoryKey, "path", "url", "query", "description",
}

// The fields that hold the path of a file or of a folder.
const (
	grokFileKey      = "target_file"
	grokDirectoryKey = "target_directory"
)

// grokCallActivity returns the tool that a call of name with input shows, and
// what the call does. dir is the working directory of the agent.
func grokCallActivity(name string, input json.RawMessage, dir string) (tool, detail string) {
	name, input = grokCalled(name, input)
	server, tool, ok := strings.Cut(name, grokServerSeparator)
	if !ok {
		return name, callDetail(name, input, grokDetailKeys, dir)
	}
	if server != BridgeServer && server != GatewayServer {
		tool = server + "/" + tool
	}
	return tool, callDetail(tool, input, nil, dir)
}

// grokResult is what the result of a call of grok holds of a failure, by the
// tool of the call.
type grokResult struct {
	// ExitCode and Text are those of a command of the shell.
	ExitCode int    `json:"exit_code"`
	Text     string `json:"output_for_prompt"`
	// Output is that of a tool of an MCP server.
	Output struct {
		Error string `json:"Error"`
	} `json:"output"`
	FileNotFound   string `json:"FileNotFound"`
	NoMatchesFound struct {
		Message string `json:"message"`
	} `json:"NoMatchesFound"`
}

// grokFailure returns why the call of block, a tool_result, failed, and whether
// it did. The content is the JSON of the result as a text.
func grokFailure(block claudeBlock) (string, bool) {
	var content string
	if json.Unmarshal(block.Content, &content) != nil {
		return claudeFailure(block.Content), block.IsError
	}
	reason, failed := grokFailureReason([]byte(content))
	return reason, failed || block.IsError
}

// grokFailureReason returns why the call with the result content failed, and
// whether content tells that it did: a command that failed is no error of its
// call. The content is blocks for a call that was refused, and the JSON of the
// tool for another.
func grokFailureReason(content []byte) (reason string, failed bool) {
	var refused []struct {
		Content struct {
			Text string `json:"text"`
		} `json:"content"`
	}
	if json.Unmarshal(content, &refused) == nil && len(refused) > 0 {
		return refused[0].Content.Text, false
	}
	// A field of another type stays at its zero value.
	var result grokResult
	_ = json.Unmarshal(content, &result)
	failed = result.ExitCode != 0
	if text := cmp.Or(result.Text, result.Output.Error, result.FileNotFound, result.NoMatchesFound.Message); text != "" {
		return strings.TrimSpace(text), failed
	}
	return string(content), failed
}
