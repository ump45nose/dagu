// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

package agentcli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"

	"github.com/dagucloud/dagu/v3/internal/ir"
)

// The events of `agy --output-format stream-json`, one JSON object on each
// line: init, then step_update for each thing that the agent says or does,
// and result at the end. harness.run reads them for its live progress, and
// agent.run also for the result.

// antigravityStreamArgs make the CLI write its events.
var antigravityStreamArgs = []string{"--output-format", "stream-json"}

// antigravityEvent is the part of an event that Dagu reads.
type antigravityEvent struct {
	Event string `json:"event"`
	Init  *struct {
		CWD string `json:"cwd"`
	} `json:"init"`
	Step   *antigravityStep   `json:"step_update"`
	Result *antigravityResult `json:"result"`
}

// antigravityStep is a step of the agent: a text of the model, or a tool call.
type antigravityStep struct {
	// Index is the number of the step in the conversation.
	Index int `json:"step_index"`
	// Type is agent_response, tool, or subagent, among others.
	Type string `json:"step_type"`
	// State is ACTIVE for each part of a step before its end, and then DONE
	// or ERROR.
	State string `json:"state"`
	// TextDelta is a part of the text of an agent_response. The last one ends
	// with a line end that the CLI adds.
	TextDelta string `json:"text_delta"`
	// Tool is the call of a step of the type tool.
	Tool struct {
		Name       string          `json:"name"`
		Parameters json.RawMessage `json:"parameters"`
		Error      struct {
			Message string `json:"message"`
		} `json:"error"`
	} `json:"tool_info"`
	// ToolName and Subagents are those of a step of the type subagent.
	ToolName  string `json:"tool_name"`
	Subagents struct {
		Subagents []struct {
			Prompt string `json:"initial_prompt"`
		} `json:"subagents"`
	} `json:"subagent_info"`
	// Usage counts the tokens of the model request of the step, or is nil.
	// That of the result also counts the earlier turns of the conversation.
	Usage *struct {
		// InputTokens leaves out CacheReadTokens.
		InputTokens     int64 `json:"input_tokens"`
		CacheReadTokens int64 `json:"cache_read_tokens"`
		// OutputTokens includes ThinkingTokens.
		OutputTokens   int64 `json:"output_tokens"`
		ThinkingTokens int64 `json:"thinking_tokens"`
	} `json:"usage"`
}

// antigravityResult is the end of a run.
type antigravityResult struct {
	Status string `json:"status"`
	// Response holds the texts of every agent_response.
	Response string `json:"response"`
	Error    string `json:"error"`
	// Structured is the typed result of a run with --json-schema.
	Structured json.RawMessage `json:"structured_output"`
	// Denied are the calls at which the CLI ended the run, since no rule
	// decided them and nobody could.
	Denied []struct {
		Action string `json:"action"`
	} `json:"denied_actions"`
}

// The values of the fields of the events.
const (
	antigravityTextStep     = "agent_response"
	antigravityToolStep     = "tool"
	antigravitySubagentStep = "subagent"

	antigravityActive = "ACTIVE"
	antigravityDone   = "DONE"
	antigravityFailed = "ERROR"

	antigravitySuccess = "SUCCESS"
)

// parseAntigravityEvent reads one line of the stream. It reports false for a
// line that is no event.
func parseAntigravityEvent(line []byte) (*antigravityEvent, bool) {
	var event antigravityEvent
	if json.Unmarshal(line, &event) != nil || event.Event == "" {
		return nil, false
	}
	return &event, true
}

// antigravityAnswer collects the text of the latest agent_response.
type antigravityAnswer struct {
	text strings.Builder
	// index is the Index of the step of the text, and open tells that the text
	// waits for its last part.
	index int
	open  bool
}

// read adds the part of the text in step. A part of another step, or one after
// the last part, starts another text.
func (a *antigravityAnswer) read(step *antigravityStep) {
	if !a.open || step.Index != a.index {
		a.text.Reset()
	}
	a.text.WriteString(step.TextDelta)
	a.index, a.open = step.Index, step.State == antigravityActive
}

