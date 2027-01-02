// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

package agentcli

import (
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The names are those that grok 1.0.122 made in directories with these paths.
func TestGrokConversationPlace(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("the paths are those of a Unix system")
	}
	const (
		base    = "/private/tmp/claude-501/s/437384735574/scratchpad/a4/runs/n"
		encoded = "%2Fprivate%2Ftmp%2Fclaude-501%2Fs%2F437384735574%2Fscratchpad%2Fa4%2Fruns%2Fn%2F"
		long    = base + "/開発プロジェクト/機能追加/テスト環境/ソース/"
	)
	longest := strings.Repeat("a", 255-len(encoded))
	conv := registry["grok"].Conversation
	for dir, folder := range map[string]string{
		base + "/a b!~*'()é+&":                           encoded + "a%20b%21~%2A%27%28%29%C3%A9%2B%26",
		base + "/" + longest:                             encoded + longest,
		base + "/" + longest + "a":                       strings.Repeat("a", 40) + "-a96c0c83e555b2c1",
		long + "main-branch Ä":                           "main-branch-8828ef555fc8f302",
		long + "作業":                                      "workspace-916a036da7d690fd",
		long + "-İK_Foo.Bar-" + strings.Repeat("x-", 30): "i-k-foo-bar-" + strings.Repeat("x-", 14) + "-ec4285f5f6a11815",
	} {
		place, err := conv.Place([]string{"GROK_HOME=/home/.grok"}, dir)
		require.NoError(t, err)
		assert.Equal(t, Placement{Dir: filepath.Join("/home/.grok/sessions", folder)}, place, dir)
	}
	place, err := conv.Place([]string{"HOME=/home"}, "/srv")
	require.NoError(t, err)
	assert.Equal(t, "/home/.grok/sessions/%2Fsrv", place.Dir)
}

// The sessions of the subagents, at any depth, belong to the conversation. The
// other sessions of the working directory, and its list of prompts, do not, also
// when a file of the conversation names such a session.
func TestGrokConversationFiles(t *testing.T) {
	t.Parallel()
	const (
		id    = "6cf96eb0-d436-58d8-a8d8-e9142c5d348f"
		child = "01a2d713-8f85-75b2-ba8e-d3500df70e9a"
		grand = "01a2d713-9629-7d01-a681-a6981c7f922e"
		other = "0b5d8c1e-7f2a-4c3b-9d4e-5f6a7b8c9d0e"
		named = "3c1f0a52-94d6-4b0e-8a57-2d6f1e0b7c94"
	)
	file := &fstest.MapFile{Data: []byte("{}")}
	start := func(id string) *fstest.MapFile {
		return &fstest.MapFile{Data: []byte(`{"attempt_id":"` + id + `"}`)}
	}
	fsys := fstest.MapFS{
		id + "/chat_history.jsonl":                   file,
		id + "/summary.json.lock":                    file,
		id + "/terminal/call_1.log":                  file,
		id + "/subagents/" + child + "/meta.json":    start("at1.a"),
		id + "/subagents/" + named + "/meta.json":    start("at1.c"),
		id + "/subagents/" + other + "/meta.json":    file,
		id + "/subagents/notes/meta.json":            file,
		child + "/summary.json":                      start("at1.a"),
		child + "/subagents/" + grand + "/meta.json": start("at1.b"),
		child + "/subagents/" + id + "/meta.json":    file,
		grand + "/summary.json":                      start("at1.b"),
		named + "/summary.json":                      start("at1.d"),
		other + "/summary.json":                      file,
		"prompt_history.jsonl":                       file,
		"notes/chat_history.jsonl":                   file,
	}
	conv := registry["grok"].Conversation
	files, err := conv.Files(fsys, id)
	require.NoError(t, err)
	assert.Equal(t, []string{
		child + "/subagents/" + grand + "/meta.json",
		child + "/subagents/" + id + "/meta.json",
		child + "/summary.json",
		grand + "/summary.json",
		id + "/chat_history.jsonl",
		id + "/subagents/" + child + "/meta.json",
		id + "/subagents/" + other + "/meta.json",
		id + "/subagents/" + named + "/meta.json",
		id + "/subagents/notes/meta.json",
		id + "/summary.json.lock",
		id + "/terminal/call_1.log",
	}, files)

	files, err = conv.Files(fstest.MapFS{}, id)
	require.NoError(t, err)
	assert.Empty(t, files)
	_, err = conv.Files(fsys, "..")
	require.ErrorContains(t, err, "is no UUID")
}

