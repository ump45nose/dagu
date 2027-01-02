// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

package agentcli

import (
	"encoding/json"
	"io"
)

// kimiDetailKeys are the fields of the arguments of a built-in tool that tell
// what a call does.
var kimiDetailKeys = []string{"command", "pattern", "url", "skill", "path", "description"}

// kimiActivities is the Activities of kimi. The latest message of the agent is
// its reply once the CLI tells how to resume the session.
func kimiActivities() func(line []byte) []Activity {
	stream := &kimiStream{}
	return func(line []byte) []Activity {
		event, ok := stream.read(line)
		if !ok {
			return nil
		}
		switch event.Type {
		case "turn.step.retrying":
			return []Activity{{Kind: ActivityNotice, Text: retryNotice(event.StatusCode, event.ErrorMessage, event.FailedAttempt, event.MaxAttempts-1, event.DelayMS)}}
		case kimiResumeHint:
			return []Activity{{Kind: ActivityReply, Text: stream.reply}}
		}
		if event.Role != "assistant" {
			return nil
		}
		var activities []Activity
		if event.Content != "" {
			activities = append(activities, Activity{Kind: ActivityMessage, Text: event.Content})
		}
		for _, call := range event.ToolCalls {
			name, arguments := call.Function.Name, json.RawMessage(call.Function.Arguments)
			activities = append(activities, Activity{Kind: ActivityCall, Tool: toolLabel(name), Text: callDetail(name, arguments, kimiDetailKeys, "")})
		}
		return activities
	}
}

// kimiText is the Text of kimi: the text of the last message of the agent. When
// that message only calls tools, or Dagu could not read an event after it, the run
// has no reply, since an earlier message tells progress.
func kimiText(stdout io.Reader, w io.Writer) error {
	stream := &kimiStream{}
	return writeReply(stdout, w, func(line []byte) bool {
		_, ok := stream.read(line)
		return ok
	}, stream.lose, func() (string, bool) { return stream.reply, stream.reply != "" })
}