func (a *antigravityAnswer) String() string { return strings.TrimSuffix(a.text.String(), "\n") }

// antigravityCalls holds the Index of each step of the type tool that was read.
type antigravityCalls map[int]bool

// starts reports whether step is the first event of its call, which is the end
// of the call when the line of its start was lost.
func (c antigravityCalls) starts(step *antigravityStep) bool {
	started := c[step.Index]
	c[step.Index] = true
	return !started
}

// antigravityStream is what Dagu takes from the events of an attempt.
type antigravityStream struct {
	answer antigravityAnswer
	// unread tells that a line was lost, which may have held a part of the
	// answer.
	unread bool
	// calls are the tool calls, and toolCalls their names, as tool_calls names
	// them.
	calls     antigravityCalls
	toolCalls []string
	usage     ir.ModelUsage
	// result is the event result, or nil when the CLI wrote none.
	result *antigravityResult
}

// parseAntigravityStream is the Read of antigravity.
func parseAntigravityStream(stdout io.Reader, exitCode int) (Transcript, error) {
	stream := antigravityStream{calls: antigravityCalls{}}
	if err := eachLine(stdout, stream.readLine, func() { stream.unread = true }); err != nil {
		return Transcript{}, err
	}
	transcript := Transcript{
		Text: stream.answer.String(), Calls: stream.toolCalls, Outcome: stream.outcome(exitCode),
		// The CLI takes the end of a stream that was cut for the end of the
		// answer.
		RelayConfirms: true,
	}
	if stream.result != nil {
		transcript.Structured = stream.result.Structured
	}
	if stream.usage.Calls > 0 {
		transcript.Usage = &stream.usage
	}
	return transcript, nil
}

func (s *antigravityStream) readLine(line []byte) {
	event, ok := parseAntigravityEvent(line)
	if !ok {
		s.unread = s.unread || len(bytes.TrimSpace(line)) > 0
		return
	}
	// Only a result after the last step ends the run.
	s.result = event.Result
	step := event.Step
	if step == nil {
		return
	}
	switch step.Type {
	case antigravityTextStep:
		s.answer.read(step)
	case antigravityToolStep:
		if s.calls.starts(step) {
			s.toolCalls = append(s.toolCalls, antigravityToolName(step.Tool.Name))
		}
	}
	if used := step.Usage; used != nil && step.State != antigravityActive {
		s.usage.Add(ir.ModelUsage{
			Calls: 1, InputTokens: used.InputTokens + used.CacheReadTokens, CachedInputTokens: used.CacheReadTokens,
			OutputTokens: used.OutputTokens, ReasoningTokens: used.ThinkingTokens,
		})
	}
}

// antigravityStatus finds the HTTP status in the error of a model request that
// failed: "agent executor error: generating and executing: Error 401, Message:
// ..." with a key, and "UNAUTHENTICATED (code 401): ..." with a sign-in. Any
// other error can have such words in a name of the user, such as that of a
// model.
var antigravityStatus = regexp.MustCompile(`^(?:agent executor error: generating and executing: Error |(?:[A-Z_]+|request failed) \(code )(\d{3})\b`)

// antigravityNoSignIn starts the error of a run with no sign-in and no key.
const antigravityNoSignIn = "authentication failed"