// A turn runs with the effort level of its own step, also with another model on
// its connection, and a turn of agent.run with its own system text, which grok
// gives the model when the history has none. The session of a subagent stays as
// it is.
func TestGrokRewrite(t *testing.T) {
	t.Parallel()
	const (
		id      = "6cf96eb0-d436-58d8-a8d8-e9142c5d348f"
		child   = "01a2d713-8f85-75b2-ba8e-d3500df70e9a"
		system  = `{"type":"system","content":"You are Grok"}` + "\n"
		rest    = `{"type":"user","content":[]}` + "\n" + `{"type":"system","content":"kept"}`
		summary = `{"current_model_id":"grok-4","info":{"id":"s"},"reasoning_effort":"high"}`
	)
	harness, driven := Continuation{ID: id}, Continuation{ID: id, Driven: true}
	for name, tc := range map[string]struct {
		file, content string
		next          Continuation
		want          string
	}{
		"AgentRunHistory":   {id + "/chat_history.jsonl", system + rest, driven, rest},
		"HarnessRunHistory": {id + "/chat_history.jsonl", system + rest, harness, system + rest},
		"Summary":           {id + "/summary.json", summary, harness, `{"current_model_id":"grok-4","info":{"id":"s"}}` + "\n"},
		"ConnectedSummary":  {id + "/summary.json", summary, Continuation{ID: id, Connected: true}, `{"current_model_id":"dagu","info":{"id":"s"}}` + "\n"},
		"OtherFile":         {id + "/updates.jsonl", system, driven, system},
		"SubagentHistory":   {child + "/chat_history.jsonl", system + rest, driven, system + rest},
		"SubagentSummary":   {child + "/summary.json", summary, driven, summary},
	} {
		got, err := rewriteGrok(tc.file, tc.content, tc.next)
		require.NoError(t, err, name)
		assert.Equal(t, tc.want, got, name)
	}
	for _, content := range []string{"", rest, "{"} {
		_, err := rewriteGrok(id+"/chat_history.jsonl", content, driven)
		assert.ErrorContains(t, err, "the first line is not the system text", content)
	}
	for _, content := range []string{"{", "null"} {
		_, err := rewriteGrok(id+"/summary.json", content, Continuation{ID: id, Connected: true})
		assert.ErrorContains(t, err, "prepare the file "+id+"/summary.json of the session of grok", content)
	}
}

func rewriteGrok(name, content string, next Continuation) (string, error) {
	var out strings.Builder
	err := registry["grok"].Conversation.Rewrite(&out, name, strings.NewReader(content), next)
	return out.String(), err
}

// A conversation step refuses each name of the options that choose the session,
// the working directory, or the prompt of a turn.
func TestGrokConversationRefused(t *testing.T) {
	t.Parallel()
	args := []string{
		"--resume=s", "--load=s", "--continue", "--session-id=s", "--new-session-id=s", "--fork", "--fork-session", "--restore-code",
		"--cwd=/tmp", "--workspace=/tmp", "--worktree", "--worktree-ref=main", "--ref=main", "--worktree-base=main",
		"--single=x", "--print=x", "--prompt-file=x", "--prompt-json=x", "-p",
	}
	refused := registry["grok"].Conversation.Refused
	assert.Len(t, refused.Args(args), len(args))
	assert.Empty(t, refused.Args([]string{"--max-turns=3", "--sandbox=off", "--deny=Read"}))
	assert.Equal(t, []string{"prompt_json", "workspace"}, refused.Keys(map[string]any{"prompt_json": "[]", "workspace": "/tmp", "rules": "x"}))
}

// A start that failed has no session, and its event names no directory.
func TestGrokWorkDir(t *testing.T) {
	t.Parallel()
	for line, want := range map[string]string{
		`{"type":"system","subtype":"init","session_id":"s","cwd":"/work","tools":[]}`: "/work",
		`{"type":"system","subtype":"init","session_id":"","cwd":"/work","tools":[]}`:  "",
		`{"type":"system","subtype":"init","session_id":"s","cwd":""}`:                 "",
		`{"type":"assistant","session_id":"s","cwd":"/work"}`:                          "",
		`text`: "",
	} {
		dir, ok := registry["grok"].Conversation.WorkDirOf([]byte(line))
		assert.Equal(t, want, dir, line)
		assert.Equal(t, want != "", ok, line)
	}
}
