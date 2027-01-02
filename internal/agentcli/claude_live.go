// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

package agentcli

import (
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"
)

// The live progress of claude reads the stream that claude_stream.go
// describes.

// claudeDetailKeys are the fields of the input of a built-in tool that tell
// what a call does. A call shows the first that its input has, or else its
// whole input.
var claudeDetailKeys = []string{"command", claudeFileKey, claudeNotebookKey, "pattern", "url", "query", "skill", "description"}

// The fields that hold the absolute path of a file.
const (
	claudeFileKey     = "file_path"
	claudeNotebookKey = "notebook_path"
)

// filePathKeys are the fields of every CLI that callDetail shows as a path from
// the working directory.
var filePathKeys = []string{claudeFileKey, claudeNotebookKey, antigravityPathKey, grokFileKey, grokDirectoryKey}

// claudeActivities is the Activities of claude.
func claudeActivities() func(line []byte) []Activity {
	// The names of the calls that have no result yet, by their ID.
	calls := map[string]string{}
	// The working directory of the agent.
	dir := ""
	return func(line []byte) []Activity {
		event, ok := parseClaudeEvent(line)
		if !ok {
			return nil
		}
		nested := event.ParentToolUseID != ""
		var activities []Activity
		switch event.Type {
		case "system":
			switch event.Subtype {
			case "init":
				dir = event.CWD
			case "api_retry":
				activities = append(activities, Activity{Kind: ActivityNotice, Text: event.retry()})
			}
		case "assistant":
			for _, block := range claudeBlocks(event.Message.Content) {
				switch {
				case block.Type == "text":
					activities = append(activities, Activity{Kind: ActivityMessage, Text: block.Text, Nested: nested})
				case block.Type == "tool_use" && block.Name != claudeStructuredOutputTool:
					name := toolLabel(block.Name)
					calls[block.ID] = name
					activities = append(activities, Activity{Kind: ActivityCall, Tool: name, Text: callDetail(block.Name, block.Input, claudeDetailKeys, dir), Nested: nested})
				}
			}
		case "user":
			for _, block := range claudeBlocks(event.Message.Content) {
				name, ok := calls[block.ToolUseID]
				if block.Type != "tool_result" || !ok {
					continue
				}
				delete(calls, block.ToolUseID)
				if block.IsError {
					activities = append(activities, Activity{Kind: ActivityCallFailed, Tool: name, Text: claudeFailure(block.Content), Nested: nested})
				}
			}
		case "result":
			activities = append(activities, Activity{Kind: ActivityReply, Text: event.reply()})
		}
		return activities
	}
}

// toolLabel returns the name under which a call of the tool name shows:
// server/tool for a tool of an MCP server.
func toolLabel(name string) string {
	if tool, ok := claudeLoopbackTool(name); ok {
		return tool
	}
	if tool, ok := strings.CutPrefix(name, "mcp__"); ok {
		return strings.Replace(tool, "__", "/", 1)
	}
	return name
}

// callDetail returns what a call of the tool name with arguments does: the
// first of keys that the arguments of a built-in tool have, or else all of
// them. It names a file below dir, the working directory, by its path from
// there.
func callDetail(name string, arguments json.RawMessage, keys []string, dir string) string {
	var input map[string]json.RawMessage
	if json.Unmarshal(arguments, &input) != nil || len(input) == 0 {
		return ""
	}
	if !strings.HasPrefix(name, "mcp__") {
		for _, key := range keys {
			var detail string
			if value, ok := input[key]; !ok || json.Unmarshal(value, &detail) != nil {
				continue
			}
			if slices.Contains(filePathKeys, key) {
				return pathBelow(dir, detail)
			}
			return detail
		}
	}
	return string(arguments)
}

// pathBelow returns the path of file from dir, or file when it is not below
// dir. Both can be paths of another system than that of Dagu.
func pathBelow(dir, file string) string {
	if rest, ok := strings.CutPrefix(file, dir); ok && dir != "" && len(rest) > 1 && strings.ContainsRune(`/\`, rune(rest[0])) {
		return rest[1:]
	}
	return file
}

// claudeFailure returns the text of content, the result of a failed call.
func claudeFailure(content json.RawMessage) string {
	var text string
	if json.Unmarshal(content, &text) != nil {
		var texts []string
		for _, block := range claudeBlocks(content) {
			texts = append(texts, block.Text)
		}
		text = strings.Join(texts, "\n")
	}
	text = strings.TrimPrefix(strings.TrimSpace(text), "<tool_use_error>")
	return strings.TrimSuffix(text, "</tool_use_error>")
}

// retry returns what the event system/api_retry e tells.
func (e *claudeEvent) retry() string {
	return retryNotice(e.ErrorStatus, e.Error, e.Attempt, e.MaxRetries, e.RetryDelayMS)
}

// retryNotice tells that the CLI sends a model request again in delayMS
// milliseconds, as the retry attempt of at most limit. The request failed with
// the HTTP status status, or 0 for none, and for reason.
func retryNotice(status int, reason string, attempt, limit int, delayMS float64) string {
	if status != 0 {
		reason = strings.TrimSpace(strconv.Itoa(status) + " " + reason)
	}
	delay := time.Duration(delayMS * float64(time.Millisecond)).Round(100 * time.Millisecond)
	return fmt.Sprintf("Model request failed (%s): retry %d of %d in %s", reason, attempt, limit, delay)
}

// reply returns the text of the result message e, or why e has none.
func (e *claudeEvent) reply() string {
	if e.Result == nil {
		return "Error: " + strings.Join(e.Errors, "\n")
	}
	return *e.Result
}

// claudeText is the Text of claude: the text of its last result message, as
// claude writes it without --output-format.
func claudeText(stdout io.Reader, w io.Writer) error {
	var result *claudeEvent
	// A stream starts with an event of the system, or with the result of a
	// start that failed. What follows can be an event of any type.
	streaming := false
	return writeReply(stdout, w, func(line []byte) bool {
		event, ok := parseClaudeEvent(line)
		if !ok || event.Type == "" || !streaming && !event.startsStream() {
			return false
		}
		streaming = true
		if event.Type == "result" {
			result = event
		}
		return true
	}, func() {}, func() (string, bool) {
		if result == nil {
			return "", false
		}
		return result.reply(), true
	})
}

// startsStream reports whether e can be the first event of a stream, and not
// the JSON of another program.
func (e *claudeEvent) startsStream() bool {
	return e.SessionID != "" && (e.Type == "system" || e.Type == "result")
}