// outcome classifies an attempt that exited with exitCode (Spec 091,
// "Failure kinds").
func (s *antigravityStream) outcome(exitCode int) Outcome {
	result := s.result
	if result == nil {
		if exitCode != 0 {
			return Outcome{Kind: ir.AgentKindError, Reason: reasonExit, Detail: fmt.Sprintf("the CLI exited with the code %d and wrote no result", exitCode)}
		}
		return Outcome{Kind: ir.AgentKindError, Reason: "no_result", Detail: "the CLI wrote no result"}
	}
	if result.Status != antigravitySuccess {
		kind := antigravityKind(result.Error)
		if kind != ir.AgentKindError {
			return Outcome{Kind: kind, Reason: string(kind), Detail: "the CLI ended with " + string(kind)}
		}
		return Outcome{Kind: kind, Reason: "turn_failed", Detail: fmt.Sprintf("the CLI did not finish its answer and exited with the code %d", exitCode)}
	}
	switch {
	case len(result.Denied) > 0 && result.Denied[0].Action == "command":
		return Outcome{Kind: ir.AgentKindError, Reason: "turn_failed",
			Detail: `the agent ran a command that is only the first words of a pattern of tools.builtin.shell.allow, as "git" is of "git status", and the CLI ends its work at such a command; tell the agent in system which commands it can run`}
	case len(result.Denied) > 0:
		return Outcome{Kind: ir.AgentKindError, Reason: "turn_failed",
			Detail: fmt.Sprintf("the agent called a tool that needs an approval (%s), and the CLI ends its work there", result.Denied[0].Action)}
	case exitCode != 0:
		return Outcome{Kind: ir.AgentKindError, Reason: reasonExit, Detail: fmt.Sprintf("the CLI reported success and exited with the code %d", exitCode)}
	case s.unread:
		return Outcome{Kind: ir.AgentKindError, Reason: "no_result", Detail: "the CLI wrote a line that Dagu could not read, which may have held a part of the answer"}
	case s.answer.open:
		return Outcome{Kind: ir.AgentKindError, Reason: "no_result", Detail: "the CLI did not end its last message"}
	}
	return Outcome{Kind: ir.AgentKindOK}
}

// antigravityKind returns the failure kind that message, the error of a run,
// tells.
func antigravityKind(message string) ir.AgentFailureKind {
	if strings.HasPrefix(message, antigravityNoSignIn) {
		return ir.AgentKindAuthRequired
	}
	if status := antigravityStatus.FindStringSubmatch(message); status != nil {
		switch status[1] {
		case "401":
			return ir.AgentKindAuthRequired
		case "429":
			return ir.AgentKindRateLimited
		}
	}
	return ir.AgentKindError
}

// antigravityToolName returns the name in tool_calls of a call of the tool
// that the CLI names name: a built-in tool by its tool of Spec 090, and a tool
// of a loopback MCP server by its name there.
func antigravityToolName(name string) string {
	if builtin, ok := antigravityCallNames[name]; ok {
		return builtin
	}
	if tool, ok := geminiLoopbackTool(name); ok {
		return tool
	}
	return name
}

// antigravityPathKey is the parameter of a built-in tool that holds the
// absolute path of a file.
const antigravityPathKey = "Path"

// antigravityDetailKeys are the parameters of a built-in tool that tell what a
// call does.
var antigravityDetailKeys = []string{"CommandLine", antigravityPathKey, "Query", "Url"}

// antigravityCallDetail returns what the call of step does, in the working
// directory dir. A tool of an MCP server can have parameters of the same names,
// so its call shows all of them.
func antigravityCallDetail(step *antigravityStep, dir string) string {
	keys := antigravityDetailKeys
	if strings.HasPrefix(step.Tool.Name, "mcp_") {
		keys = nil
	}
	return callDetail(step.Tool.Name, step.Tool.Parameters, keys, dir)
}

