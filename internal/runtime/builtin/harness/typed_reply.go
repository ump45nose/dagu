// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/google/jsonschema-go/jsonschema"

	"github.com/dagucloud/dagu/v3/internal/agentcli"
	"github.com/dagucloud/dagu/v3/internal/cmn/fileutil"
	"github.com/dagucloud/dagu/v3/internal/cmn/jsonutil"
	"github.com/dagucloud/dagu/v3/internal/ir"
	"github.com/dagucloud/dagu/v3/internal/runtime"
	"github.com/dagucloud/dagu/v3/internal/runtime/builtin/internal/agentstep"
)

const (
	schemaPromptFormat = "%s\n\n## Reply Format\n\n" +
		"Your final reply must be only one JSON value that matches this JSON Schema, with no other text and no code fence:\n\n%s"

	// correctionFormat holds the rejected reply and not the task, whose
	// effects a second run would repeat.
	correctionFormat = "The reply below was rejected: %v.\n" +
		"Write it again as only one JSON value that matches the JSON Schema, with no other text and no code fence. " +
		"The task is done: do not repeat it, change anything, or use tools.\n\n" +
		"## JSON Schema\n\n%s\n\n## Reply\n\n%s"

	// maxTypedReplySize is the largest reply, in bytes, that is read as JSON.
	maxTypedReplySize = 1 << 20
	// maxCorrectedReplySize is the largest reply, in bytes, that a correction
	// sends back. Some CLIs take their prompt as an argument, whose size the
	// system limits.
	maxCorrectedReplySize = 64 << 10
)

var (
	// jsonOptions are the options of agent CLIs that replace the text of
	// the reply on stdout with a JSON form of the CLI, in lower case with
	// no "-" or "_".
	jsonOptions = []string{"json", "jsonschema", "outputschema"}
	// formatOptions are the options whose value chooses the form of the
	// stdout of the CLI, in lower case with no "-" or "_". Only they get
	// a JSON value: any other value, such as a provider whose name is
	// json, leaves the text of the reply as it is.
	formatOptions = []string{"format", "outputformat"}
	// jsonFormats are the values of formatOptions that choose JSON.
	jsonFormats = []string{"json", "jsonl", "stream-json"}
)

// typedReply asks the CLI of an attempt for a reply that matches the
// output_schema of the step, and checks the reply.
type typedReply struct {
	schema   string
	resolved *jsonschema.Resolved
}

// newTypedReply returns the typedReply of an attempt of cfg, or nil when the
// step has no output_schema or the CLI writes its own JSON to stdout, which
// the schema then describes.
func (e *harnessExecutor) newTypedReply(cfg providerConfig) (*typedReply, error) {
	if !e.step.HasOutputSchema() || cfg.writesJSON() {
		return nil, nil
	}
	return e.stepTypedReply()
}

// stepTypedReply returns the typedReply of the output_schema of the step.
func (e *harnessExecutor) stepTypedReply() (*typedReply, error) {
	schema, err := jsonutil.MarshalUnescaped(e.step.OutputSchema)
	if err != nil {
		return nil, fmt.Errorf("harness: failed to marshal output_schema: %w", err)
	}
	resolved, err := agentstep.ResolveSchema(e.step.OutputSchema)
	if err != nil {
		return nil, fmt.Errorf("harness: %w", err)
	}
	return &typedReply{schema: strings.TrimSpace(string(schema)), resolved: resolved}, nil
}

// writesJSON reports whether an option of the attempt makes its CLI write
// JSON of its own form to stdout.
func (cfg providerConfig) writesJSON() bool {
	for key, value := range cfg.flags {
		if value == false {
			continue
		}
		if flagWritesJSON(key, value) {
			return true
		}
	}
	withArgs, _ := cfg.flags[ir.HarnessArgsKey].([]string)
	args := slices.Concat(cfg.args, withArgs)
	if cfg.definition != nil {
		args = slices.Concat(cfg.definition.PrefixArgs, args)
	}
	return argsWriteJSON(args)
}

// flagWritesJSON reports whether key with value, a key and value of an
// attempt, makes its CLI write JSON of its own form. A key that carries its
// value after an "=", as output-format=json, is checked by that value.
func flagWritesJSON(key string, value any) bool {
	option, inline, hasInline := strings.Cut(strings.TrimLeft(strings.TrimSpace(key), "-"), "=")
	name := optionName(option)
	if slices.Contains(jsonOptions, name) {
		return true
	}
	if !slices.Contains(formatOptions, name) {
		return false
	}
	if hasInline {
		return slices.Contains(jsonFormats, inline)
	}
	text, ok := value.(string)
	return ok && slices.Contains(jsonFormats, text)
}

