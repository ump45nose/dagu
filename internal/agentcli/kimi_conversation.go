// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

package agentcli

import (
	"bufio"
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"golang.org/x/text/cases"
	"golang.org/x/text/language"
)

// The conversation of kimi (Spec 114 "An agent CLI"): the CLI keeps a session
// in the folder sessions/<folder of the working directory>/<session ID> of its
// home.

const (
	// kimiHomeDir is the home of the CLI in the home directory of its user
	// when kimiHomeEnv is not set.
	kimiHomeDir = ".kimi-code"
	// kimiSessionsDir is the folder of the home that holds the sessions.
	kimiSessionsDir = "sessions"
	// kimiSessionPrefix starts a session ID, before a UUID.
	kimiSessionPrefix = "session_"
	// kimiStateFile is the state of a session, kimiLogFiles the logs of its
	// agents, and kimiMainLog that of the one that answers the prompt, as slash
	// paths in its folder.
	kimiStateFile = "state.json"
	kimiLogFiles  = "agents/*/wire.jsonl"
	kimiMainLog   = "agents/main/wire.jsonl"
)

// kimiTurnArgs returns the arguments of turn. The CLI chooses the ID of a new
// session.
func kimiTurnArgs(turn Turn) []string {
	if !turn.Resume {
		return nil
	}
	return []string{"--session", turn.ID}
}

// kimiConversationPlace places a session in the home that env gives kimi, in the
// folder of workDir. From there, the CLI continues it in workDir, also when it
// started the session in another folder: that of the main working tree, for a
// directory of a Git repository.
func kimiConversationPlace(env []string, workDir string) (Placement, error) {
	home, err := configDir(env, kimiHomeEnv, kimiHomeDir)
	if err != nil {
		return Placement{}, fmt.Errorf("find the home of kimi: %w", err)
	}
	return Placement{Dir: filepath.Join(home, kimiSessionsDir), Folder: kimiSessionFolder(workDir)}, nil
}

// kimiSlugChars is what the CLI replaces with one "-" in the name of a folder.
var kimiSlugChars = regexp.MustCompile(`[^a-z0-9._-]+`)