// antigravityActivities is the Activities of antigravity. The CLI reports
// nothing that a subagent says or does.
func antigravityActivities() func(line []byte) []Activity {
	var answer antigravityAnswer
	calls, dir := antigravityCalls{}, ""
	return func(line []byte) []Activity {
		event, ok := parseAntigravityEvent(line)
		switch {
		case !ok:
			return nil
		case event.Init != nil:
			dir = event.Init.CWD
			return nil
		case event.Result != nil:
			// The reply of a run holds all its texts, and the last one shows
			// only there.
			return []Activity{{Kind: ActivityReply, Text: answer.String()}}
		case event.Step == nil:
			return nil
		}
		step := event.Step
		switch {
		case step.Type == antigravityTextStep:
			answer.read(step)
			if text := answer.String(); step.State == antigravityDone && text != "" {
				return []Activity{{Kind: ActivityMessage, Text: text}}
			}
		case step.Type == antigravityToolStep:
			name := step.Tool.Name
			if tool, ok := geminiLoopbackTool(name); ok {
				name = tool
			}
			var shown []Activity
			if calls.starts(step) {
				shown = append(shown, Activity{Kind: ActivityCall, Tool: name, Text: antigravityCallDetail(step, dir)})
			}
			if step.State == antigravityFailed {
				shown = append(shown, Activity{Kind: ActivityCallFailed, Tool: name, Text: step.Tool.Error.Message})
			}
			return shown
		case step.Type == antigravitySubagentStep && step.State == antigravityActive:
			var calls []Activity
			for _, subagent := range step.Subagents.Subagents {
				calls = append(calls, Activity{Kind: ActivityCall, Tool: step.ToolName, Text: subagent.Prompt})
			}
			return calls
		}
		return nil
	}
}

// antigravityText is the Text of antigravity: the response of the result, which
// is what the CLI writes without its events. Once the events began, each line is
// one, and the result ends them.
func antigravityText(stdout io.Reader, w io.Writer) error {
	stream := antigravityStream{calls: antigravityCalls{}}
	streaming := false
	err := writeReply(stdout, w, func(line []byte) bool {
		if !streaming {
			// A stream starts with the event init, or with the result of a start
			// that failed.
			event, ok := parseAntigravityEvent(line)
			if streaming = ok && (event.Init != nil || event.Result != nil); !streaming {
				return false
			}
		}
		stream.readLine(line)
		return true
	}, func() { stream.result = nil }, func() (string, bool) {
		if stream.result == nil {
			return "", false
		}
		return stream.result.Response, stream.result.Response != ""
	})
	switch {
	case err != nil || !streaming:
		return err
	case stream.unread:
		return errors.New("the CLI wrote a line among its events that is none")
	case stream.result == nil:
		return errors.New("the CLI did not end with a result")
	}
	return nil
}

// antigravityTelemetryEnviron sends the log events of the CLI to endpoint, in
// place of an exporter of the operator.
func antigravityTelemetryEnviron(endpoint string) []string {
	return []string{
		"ANTIGRAVITY_OTEL_ENABLED=true",
		"ANTIGRAVITY_OTEL_LOGS_EXPORTER=otlp",
		"ANTIGRAVITY_OTEL_EXPORTER_OTLP_LOGS_PROTOCOL=http/json",
		"ANTIGRAVITY_OTEL_EXPORTER_OTLP_LOGS_COMPRESSION=none",
		"ANTIGRAVITY_OTEL_EXPORTER_OTLP_LOGS_ENDPOINT=" + endpoint,
	}
}

// antigravityRequestUsage reads the event antigravity.gen_ai.usage, which the
// CLI exports for each model request, also of a subagent. Its input_tokens
// leaves out the tokens that the cache read and wrote.
func antigravityRequestUsage(event TelemetryEvent) (ir.ModelUsage, bool) {
	if event.Name != "antigravity.gen_ai.usage" {
		return ir.ModelUsage{}, false
	}
	read, written := event.Tokens("gen_ai.usage.cache_read.input_tokens"), event.Tokens("gen_ai.usage.cache_creation.input_tokens")
	return ir.ModelUsage{
		Model: event.Attrs["gen_ai.response.model"], Calls: 1,
		InputTokens: event.Tokens("gen_ai.usage.input_tokens") + read + written, CachedInputTokens: read, CacheWriteTokens: written,
		OutputTokens: event.Tokens("gen_ai.usage.output_tokens"),
	}, true
}
