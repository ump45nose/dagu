// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

package agentcli

import (
	"bytes"
	"encoding/json"
	"io"
	"regexp"
	"strconv"

	"github.com/dagucloud/dagu/v3/internal/ir"
)

// The stream of the provider kimi (Spec 091, "The provider kimi"): `kimi -p
// --output-format stream-json` writes one JSON event per line.

// kimiEvent is the part of an event that Dagu reads. The stream holds the
// messages of the agent and the results of its calls, but not whether a call
// failed, nor the work of a subagent.
type kimiEvent struct {
	// Role is assistant, tool or meta. The summary of a goal has none.
	Role string `json:"role"`
	// Type is that of a line without a message.
	Type string `json:"type"`
	// Content is the text of a message, or "" for one that only calls tools.
	Content   string         `json:"content"`
	ToolCalls []kimiToolCall `json:"tool_calls"`
	// ToolCallID is the call of a result.
	ToolCallID string `json:"tool_call_id"`
	// The others are those of a model request that the CLI sends again.
	FailedAttempt int     `json:"failed_attempt"`
	MaxAttempts   int     `json:"max_attempts"`
	DelayMS       float64 `json:"delay_ms"`
	ErrorMessage  string  `json:"error_message"`
	StatusCode    int     `json:"status_code"`
}

// kimiToolCall is a call of a tool in a message.
type kimiToolCall struct {
	ID       string `json:"id"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

// kimiResumeHint is the type of the last event of a run that ended well.
const kimiResumeHint = "session.resume_hint"

// kimiStream is what Dagu takes from the events of a run so far.
type kimiStream struct {
	// reply is the text of the latest message of the agent, or "" for one
	// without a text, before the first message, and after an event that Dagu
	// could not read.
	reply string
	// pending reports that the latest message calls tools.
	pending bool
	// finished reports that the run ended well after that message.
	finished bool
	// calls are the tools of the calls, as the CLI names them, and open the IDs
	// of those without a result yet. A later call can have the ID of an earlier
	// one.
	calls []string
	open  map[string]bool
}

// read takes the next line of the stream and returns its event, whose ToolCalls
// then holds only calls that no earlier event had: the CLI lists an open call
// again, in a message without a text, when it starts after another one ended. It
// returns false for a line that is no event, such as the error of a session that
// another process holds, and for an event that Dagu cannot read.
func (s *kimiStream) read(line []byte) (*kimiEvent, bool) {
	line = bytes.TrimSpace(line)
	if len(line) == 0 || line[0] != '{' {
		return nil, false
	}
	var event kimiEvent
	if err := json.Unmarshal(line, &event); err != nil {
		s.lose()
		return nil, false
	}
	switch {
	case event.Role == "" && event.Type != "goal.summary":
		return nil, false
	case event.Role == "tool":
		delete(s.open, event.ToolCallID)
	case event.Type == kimiResumeHint:
		s.finished = true
	case event.Role == "assistant":
		s.readMessage(&event)
	}
	return &event, true
}

// readMessage takes event, a message of the agent.
func (s *kimiStream) readMessage(event *kimiEvent) {
	if s.open == nil {
		s.open = map[string]bool{}
	}
	var calls []kimiToolCall
	for _, call := range event.ToolCalls {
		if s.open[call.ID] {
			continue
		}
		s.open[call.ID] = true
		calls = append(calls, call)
		s.calls = append(s.calls, call.Function.Name)
	}
	if again := len(event.ToolCalls) > 0 && len(calls) == 0; !again {
		s.reply, s.pending, s.finished = event.Content, len(calls) > 0, false
	}
	event.ToolCalls = calls
}

// lose records an event that Dagu could not read. It can hold the reply, so no
// message before it is one.
func (s *kimiStream) lose() {
	s.reply, s.pending, s.finished = "", false, false
}

// parseKimiStream is the Read of kimi: stdout is the whole stream of an
// attempt.
func parseKimiStream(stdout io.Reader, exitCode int) (Transcript, error) {
	stream := &kimiStream{}
	if err := eachLine(stdout, func(line []byte) { stream.read(line) }, stream.lose); err != nil {
		return Transcript{}, err
	}
	return Transcript{Text: stream.reply, Calls: stream.calls, Outcome: stream.outcome(exitCode)}, nil
}

// outcome classifies an attempt that exited with exitCode. The CLI tells the
// reason of a failure only on stderr, so a failure is of the kind error until
// the relay of the attempt gives one.
func (s *kimiStream) outcome(exitCode int) Outcome {
	switch {
	case exitCode != 0:
		return Outcome{Kind: ir.AgentKindError, Reason: "exit", Detail: "the CLI exited with the code " + strconv.Itoa(exitCode)}
	case s.pending:
		return Outcome{Kind: ir.AgentKindError, Reason: "turn_failed", Detail: "the last message of the CLI only calls tools"}
	case s.reply == "":
		return Outcome{Kind: ir.AgentKindError, Reason: "no_result", Detail: "the CLI wrote no final message that Dagu could read"}
	case !s.finished:
		return Outcome{Kind: ir.AgentKindError, Reason: "turn_failed", Detail: "the CLI did not report the end of its run"}
	default:
		return Outcome{Kind: ir.AgentKindOK}
	}
}

// kimiToolCalls is the ToolCalls of kimi, whose stream lists each call that the
// model made, one that the CLI refused included.
func kimiToolCalls(t Transcript, calls []Call) []string {
	return mergeCalls(t, calls, func(call Call) []string { return []string{kimiToolName(call)} }, &kimiTools)
}

// kimiToolName returns the name that the CLI gives the tool of call.
func kimiToolName(call Call) string {
	return mcpToolPrefix(call.Server) + kimiOfferedName(call.Tool)
}

// kimiToolChars and kimiUnderscores are what the CLI replaces with one "_" in
// the name of a tool of an MCP server.
var (
	kimiToolChars   = regexp.MustCompile(`[^a-zA-Z0-9_-]`)
	kimiUnderscores = regexp.MustCompile(`_+`)
)

// kimiOfferedName is the OfferedName of kimi: the name that the CLI makes of
// name. Of two tools that it gives one name, it would offer the model one alone.
func kimiOfferedName(name string) string {
	return kimiUnderscores.ReplaceAllString(kimiToolChars.ReplaceAllString(name, "_"), "_")
}
