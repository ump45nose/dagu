// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

package agentcli

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

// The live progress of grok in harness.run reads the stream of
// `grok --output-format stream-json`. Unlike that of agent.run, it leaves out
// what a subagent writes, as the reply of the CLI does.

// grokLiveEvent is one line of the stream.
type grokLiveEvent struct {
	claudeEvent
	// CallID and Call are those of an event tool_call, which starts or
	// completes a call.
	CallID string       `json:"call_id"`
	Call   grokLiveCall `json:"tool_call"`
}

// grokLiveCall is a call of the shell, of the tool that reads a file, or of
// another tool.
type grokLiveCall struct {
	Shell *struct {
		Args   json.RawMessage `json:"args"`
		Result struct {
			Failure *struct {
				ExitCode int    `json:"exitCode"`
				Signal   string `json:"signal"`
				Output   string `json:"stdout"`
			} `json:"failure"`
			// SpawnError is the error of a command that did not run.
			SpawnError *struct {
				Text string `json:"error"`
			} `json:"spawnError"`
		} `json:"result"`
	} `json:"shellToolCall"`
	Read *struct {
		Args struct {
			Path string `json:"path"`
		} `json:"args"`
		Result struct {
			Error *struct {
				Text string `json:"errorMessage"`
			} `json:"error"`
		} `json:"result"`
	} `json:"readToolCall"`
	Function *struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
		Result    struct {
			Error json.RawMessage `json:"error"`
		} `json:"result"`
	} `json:"function"`
}

// activity returns the tool that c calls, and what the call does. dir is the
// working directory of the agent.
func (c *grokLiveCall) activity(dir string) (tool, detail string) {
	switch {
	case c.Shell != nil:
		return grokCallActivity(grokShellToolLong, c.Shell.Args, dir)
	case c.Read != nil:
		return grokReadTool, pathBelow(dir, c.Read.Args.Path)
	case c.Function != nil:
		return grokCallActivity(c.Function.Name, json.RawMessage(c.Function.Arguments), dir)
	}
	return "", ""
}

// failure returns why c, a completed call, failed, and whether it did.
func (c *grokLiveCall) failure() (string, bool) {
	switch {
	case c.Shell != nil && c.Shell.Result.SpawnError != nil:
		return c.Shell.Result.SpawnError.Text, true
	case c.Shell != nil && c.Shell.Result.Failure != nil:
		failure := c.Shell.Result.Failure
		if failure.Signal != "" {
			return failure.Signal + "\n" + failure.Output, true
		}
		return fmt.Sprintf("Exit code %d\n%s", failure.ExitCode, failure.Output), true
	case c.Read != nil && c.Read.Result.Error != nil:
		return c.Read.Result.Error.Text, true
	case c.Function != nil && len(c.Function.Result.Error) > 0:
		reason, _ := grokFailureReason(c.Function.Result.Error)
		return reason, true
	}
	return "", false
}

// grokLiveActivities is the Activities of grok in harness.run.
func grokLiveActivities() func(line []byte) []Activity {
	// The names of the calls that have no result yet, by their ID.
	calls := map[string]string{}
	// The working directory of the agent, and its latest message, which ends
	// its reply once the run has a result.
	dir, message := "", ""
	return func(line []byte) []Activity {
		event, ok := parseEvent[grokLiveEvent](line)
		if !ok {
			return nil
		}
		var activities []Activity
		switch event.Type {
		case "system":
			if event.startsGrok() {
				dir = event.CWD
			}
		case "assistant":
			message = event.text()
			activities = append(activities, Activity{Kind: ActivityMessage, Text: message})
		case "retry":
			activities = append(activities, Activity{Kind: ActivityNotice, Text: fmt.Sprintf("Model request failed: retry %d", event.Attempt)})
		case "tool_call":
			if event.Subtype == "started" {
				tool, detail := event.Call.activity(dir)
				calls[event.CallID] = tool
				activities = append(activities, Activity{Kind: ActivityCall, Tool: tool, Text: detail})
				break
			}
			tool := calls[event.CallID]
			delete(calls, event.CallID)
			if reason, failed := event.Call.failure(); failed && tool != "" {
				activities = append(activities, Activity{Kind: ActivityCallFailed, Tool: tool, Text: reason})
			}
		case "result":
			activities = append(activities, Activity{Kind: ActivityReply, Text: message})
		}
		return activities
	}
}

// text returns the text of e, a message of the agent.
func (e *grokLiveEvent) text() string {
	var text strings.Builder
	for _, block := range claudeBlocks(e.Message.Content) {
		text.WriteString(block.Text)
	}
	return text.String()
}

// grokText is the Text of grok: each message of the agent as a paragraph, and
// a line end, as grok writes them without --output-format. The last event
// repeats the messages with nothing between them, and replaces them when one of
// them is lost.
func grokText(stdout io.Reader, w io.Writer) error {
	var paragraphs, messages strings.Builder
	var result *string
	// What follows the first event can be an event of any type.
	streaming, lost := false, false
	return writeReply(stdout, w, func(line []byte) bool {
		event, ok := parseEvent[grokLiveEvent](line)
		if !ok || event.Type == "" || !streaming && !event.startsGrok() {
			return false
		}
		streaming = true
		switch event.Type {
		case "assistant":
			text := event.text()
			messages.WriteString(text)
			writeParagraph(&paragraphs, text)
			result = nil
		case "result":
			result = event.Result
		}
		return true
	}, func() { lost = true }, func() (string, bool) {
		switch {
		case result != nil && *result != messages.String():
			return *result + "\n", true
		case result != nil:
			return paragraphs.String() + "\n", true
		}
		// The run failed, or was not allowed to call a tool.
		return paragraphs.String(), paragraphs.Len() > 0 && !lost
	})
}

// writeParagraph adds text to out with an empty line between them.
func writeParagraph(out *strings.Builder, text string) {
	if out.Len() > 0 {
		before, after := out.String(), text
		ends := len(before) - len(strings.TrimRight(before, "\n")) + len(after) - len(strings.TrimLeft(after, "\n"))
		out.WriteString(strings.Repeat("\n", max(0, 2-ends)))
	}
	out.WriteString(text)
}
