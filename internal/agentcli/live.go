// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

package agentcli

import (
	"bufio"
	"fmt"
	"io"
	"strings"
)

// Live is how harness.run shows what the agent of a CLI does while it works
// (Spec 067, "Live progress"). With Args, the CLI writes its events to
// stdout, one JSON object on each line, in place of the text of its reply.
type Live struct {
	// Args make the CLI write its events.
	Args []string
	// Format names the options with which a step itself chooses the form of
	// the stdout of the CLI, as Refusal names options.
	Format Refusal
	// Activities returns the reader of the events of one attempt. The reader
	// gets each line of stdout in order, without its line end, and returns
	// what the line tells of the agent.
	Activities func() func(line []byte) []Activity
	// Text copies stdout, the output of a CLI with Args, to w with the text of
	// the reply in place of the events. A line that is no event stays as it
	// is, so the output of a CLI that ignores Args does not change.
	Text func(stdout io.Reader, w io.Writer) error
	// Required tells that the CLI without Args writes more than its reply to
	// stdout. An attempt then gets Args also in a container, where Dagu shows
	// no progress.
	Required bool
}

// Applies reports whether an attempt with options gets Args. It is false for
// a nil l, and for an attempt that chooses the form of its stdout.
func (l *Live) Applies(options map[string]any) bool {
	switch {
	case l == nil:
		return false
	case l.Required:
		// Without Args, stdout is not the reply alone. So only an option that
		// reaches the CLI keeps them out, and a short one does not.
		for _, arg := range (Invocation{}).Flags(options) {
			if arg == "--" {
				break
			}
			if strings.HasPrefix(arg, "--") && l.Format.refuses(arg) {
				return false
			}
		}
		return true
	}
	return !l.Format.In(options)
}

// writeReply copies stdout to w without its events, and then the reply, with a
// line end when it has none. isEvent gets each line in order, and lost is called
// for one over maxStreamLine. reply returns the reply once stdout ended, or
// false when the events hold none, which is an error after a lost line.
func writeReply(stdout io.Reader, w io.Writer, isEvent func(line []byte) bool, lost func(), reply func() (string, bool)) error {
	out := bufio.NewWriter(w)
	// The line end of a plain line comes with the next line, since the last
	// line can have none, and unended tells that a text waits for one.
	lineEnd, unended := "", false
	dropped := false
	err := eachLine(stdout, func(line []byte) {
		_, _ = out.WriteString(lineEnd)
		lineEnd, unended = "", false
		if isEvent(line) {
			return
		}
		_, _ = out.Write(line)
		lineEnd, unended = "\n", len(line) > 0
	}, func() {
		dropped = true
		lost()
	})
	if err != nil {
		return err
	}
	if text, ok := reply(); ok {
		if unended {
			_, _ = out.WriteString(lineEnd)
		}
		_, _ = out.WriteString(text)
		if !strings.HasSuffix(text, "\n") {
			_ = out.WriteByte('\n')
		}
	} else if dropped {
		return fmt.Errorf("a line is over the limit of %d MiB", maxStreamLine>>20)
	}
	return out.Flush()
}

// Activity is one thing that the agent of a CLI said or did.
type Activity struct {
	Kind ActivityKind
	// Tool is the name of the tool of a call, and "" for a text.
	Tool string
	// Text is what the agent said, what a call does, such as its command, why
	// a call failed, or the notice.
	Text string
	// Nested tells that a subagent of the agent said or did it.
	Nested bool
}

// ActivityKind is the kind of an Activity.
type ActivityKind int

const (
	// ActivityMessage is a text of the agent.
	ActivityMessage ActivityKind = iota
	// ActivityCall is a call of a tool.
	ActivityCall
	// ActivityCallFailed is the failure of an earlier call.
	ActivityCallFailed
	// ActivityNotice is something that the CLI tells of its own work, such as
	// a model request that it sends again.
	ActivityNotice
	// ActivityReply is the reply, with which the agent ends. It can repeat the
	// last message.
	ActivityReply
)