// kimiSessionFolder returns the name that kimi gives the folder of the sessions
// of dir, an absolute path: a readable form of its last element, and the start
// of the SHA-256 of the path. It reads a backslash as a slash on every OS.
func kimiSessionFolder(dir string) string {
	const maxSlug, hashLen = 40, 12
	dir = strings.TrimRight(strings.ReplaceAll(dir, `\`, "/"), "/")
	// JavaScript lowers a few letters to other ones than strings.ToLower.
	name := cases.Lower(language.Und).String(dir[strings.LastIndexByte(dir, '/')+1:])
	slug := strings.Trim(kimiSlugChars.ReplaceAllString(name, "-"), "-")
	slug = strings.Trim(slug[:min(len(slug), maxSlug)], "-")
	if slug == "" || slug == "." || slug == ".." {
		slug = "workspace"
	}
	sum := sha256.Sum256([]byte(dir))
	return "wd_" + slug + "_" + hex.EncodeToString(sum[:])[:hashLen]
}

// kimiFind returns the ID of the one session that fsys holds, and its folder.
func kimiFind(fsys fs.FS) (string, string, error) {
	states, err := regularFiles(fsys, ".", func(rel string) bool {
		return path.Base(rel) == kimiStateFile && kimiSessionID(path.Base(path.Dir(rel)))
	})
	if err != nil {
		return "", "", err
	}
	if len(states) != 1 {
		return "", "", kimiSessionCount(len(states))
	}
	session := path.Dir(states[0])
	return path.Base(session), path.Dir(session), nil
}

// kimiIDOf returns the ID of the one session whose files names holds.
func kimiIDOf(names []string) (string, error) {
	var ids []string
	for _, name := range names {
		if id, _, _ := strings.Cut(name, "/"); kimiSessionID(id) && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	if len(ids) != 1 {
		return "", kimiSessionCount(len(ids))
	}
	return ids[0], nil
}

// kimiSessionCount is the error of a conversation with count sessions, where it
// needs one.
func kimiSessionCount(count int) error {
	if count == 0 {
		return errors.New("kimi wrote no session, so its conversation cannot continue")
	}
	return fmt.Errorf("kimi wrote %d sessions, where a conversation step needs one", count)
}

// kimiSessionID reports whether id is a session ID of kimi.
func kimiSessionID(id string) bool {
	id, ok := strings.CutPrefix(id, kimiSessionPrefix)
	return ok && canonicalUUID(id)
}

// kimiConversationFiles returns the files of session id in fsys with which the
// CLI continues it: its state and the logs of its agents, without the output of
// their commands and the other files of one run.
func kimiConversationFiles(fsys fs.FS, id string) ([]string, error) {
	if !kimiSessionID(id) {
		return nil, fmt.Errorf("%q is no session ID of kimi", id)
	}
	return regularFiles(fsys, id, func(rel string) bool {
		parts := strings.Split(strings.TrimPrefix(rel, id+"/"), "/")
		if len(parts) == 1 {
			return parts[0] == kimiStateFile
		}
		return parts[0] == "agents" && (len(parts) < 4 || parts[2] != "tasks")
	})
}

// kimiRewrite is the Rewrite of kimi. Kimi Code 2.11.0 binds a session to its
// first turn in two ways that a later turn can need to differ:
//
//   - It only continues a session in the working directory that state.json
//     names. An agent without a built-in tool gets a new one in each turn. In a
//     Git repository, the log of each agent also names the directory in which its
//     tools work.
//   - The log of the main agent records its system text, its effort level and the
//     tools that the first turn offered the model. A later turn takes them in
//     place of its settings, which still decide the tools that run.
//
// So the files name the working directory of next, and the log of the main agent
// has the system text and the effort level of next, if any, the list of its
// skills, and no record of the tools. A file without the fields that this version always writes is an error.
func kimiRewrite(w io.Writer, name string, r io.Reader, next Continuation) error {
	_, rel, _ := strings.Cut(name, "/")
	isLog, err := path.Match(kimiLogFiles, rel)
	switch {
	case err != nil:
		return err
	case rel == kimiStateFile:
		err = kimiMoveSession(w, r, next)
	case isLog:
		err = kimiRenewLog(w, r, next, rel == kimiMainLog)
	default:
		_, err = io.Copy(w, r)
		return err
	}
	if err != nil {
		return fmt.Errorf("prepare the file %s of the session of kimi: %w", rel, err)
	}
	return nil
}

// kimiMoveSession writes to w the state r of a session with the working
// directory of next.
func kimiMoveSession(w io.Writer, r io.Reader, next Continuation) error {
	data, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	var state kimiObject
	if err := json.Unmarshal(data, &state); err != nil {
		return err
	}
	if err := state.replace("cwd", kimiWorkDir(next)); err != nil {
		return err
	}
	// The state names the directory twice in a Git repository.
	const pinned = "environmentCwd"
	if state[pinned] != nil {
		if err := state.replace(pinned, kimiWorkDir(next)); err != nil {
			return err
		}
	}
	return state.write(w)
}

// kimiRenewLog writes to w the log r of an agent of a session for the turn next.
// main reports that it is the main agent, whose log always has its profile. A
// log without the tools is that of a turn that ended before the CLI recorded them
// again.
func kimiRenewLog(w io.Writer, r io.Reader, next Continuation, main bool) error {
	const profile = "profile.bind"
	hasProfile := false
	log := bufio.NewReader(r)
	for done := false; !done; {
		line, err := log.ReadBytes('\n')
		if done = errors.Is(err, io.EOF); err != nil && !done {
			return err
		}
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var record kimiObject
		if err := json.Unmarshal(line, &record); err != nil {
			return fmt.Errorf("read a record: %w", err)
		}
		var kind string
		_ = json.Unmarshal(record["type"], &kind)
		switch {
		case main && kind == "tools.settled":
			continue
		case main && kind == profile:
			hasProfile = true
			err = errors.Join(
				record.replace("systemPrompt", func(old string) string { return kimiSystemPrompt(old, next) }),
				record.replace("thinkingEffort", func(old string) string { return cmp.Or(next.Effort, old) }),
			)
		case kind == "environment.set_binding" && record["cwd"] != nil:
			err = record.replace("cwd", kimiWorkDir(next))
		default:
			if _, err := w.Write(line); err != nil {
				return err
			}
			continue
		}
		if err == nil {
			err = record.write(w)
		}
		if err != nil {
			return fmt.Errorf("the record %s: %w", kind, err)
		}
	}
	if main && !hasProfile {
		return fmt.Errorf("it has no record %s, %w", profile, errKimiVersion)
	}
	return nil
}

// kimiSystemPrompt returns prompt, the instructions of the agent of a session,
// with the system text of next, or without one the text that prompt has, and the
// list of the skills of next alone. A session that harness.run started has
// neither yet.
func kimiSystemPrompt(prompt string, next Continuation) string {
	base, system := prompt+"\n\n", ""
	if i := strings.LastIndex(prompt, kimiSystemStart); i >= 0 {
		base, system = prompt[:i], prompt[i+len(kimiSystemStart):]
		system, _, _ = strings.Cut(system, "\n\n"+kimiSkillsStart)
		system = strings.TrimPrefix(system, "\n")
	} else if next.System == "" && next.SkillList == "" {
		return prompt
	}
	return base + kimiSystemText(cmp.Or(next.System, system), next.SkillList)
}

// kimiWorkDir returns the func that replaces a working directory with that of
// next.
func kimiWorkDir(next Continuation) func(string) string {
	return func(string) string { return filepath.ToSlash(next.WorkDir) }
}

// errKimiVersion ends the error of a session file that does not have the form
// that kimiRewrite knows.
var errKimiVersion = errors.New("so Dagu cannot continue a session of this version of Kimi Code")

// kimiObject is a JSON object of a session file.
type kimiObject map[string]json.RawMessage

// replace sets the field key, which must hold a text, to what text returns for
// it.
func (o kimiObject) replace(key string, text func(old string) string) error {
	var old *string
	if err := json.Unmarshal(o[key], &old); err != nil || old == nil {
		return fmt.Errorf("it has no text field %s, %w", key, errKimiVersion)
	}
	var err error
	o[key], err = json.Marshal(text(*old))
	return err
}

// write writes o to w as one line.
func (o kimiObject) write(w io.Writer) error {
	line, err := json.Marshal(o)
	if err != nil {
		return err
	}
	_, err = w.Write(append(line, '\n'))
	return err
}