// argsWriteJSON reports whether args hold an option that makes a CLI write
// JSON of its own form. A bare value does not: it is no option, and only the
// value of a format option is a format.
func argsWriteJSON(args []string) bool {
	for i := range args {
		arg := args[i]
		if arg == "--" {
			break
		}
		if len(arg) < 2 || arg[0] != '-' {
			continue
		}
		option, value, hasValue := strings.Cut(strings.TrimLeft(arg, "-"), "=")
		name := optionName(option)
		if slices.Contains(jsonOptions, name) {
			return true
		}
		if !slices.Contains(formatOptions, name) {
			continue
		}
		if hasValue {
			if slices.Contains(jsonFormats, value) {
				return true
			}
		} else if i+1 < len(args) && slices.Contains(jsonFormats, args[i+1]) {
			return true
		}
	}
	return false
}

// optionName returns the name of the option that option names, in lower case
// with no "-" or "_".
func optionName(option string) string {
	return strings.NewReplacer("-", "", "_", "").Replace(strings.ToLower(option))
}

// prompt returns task with the format of the reply after it.
func (r *typedReply) prompt(task string) string {
	return fmt.Sprintf(schemaPromptFormat, task, r.schema)
}

// correction returns the prompt of the correction of reply, rejected for
// reason.
func (r *typedReply) correction(reply string, reason error) string {
	return fmt.Sprintf(correctionFormat, reason, r.schema, reply)
}

// check returns the JSON of reply, without a code fence or a think block
// around it, or why the reply cannot be used.
func (r *typedReply) check(reply string) (string, error) {
	answer, ok := agentstep.JSONAnswer(reply)
	if !ok {
		return "", errors.New("it is not one JSON value")
	}
	var value any
	if err := json.Unmarshal(answer, &value); err != nil {
		return "", err
	}
	if err := r.resolved.Validate(value); err != nil {
		return "", fmt.Errorf("it does not match the schema: %w", err)
	}
	return string(answer), nil
}

// typeReply returns stdout, the reply of a successful attempt of cfg, as
// JSON that matches the output_schema. A reply that does not match gets one
// correction, which runs the CLI again on the reply alone. When that gives no
// match either, typeReply returns stdout as it is, which the check of
// output_schema then refuses. It fails only when the step stops.
func (e *harnessExecutor) typeReply(ctx context.Context, cfg providerConfig, stdout *os.File) (*os.File, error) {
	reply, ok := readReply(ctx, stdout)
	if !ok {
		return stdout, nil
	}
	answer, reason := e.typed.check(reply)
	if reason != nil {
		if len(reply) > maxCorrectedReplySize {
			return stdout, nil
		}
		_, _ = fmt.Fprintf(e.stderrWriter(), "harness: the reply of %s does not match output_schema: %v; asking for a correction\n", cfg.name, reason)
		var err error
		if answer, err = e.correctReply(ctx, cfg, reply, reason); err != nil {
			if ctx.Err() != nil || e.isStopRequested() {
				_ = cleanupStdoutSpool(stdout)
				return nil, err
			}
			_, _ = fmt.Fprintf(e.stderrWriter(), "harness: the correction of %s gave no usable reply: %v\n", cfg.name, err)
			return stdout, nil
		}
	}
	if answer == strings.TrimSpace(reply) {
		return stdout, nil
	}
	typed, err := newStdoutSpool()
	if err != nil {
		return stdout, nil
	}
	if _, err = io.WriteString(typed, answer+"\n"); err == nil {
		_, err = typed.Seek(0, io.SeekStart)
	}
	if err != nil {
		_ = cleanupStdoutSpool(typed)
		return stdout, nil
	}
	_ = cleanupStdoutSpool(stdout)
	return typed, nil
}

// correctReply runs the CLI of cfg once more to write reply, rejected for
// reason, as JSON that matches the output_schema.
func (e *harnessExecutor) correctReply(ctx context.Context, cfg providerConfig, reply string, reason error) (string, error) {
	// The prompt can become an argument of the CLI, which any user of the host
	// can read. The reason can quote the reply.
	e.correction = newStepMasker(ctx, nil).MaskString(e.typed.correction(reply, reason))
	defer func() { e.correction = "" }()
	// The session of a managed server holds the finished task.
	cfg.mode = agentcli.ManagedMode{}
	stdout, err := e.runOnce(ctx, cfg)
	defer func() { _ = cleanupStdoutSpool(stdout) }()
	if err != nil {
		return "", err
	}
	corrected, ok := readReply(ctx, stdout)
	if !ok {
		return "", errors.New("it is empty or too large")
	}
	return e.typed.check(corrected)
}

// readReply returns the text of stdout, or false when it is empty or too
// large to be read as JSON.
func readReply(ctx context.Context, stdout *os.File) (string, bool) {
	if stdout == nil {
		return "", false
	}
	info, err := stdout.Stat()
	if err != nil || info.Size() == 0 || info.Size() > maxTypedReplySize {
		return "", false
	}
	data := make([]byte, info.Size())
	if _, err := stdout.ReadAt(data, 0); err != nil && !errors.Is(err, io.EOF) {
		return "", false
	}
	return fileutil.DecodeString(runtime.GetEnv(ctx).LogEncodingCharset, data), true
}
