// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

package agentcli

import (
	"encoding/json"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const kimiTestSession = "session_065be679-8994-4242-ac82-e9c9840f2c73"

// The sessions of a working directory are in a folder of the home of the CLI
// that has the name and a hash of the directory, in which the CLI takes a
// backslash for a slash on every OS. The names are those of Kimi Code 2.11.0.
func TestKimiConversationPlace(t *testing.T) {
	t.Parallel()
	conv := registry["kimi"].Conversation
	for dir, folder := range map[string]string{
		"/srv/my project":              "wd_my-project_0dab8028dcfb",
		"/srv/my project/":             "wd_my-project_0dab8028dcfb",
		"/":                            "wd_workspace_e3b0c44298fc",
		"/srv/日本":                      "wd_workspace_",
		"/srv/-A.B_c-":                 "wd_a.b_c_",
		`/tmp/a\b`:                     "wd_b_de9ca8d63fff",
		"/" + strings.Repeat("ab", 40): "wd_" + strings.Repeat("ab", 20) + "_",
	} {
		place, err := conv.Place([]string{"KIMI_CODE_HOME=/home"}, dir)
		require.NoError(t, err)
		assert.Equal(t, filepath.Join("/home", "sessions"), place.Dir, dir)
		assert.True(t, strings.HasPrefix(place.Folder, folder), "%s: %s", dir, place.Folder)
	}
}

// A session is its state and the logs of its agents. What its commands wrote
// and the other files of a run stay out. The CLI can have started the session in
// the folder of another directory than the working directory.
func TestKimiConversationFiles(t *testing.T) {
	t.Parallel()
	conv := registry["kimi"].Conversation
	const id, other = kimiTestSession, "session_0b5d8c1e-7f2a-4c3b-9d4e-5f6a7b8c9d0e"
	file := &fstest.MapFile{Data: []byte("{}")}
	fsys := fstest.MapFS{
		id + "/state.json":                     file,
		id + "/agents/main/wire.jsonl":         file,
		id + "/agents/main/blobs/a.png":        file,
		id + "/agents/main/tasks/b/output.log": file,
		id + "/notify/state.json":              file,
		id + "/logs/kimi-code.log":             file,
		"state.json":                           file,
	}
	sessions := fstest.MapFS{"wd_empty_0dab8028dcfb": &fstest.MapFile{Mode: fs.ModeDir | 0o700}}
	for name := range fsys {
		sessions["wd_repo_0dab8028dcfb/"+name] = file
	}
	found, folder, err := conv.Find(sessions)
	require.NoError(t, err)
	assert.Equal(t, id, found)
	assert.Equal(t, "wd_repo_0dab8028dcfb", folder)
	files, err := conv.Files(fsys, id)
	require.NoError(t, err)
	assert.Equal(t, []string{id + "/agents/main/blobs/a.png", id + "/agents/main/wire.jsonl", id + "/state.json"}, files)
	found, err = conv.IDOf(files)
	require.NoError(t, err)
	assert.Equal(t, id, found)

	sessions["wd_empty_0dab8028dcfb/"+other+"/state.json"] = file
	_, _, err = conv.Find(sessions)
	require.ErrorContains(t, err, "kimi wrote 2 sessions")
	_, err = conv.IDOf(append(files, other+"/state.json"))
	require.ErrorContains(t, err, "kimi wrote 2 sessions")
	_, _, err = conv.Find(fstest.MapFS{})
	require.ErrorContains(t, err, "kimi wrote no session")
	for _, bad := range []string{"", ".", "..", id[:20], id + "/agents"} {
		_, err = conv.Files(fsys, bad)
		assert.Error(t, err, bad)
	}
}

// A later turn runs the session in its own working directory, with its own system
// text and effort level, and with the tools of its settings. Every other record
// and file stays as the CLI wrote it. A log without the tools is that of a turn
// that failed before the CLI wrote them again.
func TestKimiRewrite(t *testing.T) {
	t.Parallel()
	const (
		state   = kimiTestSession + "/state.json"
		log     = kimiTestSession + "/agents/main/wire.jsonl"
		subLog  = kimiTestSession + "/agents/agent-0/wire.jsonl"
		place   = `{"type":"environment.set_binding","environmentId":"local"}` + "\n"
		pinned  = `{"type":"environment.set_binding","cwd":"/first/src"}` + "\n"
		moved   = `{"cwd":"/next","type":"environment.set_binding"}` + "\n"
		tools   = `{"type":"tools.settled","tools":[{"name":"Bash"}]}` + "\n"
		message = `{"type":"context.append_message","message":{"content":"tools.settled  \"cwd\""}}` + "\n"
	)
	// The instructions of the CLI hold a file of the project with the line that
	// starts the system text.
	base := "<a&b>\n" + kimiSystemStart + "\nof the project\n\n"
	skills := func(system, list string) string {
		return base + kimiSystemStart + "\n" + system + "\n\n" + kimiSkillsStart + "\n" + list
	}
	bind := func(system, effort string) string {
		record, err := json.Marshal(map[string]string{"type": "profile.bind", "systemPrompt": system, "thinkingEffort": effort})
		require.NoError(t, err)
		return string(record) + "\n"
	}
	all := Continuation{WorkDir: "/next", Effort: "low", System: "Be ${brief}."}
	for name, tc := range map[string]struct {
		file, content string
		next          Continuation
		want          string
	}{
		"State": {state, `{"id":"s","cwd":"/first","agents":{"main":{"cwd":"/first"}}}`, all,
			`{"agents":{"main":{"cwd":"/first"}},"cwd":"/next","id":"s"}` + "\n"},
		"StateInRepository": {state, `{"cwd":"/first/src","environmentCwd":"/first/src"}`, all, `{"cwd":"/next","environmentCwd":"/next"}` + "\n"},
		"Log": {log, place + bind(base+kimiSystemStart+"\nFirst.", "high") + tools + message, all,
			place + bind(base+kimiSystemStart+"\nBe ${brief}.", "low") + message},
		"LogInRepository": {log, pinned + bind("b", "on"), Continuation{WorkDir: "/next"}, moved + bind("b", "on")},
		"NoSystemBefore":  {log, bind(base+kimiSystemStart, "on"), all, bind(base+kimiSystemStart+"\nBe ${brief}.", "low")},
		"LineInSystem": {log, bind(base+kimiSystemStart+"\nFirst.", "on"), Continuation{WorkDir: "/next", System: "a\n" + kimiSystemStart + "\nb"},
			bind(base+kimiSystemStart+"\na\n<!--  The system text of the Dagu step: -->\nb", "on")},
		"FromHarnessRun": {log, bind("b", "on"), all, bind("b\n\n"+kimiSystemStart+"\nBe ${brief}.", "low")},
		"Keep": {log, bind(base+kimiSystemStart+"\nFirst.", "high") + tools, Continuation{WorkDir: "/next"},
			bind(base+kimiSystemStart+"\nFirst.", "high")},
		"NewSkills": {log, bind(skills("First.", "- old"), "on"), Continuation{WorkDir: "/next", SkillList: "- new\n" + kimiSkillsStart},
			bind(skills("First.", "- new\n<!--  The skills of the Dagu step: -->"), "on")},
		"NewSystem": {log, bind(skills("First.", "- old"), "on"), Continuation{WorkDir: "/next", System: "Next.\n", SkillList: "- new"},
			bind(skills("Next.", "- new"), "on")},
		"NoSkills":         {log, bind(skills("First.", "- old"), "on"), Continuation{WorkDir: "/next"}, bind(base+kimiSystemStart+"\nFirst.", "on")},
		"SystemNoSkills":   {log, bind(skills("First.", "- old"), "high"), all, bind(base+kimiSystemStart+"\nBe ${brief}.", "low")},
		"SkillsAlone":      {log, bind("b", "on"), Continuation{WorkDir: "/next", SkillList: "- new"}, bind("b\n\n"+kimiSystemStart+"\n\n"+kimiSkillsStart+"\n- new", "on")},
		"SkillsAloneAgain": {log, bind(base+kimiSystemStart+"\n\n"+kimiSkillsStart+"\n- old", "on"), Continuation{WorkDir: "/next"}, bind(base+kimiSystemStart+"\n", "on")},
		"Subagent":         {subLog, pinned + bind("b", "on") + tools, all, moved + bind("b", "on") + tools},
		"Blob":             {kimiTestSession + "/agents/main/blobs/a.png", "\x89PNG", all, "\x89PNG"},
	} {
		got, err := rewriteKimi(tc.file, tc.content, tc.next)
		require.NoError(t, err, name)
		assert.Equal(t, tc.want, got, name)
	}

	for name, tc := range map[string]struct{ file, content, want string }{
		"NoFolder":   {state, `{"id":"s"}`, "state.json of the session of kimi: it has no text field cwd"},
		"NullFolder": {state, `{"cwd":null}`, "it has no text field cwd"},
		"NoState":    {state, "state", "state.json of the session of kimi: "},
		"NoEffort":   {log, `{"type":"profile.bind","systemPrompt":"b"}`, "the record profile.bind: it has no text field thinkingEffort"},
		"NoSystem":   {log, `{"type":"profile.bind","systemPrompt":null,"thinkingEffort":"on"}`, "it has no text field systemPrompt"},
		"NoProfile":  {log, place + tools, "it has no record profile.bind"},
		"CutRecord":  {log, bind("b", "on") + message[:20], "agents/main/wire.jsonl of the session of kimi: read a record"},
	} {
		_, err := rewriteKimi(tc.file, tc.content, Continuation{WorkDir: "/next"})
		assert.ErrorContains(t, err, tc.want, name)
	}
}

// rewriteKimi returns content, the file name of a session, as a turn next gets
// it.
func rewriteKimi(name, content string, next Continuation) (string, error) {
	var out strings.Builder
	err := kimiRewrite(&out, name, strings.NewReader(content), next)
	return out.String(), err
}
