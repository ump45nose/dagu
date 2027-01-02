// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

// Command kimi is a fake Kimi Code for conversations. It keeps a session below
// KIMI_CODE_HOME as Kimi Code 2.11.0 does in a subdirectory of a Git repository:
// in a folder named after another directory, bound to the working directory, the
// instructions and the tools of its first turn. It starts a session, or continues
// that of --session, and answers "reply <n> to <prompt> with <text>", n being the
// number of turns in the log of the session and <text> the last line of the
// instructions in the log.
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// record is a line of the log of a session.
type record struct {
	Type           string `json:"type"`
	CWD            string `json:"cwd,omitempty"`
	SystemPrompt   string `json:"systemPrompt,omitempty"`
	ThinkingEffort string `json:"thinkingEffort,omitempty"`
	Input          string `json:"input,omitempty"`
}

func main() {
	args := os.Args[1:]
	for _, arg := range []string{"-p", "--stdin"} {
		if !slices.Contains(args, arg) {
			fail("no " + arg)
		}
	}
	data, err := io.ReadAll(os.Stdin)
	check(err)
	prompt := string(data)
	workDir, err := os.Getwd()
	check(err)
	workDir, err = filepath.EvalSymlinks(workDir)
	check(err)
	workDir = filepath.ToSlash(workDir)
	sessions := filepath.Join(os.Getenv("KIMI_CODE_HOME"), "sessions")

	id := value(args, "--session")
	var dir string
	if id == "" {
		id = "session_065be679-8994-4242-ac82-e9c9840f2c73"
		dir = filepath.Join(sessions, "wd_repository_0dab8028dcfb", id)
		instructions := "the CLI"
		if path := value(args, "--agent-file"); path != "" {
			data, err := os.ReadFile(path)
			check(err)
			instructions = string(data)
		}
		check(os.MkdirAll(filepath.Join(dir, "agents", "main"), 0o700))
		state, err := json.Marshal(map[string]string{"id": id, "cwd": workDir, "environmentCwd": workDir})
		check(err)
		check(os.WriteFile(filepath.Join(dir, "state.json"), state, 0o600))
		add(dir, record{Type: "environment.set_binding", CWD: workDir})
		add(dir, record{Type: "profile.bind", SystemPrompt: instructions, ThinkingEffort: "on"})
	} else {
		found, err := filepath.Glob(filepath.Join(sessions, "*", id))
		check(err)
		if len(found) != 1 {
			fail(fmt.Sprintf("%d folders hold the session", len(found)))
		}
		dir = found[0]
		data, err := os.ReadFile(filepath.Join(dir, "state.json"))
		check(err)
		var state map[string]string
		check(json.Unmarshal(data, &state))
		if state["cwd"] != workDir {
			fail(fmt.Sprintf("the session was created under %s, not %s", state["cwd"], workDir))
		}
	}

	turns, text := 1, ""
	for _, r := range records(dir) {
		switch r.Type {
		case "environment.set_binding":
			if r.CWD != workDir {
				fail(fmt.Sprintf("the tools work in %s, not %s", r.CWD, workDir))
			}
		case "profile.bind":
			lines := strings.Split(strings.TrimSpace(r.SystemPrompt), "\n")
			text = lines[len(lines)-1]
		case "tools.settled":
			fail("the tools are those of an earlier turn")
		case "turn.prompt":
			turns++
		}
	}
	add(dir, record{Type: "tools.settled"})
	add(dir, record{Type: "turn.prompt", Input: prompt})
	reply, err := json.Marshal(map[string]string{"role": "assistant", "content": fmt.Sprintf("reply %d to %s with %s", turns, prompt, text)})
	check(err)
	fmt.Println(string(reply))
	fmt.Printf(`{"role":"meta","type":"session.resume_hint","session_id":%q}`+"\n", id)
}

// logFile returns the log of the session in dir.
func logFile(dir string) string {
	return filepath.Join(dir, "agents", "main", "wire.jsonl")
}

// add appends r to the log of the session in dir.
func add(dir string, r record) {
	file, err := os.OpenFile(logFile(dir), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	check(err)
	check(json.NewEncoder(file).Encode(r))
	check(file.Close())
}

// records returns the log of the session in dir.
func records(dir string) []record {
	data, err := os.ReadFile(logFile(dir))
	check(err)
	var log []record
	for line := range bytes.Lines(data) {
		var r record
		check(json.Unmarshal(line, &r))
		log = append(log, r)
	}
	return log
}

// value returns the argument after flag, or "".
func value(args []string, flag string) string {
	if i := slices.Index(args, flag); i >= 0 && i+1 < len(args) {
		return args[i+1]
	}
	return ""
}

func check(err error) {
	if err != nil {
		fail(err.Error())
	}
}

func fail(message string) {
	fmt.Fprintln(os.Stderr, "fake kimi:", message)
	os.Exit(2)
}
