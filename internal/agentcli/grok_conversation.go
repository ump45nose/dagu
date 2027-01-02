// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

package agentcli

import (
	"bufio"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"golang.org/x/text/cases"
	"golang.org/x/text/language"
	"lukechampine.com/blake3"
)

// The conversation of grok (Spec 114 "An agent CLI"): the CLI keeps a session
// in the folder sessions/<folder of the working directory>/<session ID> of its
// home.

const (
	// grokSessionsDir is the folder of the home that holds the sessions.
	grokSessionsDir = "sessions"
	// grokSubagentsDir is the folder of a session with one folder for each of
	// its subagents, which has the ID of the session of the subagent, and
	// grokSubagentFile the file there that describes its start.
	grokSubagentsDir = "subagents"
	grokSubagentFile = "meta.json"
	// grokHistoryFile holds the messages of a session, one on each line, and
	// grokSummaryFile its settings.
	grokHistoryFile = "chat_history.jsonl"
	grokSummaryFile = "summary.json"
)

// grokTurnArgs returns the arguments of turn: --session-id for the turn that
// starts the conversation, and --resume for one that continues it.
func grokTurnArgs(turn Turn) []string {
	if turn.Resume {
		return []string{"--resume", turn.ID}
	}
	return []string{"--session-id", turn.ID}
}

// grokConversationPlace places a session in the home that env gives grok, in the
// folder of workDir. From there, the CLI continues it in workDir, also when the
// session started in another directory.
func grokConversationPlace(env []string, workDir string) (Placement, error) {
	home, err := configDir(env, grokHomeEnv, grokHomeDir)
	if err == nil {
		home, err = inDir(workDir, home)
	}
	if err != nil {
		return Placement{}, fmt.Errorf("find the home of grok: %w", err)
	}
	return Placement{Dir: filepath.Join(home, grokSessionsDir, grokSessionFolder(workDir))}, nil
}

// grokSlugChars is what grok replaces with one "-" in the name of a folder.
var grokSlugChars = regexp.MustCompile(`[^a-z0-9]+`)

// grokSessionFolder returns the name that grok gives the folder of the sessions
// of dir, an absolute path: dir with each byte that is no ASCII letter, digit,
// or one of "-_.~" as "%" and its code. For a longer name than a file system
// takes, it is a readable form of the last element of dir, and the start of the
// BLAKE3 of dir.
func grokSessionFolder(dir string) string {
	const maxName, maxSlug, hashLen = 255, 40, 16
	if name := strings.ReplaceAll(url.QueryEscape(dir), "+", "%20"); len(name) <= maxName {
		return name
	}
	// Rust lowers a few letters to other ones than strings.ToLower.
	slug := cases.Lower(language.Und).String(filepath.Base(dir))
	slug = strings.Trim(grokSlugChars.ReplaceAllString(slug, "-"), "-")
	slug = slug[:min(len(slug), maxSlug)]
	if slug == "" {
		slug = "workspace"
	}
	sum := blake3.Sum256([]byte(dir))
	return slug + "-" + hex.EncodeToString(sum[:])[:hashLen]
}

// grokConversationFiles returns the files of session id in fsys, and those of
// the sessions of its subagents, which the agent can continue in a later turn.
func grokConversationFiles(fsys fs.FS, id string) ([]string, error) {
	if !canonicalUUID(id) {
		return nil, fmt.Errorf("grok session ID %q is no UUID", id)
	}
	var files []string
	sessions := []string{id}
	for i := 0; i < len(sessions); i++ {
		names, err := regularFiles(fsys, sessions[i], func(string) bool { return true })
		if err != nil {
			return nil, err
		}
		for _, name := range names {
			if child, ok := grokSubagent(fsys, name); ok && !slices.Contains(sessions, child) {
				sessions = append(sessions, child)
			}
		}
		files = append(files, names...)
	}
	slices.Sort(files)
	return files, nil
}

// grokSubagent returns the ID of the session of a subagent when name, a regular
// file of a session in fsys, is the one in which the CLI notes that it started
// the subagent. The CLI gives each start an ID, which the session of the subagent
// has too. Any other session can be one of the user, which a turn must neither
// keep nor remove.
func grokSubagent(fsys fs.FS, name string) (string, bool) {
	parts := strings.Split(name, "/")
	if len(parts) != 4 || parts[1] != grokSubagentsDir || parts[3] != grokSubagentFile || !canonicalUUID(parts[2]) {
		return "", false
	}
	child := parts[2]
	start := grokStartID(fsys, name)
	return child, start != "" && start == grokStartID(fsys, path.Join(child, grokSummaryFile))
}

// grokStartID returns the ID of the start of a subagent that the file name in
// fsys has, or "" for none.
func grokStartID(fsys fs.FS, name string) string {
	if info, err := fs.Lstat(fsys, name); err != nil || !info.Mode().IsRegular() {
		return ""
	}
	data, err := fs.ReadFile(fsys, name)
	if err != nil {
		return ""
	}
	var start struct {
		ID string `json:"attempt_id"`
	}
	_ = json.Unmarshal(data, &start)
	return start.ID
}

// grokRewrite is the Rewrite of grok. A session keeps settings of its earlier
// turns, which a turn has to take from its own step:
//
//   - The first line of a history is the system text of the first turn. Without
//     that line, the CLI gives the model the instructions of the agent file,
//     where the driver puts the system text of the turn. A turn of harness.run
//     keeps the line, since an option of the first turn can have added to it.
//   - The summary has the last effort level, which a turn without a level would
//     run at, and the ID of the last model. On a connection, the CLI would
//     choose a level itself for another model than that one.
//
// The session of a subagent keeps its own settings.
func grokRewrite(w io.Writer, name string, r io.Reader, next Continuation) error {
	var err error
	switch {
	case name == path.Join(next.ID, grokHistoryFile) && next.Driven:
		err = grokDropSystem(w, r)
	case name == path.Join(next.ID, grokSummaryFile):
		err = grokRenewSummary(w, r, next.Connected)
	default:
		_, err = io.Copy(w, r)
	}
	if err != nil {
		return fmt.Errorf("prepare the file %s of the session of grok: %w", name, err)
	}
	return nil
}

// grokDropSystem writes to w the history r without its first line, the system
// text.
func grokDropSystem(w io.Writer, r io.Reader) error {
	history := bufio.NewReader(r)
	line, err := history.ReadBytes('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	var message struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(line, &message) != nil || message.Type != "system" {
		return errors.New("the first line is not the system text")
	}
	_, err = io.Copy(w, history)
	return err
}

// grokRenewSummary writes to w the summary r without the effort level, and with
// the model of the config when the turn is connected.
func grokRenewSummary(w io.Writer, r io.Reader, connected bool) error {
	var summary map[string]json.RawMessage
	if err := json.NewDecoder(r).Decode(&summary); err != nil {
		return err
	}
	if summary == nil {
		return errors.New("the summary is null")
	}
	delete(summary, "reasoning_effort")
	if connected {
		summary["current_model_id"] = json.RawMessage(`"` + grokModel + `"`)
	}
	return json.NewEncoder(w).Encode(summary)
}

// grokWorkDir is the WorkDirOf of grok: a session that the CLI does not find in
// the folder of its working directory continues where it started.
func grokWorkDir(line []byte) (string, bool) {
	event, ok := parseClaudeEvent(line)
	if !ok || !event.startsGrok() || event.CWD == "" {
		return "", false
	}
	return event.CWD, true
}
