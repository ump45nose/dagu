// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

package harness

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/dagucloud/dagu/v3/internal/agentcli"
	"github.com/dagucloud/dagu/v3/internal/agentturn"
	"github.com/dagucloud/dagu/v3/internal/cmn/config"
	"github.com/dagucloud/dagu/v3/internal/cmn/fileutil"
	"github.com/dagucloud/dagu/v3/internal/dagrun"
	"github.com/dagucloud/dagu/v3/internal/ir"
	"github.com/dagucloud/dagu/v3/internal/runtime"
	"github.com/dagucloud/dagu/v3/internal/sandbox/client"
	"github.com/dagucloud/dagu/v3/internal/sandbox/guest"
)

// A turn of a chat step on this host (RFC 040 "Turns"):
//
//	start ─▶ place ─▶ CLI runs ─┬─ exits on its own ─▶ keep ──┐
//	                            └─ timeout, stop, kill ─▶ release
//	                                                          ▼
//	        remove the files and the session state from the CLI's folders
//
// The journal of internal/agentturn records the files before they are placed,
// so that they go also when the turn ends with its process.
//
// The store holds the conversation between turns. A turn copies the files
// of the head into the folder where the CLI reads them, keeps what the CLI
// appended or rewrote, and leaves no file of the conversation behind.

var (
	// errNoConversationStore fails a chat step that runs where Dagu keeps
	// no conversation.
	errNoConversationStore = errors.New("chat: this run keeps no agent conversation, which a chat step needs")
	// errNoConversationFile fails a turn whose CLI wrote no file of the
	// conversation, which then cannot continue.
	errNoConversationFile = errors.New("the CLI wrote no file of its conversation, so the conversation cannot continue")
)

// turnSetupFile is the file of a conversation in the store that holds the
// turnSetup of the first turn, for an adapter with KeepsSetup. No turn places it
// where the CLI or a tool of the agent could change it.
const turnSetupFile = "dagu-setup.json"

// turnSetup is what the first turn of a CLI with KeepsSetup decides for every
// later one.
type turnSetup struct {
	WorkDir string `json:"workDir"`
	// HarnessRun tells that harness.run ran the turn.
	HarnessRun bool `json:"harnessRun"`
}

// turnRetryInterval is the time between two tries to start a turn in a
// conversation in which a turn of another DAG-run is active.
const turnRetryInterval = time.Second

// chatTurn is one turn of the conversation of a chat step or of a step that
// names a conversation. A nil chatTurn is the turn of a step that holds no
// conversation: each method then does nothing.
type chatTurn struct {
	conv    dagrun.Conversation
	adapter *agentcli.Conversation
	// activeID is the ID of the turn in the store, and head the head that
	// the turn started on.
	activeID string
	head     dagrun.ConversationHead
	// turn tells the CLI whether it starts or continues the conversation, effort
	// is the effort level of the turn on its model connection, and system and
	// skillList the system text of an agent.run step and the list of its skills.
	turn      agentcli.Turn
	effort    string
	system    string
	skillList string
	record    dagrun.ConversationTurn
	// harness tells that the turn is one of harness.run, connected that it has a
	// model connection, and shell that its CLI can run commands.
	harness   bool
	connected bool
	shell     bool
	// setup is the content of turnSetupFile that the turn adds, or nil.
	setup []byte
	// root is the root DAG-run and name the conversation of the turn.
	root ir.DAGRunRef
	name string
	// cli is the name of the CLI. workDir is its working directory, dir the
	// folder in which it writes its files, folder the one in it, a slash path,
	// that holds those of the conversation, and placed removes them. They are
	// unset before the files of the head are placed.
	cli     string
	workDir string
	dir     string
	folder  string
	placed  *agentturn.Turn
	// rewritten holds the SHA-256 of each file that the turn placed in the form
	// of Rewrite of adapter, by its name.
	rewritten map[string]string
	// strayed is the error of checkFolder.
	strayed error
	// exited tells that the CLI exited on its own, with success or failure,
	// and reply is the stdout of a harness.run CLI that did, up to the
	// limit of the step's output.
	exited bool
	reply  string
	// ended tells that the turn was kept or released.
	ended bool
	// log takes the lines about files that stay behind. It never gets the
	// content of a file.
	log io.Writer
}

// startChatTurn starts the turn of the step of e, which runs the CLI of cfg, in
// the conversation that the step continues, in the store of the run, and
// returns nil for a step that holds no conversation. prompt is the prompt
// of the turn: the message that it answers, or the step's own prompt.
// harness tells whether the step is a harness.run step, which places the
// arguments of the turn itself.
func (e *harnessExecutor) startChatTurn(ctx context.Context, cfg providerConfig, prompt string, harness bool) (*chatTurn, error) {
	if !e.step.HoldsConversation() {
		return nil, nil
	}
	cli := cfg.cli
	var adapter *agentcli.Conversation
	if cli != nil {
		adapter = cli.Conversation
	}
	if adapter == nil || harness && adapter.Args == nil {
		return nil, fmt.Errorf("chat: the provider %q holds no conversation", e.configs[0].name)
	}
	if harness {
		// A reference can resolve to an option that the load could not see.
		var errs []error
		for _, conflict := range adapter.OptionConflicts(e.configs[0].flags, e.configs[0].invocation()) {
			errs = append(errs, fmt.Errorf("chat: with.%s: %w", conflict.Key, conflict.Err))
		}
		if err := errors.Join(errs...); err != nil {
			return nil, err
		}
	}
	t, err := e.beginTurn(ctx, prompt)
	if err != nil {
		return nil, err
	}
	if t.head.Session != nil {
		// The session of an ACP agent is no file that a CLI continues, and a
		// kept turn of the CLI would settle the mark of the prompt.
		t.release(ctx)
		return nil, errors.New("chat: the conversation belongs to an ACP agent, which a CLI turn cannot continue")
	}
	t.adapter, t.cli, t.turn, t.effort = adapter, cli.Name, agentcli.Turn{Resume: len(t.head.Files) > 0}, cfg.effort
	t.harness, t.connected, t.shell = harness, cfg.connection != "", harness
	if run := e.step.AgentRun; run != nil && run.CLI != nil && run.CLI.Builtin != nil {
		t.shell = run.CLI.Builtin.Shell != nil
	}
	switch {
	case adapter.NewID != nil:
		t.turn.ID = adapter.NewID(t.root, t.name)
	case t.turn.Resume:
		// The names of the files of the head hold the ID that the first
		// turn learned.
		var names []string
		for _, file := range t.head.Files {
			if file.Name != turnSetupFile {
				names = append(names, file.Name)
			}
		}
		if t.turn.ID, err = adapter.IDOf(names); err != nil {
			t.release(ctx)
			return nil, fmt.Errorf("chat: %w", err)
		}
	}
	return t, nil
}

// beginTurn starts the turn of the step of e in the conversation that the
// step continues, in the store of the run. The caller adds what its provider
// needs.
func (e *harnessExecutor) beginTurn(ctx context.Context, prompt string) (*chatTurn, error) {
	conv, label, err := e.openConversation(ctx)
	if err != nil {
		return nil, err
	}
	rCtx := runtime.GetDAGContext(ctx)
	dagRun := ir.NewDAGRunRef(rCtx.DAG.Name, rCtx.DAGRunID)
	root := rCtx.RootDAGRun
	if root.Zero() {
		root = dagRun
	}
	req := dagrun.StartTurnRequest{
		DAGRun: dagRun, AttemptID: rCtx.AttemptID, Step: e.step.Name,
		Stale: dagrun.StaleTurn(rCtx.Attempts, root, dagRun),
	}
	head, err := conv.StartTurn(ctx, req)
	if errors.Is(err, dagrun.ErrConversationBusy) {
		_, _ = fmt.Fprintf(e.stderrWriter(), "chat: waiting for %s, in which another DAG-run runs a turn\n", label)
		head, err = e.awaitTurn(ctx, conv, req, err)
	}
	if err != nil {
		return nil, fmt.Errorf("chat: start a turn of %s: %w", label, err)
	}
	t := &chatTurn{
		conv: conv, activeID: head.Active.ID, head: head, log: e.stderrWriter(),
		record: dagrun.ConversationTurn{PromptSource: dagrun.TurnPromptStep, Prompt: prompt},
	}
	if message := e.chatMessage; message != nil {
		t.record.PromptSource, t.record.Sender, t.record.SenderID = dagrun.TurnPromptMessage, message.By, message.ByID
	}
	t.root, t.name = root, dagrun.StepConversation(dagRun, e.step)
	return t, nil
}

// openConversation opens the conversation that the step of e continues, in the
// store of the run. It also returns how errors name the conversation.
func (e *harnessExecutor) openConversation(ctx context.Context) (dagrun.Conversation, string, error) {
	rCtx := runtime.GetDAGContext(ctx)
	if rCtx.RunConversations == nil || rCtx.DAG == nil {
		return nil, "", errNoConversationStore
	}
	label := fmt.Sprintf("the conversation of step %q", e.step.Name)
	if e.step.Conversation != "" {
		label = fmt.Sprintf("the conversation %q", e.step.Conversation)
	}
	dagRun := ir.NewDAGRunRef(rCtx.DAG.Name, rCtx.DAGRunID)
	conv, err := rCtx.RunConversations.Open(ctx, dagrun.StepConversation(dagRun, e.step))
	if err != nil {
		return nil, "", fmt.Errorf("chat: open %s: %w", label, err)
	}
	return conv, label, nil
}

// awaitTurn tries to start the turn of req in conv until no other turn is
// active there, the step is stopped, or ctx ends. busy is the error of the
// first try. An error of a wait that ended tells the turn that was active.
// Two turns never wait for each other: a turn has its conversation before its
// CLI starts, and no tool of an agent step runs a turn.
func (e *harnessExecutor) awaitTurn(ctx context.Context, conv dagrun.Conversation, req dagrun.StartTurnRequest, busy error) (dagrun.ConversationHead, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	e.mu.Lock()
	if e.stopRequested {
		cancel()
	}
	e.turnCancel = cancel
	e.mu.Unlock()

	ticker := time.NewTicker(turnRetryInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return dagrun.ConversationHead{}, fmt.Errorf("%w: %w", busy, ctx.Err())
		case <-ticker.C:
		}
		head, err := conv.StartTurn(ctx, req)
		switch {
		case errors.Is(err, dagrun.ErrConversationBusy):
			busy = err
		case err == nil || ctx.Err() == nil:
			return head, err
		}
	}
}

// exit records how the CLI of the turn ended, when its process ended with
// waitErr: on its own, with success or failure, unless Dagu ended it, as
// killed reports. A process that a signal ended did not exit on its own
// either. The record is taken when the wait ends, so a timeout that expires
// later does not change it.
func (t *chatTurn) exit(waitErr error, killed bool) {
	if t == nil || killed {
		return
	}
	t.exited = waitErr == nil
	if err, ok := errors.AsType[*exec.ExitError](waitErr); ok {
		t.exited = err.ExitCode() >= 0
	} else if err, ok := errors.AsType[*guest.ExitError](waitErr); ok {
		t.exited = err.Code >= 0
	}
}

// readReply reads the reply of a harness.run turn from stdout, the stdout
// of its CLI, up to limit bytes.
func (t *chatTurn) readReply(stdout *os.File, limit int) error {
	if t == nil || !t.exited {
		return nil
	}
	// The CLI wrote through the same file offset.
	reply, err := io.ReadAll(io.NewSectionReader(stdout, 0, int64(limit)))
	if err != nil {
		return fmt.Errorf("chat: read the reply: %w", err)
	}
	t.reply = string(reply)
	return nil
}

// turnScript returns the stdin of a turn: the step's stdin for a turn that
// runs the step's prompt, and none for one that answers a message, which
// goes as written.
func (e *harnessExecutor) turnScript() string {
	if e.correction != "" || e.step.HoldsConversation() && e.chatMessage != nil {
		return ""
	}
	return e.script
}

// placeTurn places the conversation of turn for cmd with e.mu released, so
// that a stop does not wait for the copy, and fails with context.Canceled
// when a stop came meanwhile. files are those of the attempt. The caller
// holds e.mu.
func (e *harnessExecutor) placeTurn(ctx context.Context, turn *chatTurn, files *attemptFiles, cmd *exec.Cmd) error {
	if turn == nil {
		return nil
	}
	cmd.Env = turn.environ(cmd.Env)
	e.mu.Unlock()
	dir, err := turn.place(ctx, cmd.Env, cmd.Dir, files)
	e.mu.Lock()
	if err != nil {
		return err
	}
	if e.stopRequested {
		return context.Canceled
	}
	cmd.Dir = dir
	return nil
}

// agentTurn returns the turn for the command of an agent.run CLI, or nil
// for a step that is no chat step.
func (t *chatTurn) agentTurn() *agentcli.Turn {
	if t == nil {
		return nil
	}
	turn := t.turn
	return &turn
}

// args returns the arguments that a harness.run CLI gets after its own.
func (t *chatTurn) args() []string {
	if t == nil {
		return nil
	}
	return t.adapter.Args(t.turn)
}

// environ returns env without the variables that make the CLI select,
// fork, or move a session, and with those that each turn sets.
func (t *chatTurn) environ(env []string) []string {
	if t == nil {
		return env
	}
	env = slices.DeleteFunc(env, func(entry string) bool {
		key, _, _ := strings.Cut(entry, "=")
		return t.adapter.RefusesEnv(key)
	})
	return append(env, t.adapter.SetEnv...)
}

// place puts the files of the head where the CLI reads them when it runs
// with env in workDir, and returns the working directory that the CLI runs
// in. A step that is no chat step runs its CLI in workDir. files are those
// of the attempt, which can hold the folder that the CLI reads.
func (t *chatTurn) place(ctx context.Context, env []string, workDir string, files *attemptFiles) (string, error) {
	if t == nil {
		return workDir, nil
	}
	if t.adapter.RealWorkDir || t.adapter.KeepsSetup {
		var err error
		if workDir, err = realDir(workDir); err != nil {
			return "", fmt.Errorf("chat: resolve the working directory: %w", err)
		}
	}
	placement, err := t.adapter.Place(env, workDir)
	if err != nil {
		return "", fmt.Errorf("chat: place the conversation: %w", err)
	}
	return workDir, t.fill(ctx, workDir, placement, files.holding(placement.Dir), "")
}

// realDir returns the absolute path of dir with every symbolic link resolved.
func realDir(dir string) (string, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(dir)
}

// placeInSandbox is place for a CLI that runs in a sandbox. The files are in a
// private folder of the attempt of files on this host, which the CLI finds
// through the shares that placeInSandbox returns. So the sandbox keeps nothing
// of the conversation, and no program of it can lead Dagu to another folder of
// this host with a link.
func (t *chatTurn) placeInSandbox(ctx context.Context, env []string, workDir string, files *attemptFiles) ([]client.Share, error) {
	if t == nil {
		return nil, nil
	}
	placement, err := t.adapter.Place(env, workDir)
	if err != nil {
		return nil, fmt.Errorf("chat: place the conversation: %w", err)
	}
	private, err := files.newDir(files.prefix + "chat-")
	if err != nil {
		return nil, fmt.Errorf("chat: make the folder of the conversation: %w", err)
	}
	dir := filepath.Join(private, "conversation")
	if err := t.fill(ctx, workDir, agentcli.Placement{Dir: dir, Folder: placement.Folder}, private, files.holding(placement.Dir)); err != nil {
		return nil, err
	}
	shares := []client.Share{{Path: placement.Dir, Source: dir}}
	if t.adapter.Discard == nil {
		return shares, nil
	}
	for _, name := range t.adapter.Discard(t.turn.ID) {
		state := filepath.Join(private, "state", filepath.FromSlash(name))
		if err := os.MkdirAll(state, 0o700); err != nil {
			return nil, fmt.Errorf("chat: make the folder of the state of the turn: %w", err)
		}
		shares = append(shares, client.Share{Path: filepath.Join(placement.StateDir, filepath.FromSlash(name)), Source: state})
	}
	return shares, nil
}

// checkFolder returns what reads each line of the stdout of the CLI of the turn
// until one reports the folder that the CLI works in. When that is not the folder
// of the turn, it stops the CLI with stop, so that the CLI does no work there, and
// the turn has an error in strayed. It is nil for a CLI that needs no check.
func (t *chatTurn) checkFolder(stop func()) func(line []byte) {
	if t == nil || t.adapter.WorkDirOf == nil {
		return nil
	}
	reported := false
	return func(line []byte) {
		if reported {
			return
		}
		var dir string
		if dir, reported = t.adapter.WorkDirOf(line); reported && !sameFolder(dir, t.workDir) {
			t.strayed = fmt.Errorf("chat: the CLI continues the conversation in %q, not in the working directory %q", dir, t.workDir)
			stop()
		}
	}
}

// folderError returns the error of a CLI that worked in another folder than that
// of the turn. The caller waits for the last call of what checkFolder returned.
func (t *chatTurn) folderError() error {
	if t == nil {
		return nil
	}
	return t.strayed
}

// sameFolder reports whether a and b are paths of one folder.
func sameFolder(a, b string) bool {
	if a == b {
		return true
	}
	first, err := os.Stat(a)
	if err != nil {
		return false
	}
	second, err := os.Stat(b)
	return err == nil && os.SameFile(first, second)
}

// fill records the folders of placement in the journal of the turns, with
// attemptDir, the private folder of the attempt that holds them, if any, and
// homeDir, that of a CLI in a sandbox, if any. It puts the files of the head
// there for a CLI that runs in workDir.
func (t *chatTurn) fill(ctx context.Context, workDir string, placement agentcli.Placement, attemptDir, homeDir string) error {
	var err error
	if t.placed, err = agentturn.NewJournal(config.GetConfig(ctx).Paths.HostDataDir()).Begin(ctx, agentturn.Files{
		CLI: t.cli, Conversation: t.turn.ID, Dir: filepath.Join(placement.Dir, filepath.FromSlash(placement.Folder)),
		StateDir: placement.StateDir, AttemptDir: attemptDir, HomeDir: homeDir,
	}); err != nil {
		return fmt.Errorf("chat: %w", err)
	}
	t.workDir, t.dir, t.folder = workDir, placement.Dir, placement.Folder
	root, err := t.openFolder()
	if err != nil {
		return fmt.Errorf("chat: open the folder of the conversation: %w", err)
	}
	defer func() { _ = root.Close() }()
	t.rewritten = map[string]string{}
	var setup []byte
	if _, err := t.conv.ReadFiles(ctx, func(file dagrun.ConversationFile, data io.Reader) error {
		if t.adapter.KeepsSetup && file.Name == turnSetupFile {
			var err error
			setup, err = io.ReadAll(data)
			return err
		}
		return writeConversationFile(root, file.Name, func(w io.Writer) error {
			if t.adapter.Rewrite == nil {
				_, err := io.Copy(w, data)
				return err
			}
			placed := sha256.New()
			err := t.adapter.Rewrite(io.MultiWriter(w, placed), file.Name, data, agentcli.Continuation{
				ID: t.turn.ID, Driven: !t.harness, Connected: t.connected,
				WorkDir: workDir, Effort: t.effort, System: t.system, SkillList: t.skillList,
			})
			t.rewritten[file.Name] = hex.EncodeToString(placed.Sum(nil))
			return err
		})
	}); err != nil {
		return fmt.Errorf("chat: place the conversation: %w", err)
	}
	if t.adapter.KeepsSetup {
		return t.checkSetup(setup, workDir)
	}
	return nil
}

// checkSetup sets the setup of a first turn, which runs in workDir. It checks a
// later turn against kept, the setup in the store, and fails one for which the
// CLI would keep what the turn cannot have.
func (t *chatTurn) checkSetup(kept []byte, workDir string) error {
	if !t.turn.Resume {
		var err error
		if t.setup, err = json.Marshal(turnSetup{WorkDir: workDir, HarnessRun: t.harness}); err != nil {
			return fmt.Errorf("chat: write the setup of the conversation: %w", err)
		}
		return nil
	}
	var first turnSetup
	if err := json.Unmarshal(kept, &first); err != nil {
		return fmt.Errorf("chat: read the setup of the conversation: %w", err)
	}
	switch {
	case first.HarnessRun && !t.harness:
		return fmt.Errorf("chat: %s keeps every tool that it has in harness.run, where the conversation began, so no agent.run step can continue it; use harness.run for this step, or agent.run for the first one", t.cli)
	case t.shell && first.WorkDir != workDir:
		return fmt.Errorf("chat: %s runs the commands of a conversation in the working directory of its first turn, %s, and this step runs in %s; set the same working_dir for each step of the conversation",
			t.cli, first.WorkDir, workDir)
	}
	return nil
}

// openFolder opens the folder of the files of the conversation, to which no link
// of the CLI leads Dagu out of its own folder.
func (t *chatTurn) openFolder() (*os.Root, error) {
	root, err := os.OpenRoot(t.dir)
	if err != nil || t.folder == "" {
		return root, err
	}
	defer func() { _ = root.Close() }()
	return root.OpenRoot(filepath.FromSlash(t.folder))
}

// writeConversationFile makes the new file name, a slash path in root,
// owner-only, with what write writes. It never follows a link that the CLI left
// at name.
func writeConversationFile(root *os.Root, name string, write func(w io.Writer) error) error {
	rel := filepath.FromSlash(name)
	if err := root.MkdirAll(filepath.Dir(rel), 0o700); err != nil {
		return err
	}
	file, err := root.OpenFile(rel, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	err = write(file)
	return errors.Join(err, file.Close())
}

// keep keeps the turn of a CLI that exited on its own: what the CLI
// appended to each file of the head, each file it wrote whole, and the
// record of the turn with reply, masked by mask, as is its prompt. A turn
// that cannot be kept keeps nothing and fails. The turn of a CLI that Dagu
// ended keeps nothing. succeeded tells whether the step accepts the turn.
func (t *chatTurn) keep(ctx context.Context, succeeded bool, reply string, mask func(string) string) error {
	if t == nil {
		return nil
	}
	if t.dir == "" || !t.exited {
		t.release(ctx)
		return nil
	}
	// The CLI has exited, so a timeout that expires now does not undo it.
	ctx = context.WithoutCancel(ctx)
	if t.turn.ID == "" {
		var err error
		if t.turn.ID, t.folder, err = t.adapter.Find(os.DirFS(t.dir)); err != nil {
			t.release(ctx)
			return fmt.Errorf("chat: %w", err)
		}
	}
	root, err := t.openFolder()
	if err != nil {
		t.release(ctx)
		return fmt.Errorf("chat: open the folder of the conversation: %w", err)
	}
	defer func() { _ = root.Close() }()
	names, err := t.adapter.Files(root.FS(), t.turn.ID)
	if err == nil && len(names) == 0 {
		err = errNoConversationFile
	}
	if err != nil {
		t.release(ctx)
		return fmt.Errorf("chat: %w", err)
	}
	updates, closeFiles, err := t.collect(root, names)
	defer closeFiles()
	if err != nil {
		t.release(ctx)
		return fmt.Errorf("chat: read the files of the conversation: %w", err)
	}
	if t.setup != nil {
		updates = append(updates, dagrun.ConversationFileUpdate{Name: turnSetupFile, Data: bytes.NewReader(t.setup)})
	}
	record := t.record
	record.SessionID = t.turn.ID
	record.Prompt, record.Reply, record.Succeeded = mask(record.Prompt), mask(reply), succeeded
	record.Host, _ = os.Hostname()
	record.EndedAt = time.Now().UTC()
	if _, err := t.conv.KeepTurn(ctx, dagrun.KeepTurnRequest{TurnID: t.activeID, Files: updates, Turn: record}); err != nil {
		t.release(ctx)
		return fmt.Errorf("chat: keep the turn: %w", err)
	}
	t.ended = true
	return nil
}

// collect returns the updates of the files names of root that the CLI holds:
// the bytes past the head of a file whose bytes at the head did not
// change, and each other file whole. Each update reads its file when
// KeepTurn reads it, so one file is open at a time. closeFiles closes the
// files that the updates opened.
func (t *chatTurn) collect(root *os.Root, names []string) (updates []dagrun.ConversationFileUpdate, closeFiles func(), err error) {
	var readers []*fileReader
	closeFiles = func() {
		for _, reader := range readers {
			_ = reader.Close()
		}
	}
	for _, name := range names {
		update, changed, err := t.fileUpdate(root, name)
		if err != nil {
			return nil, closeFiles, err
		}
		if changed {
			readers = append(readers, update.Data.(*fileReader))
			updates = append(updates, update)
		}
	}
	return updates, closeFiles, nil
}

// fileUpdate returns the update of the file name of the CLI in root, and
// false for a file that the CLI did not change.
func (t *chatTurn) fileUpdate(root *os.Root, name string) (dagrun.ConversationFileUpdate, bool, error) {
	reader := &fileReader{root: root, name: filepath.FromSlash(name)}
	update := dagrun.ConversationFileUpdate{Name: name, Data: reader}
	i := slices.IndexFunc(t.head.Files, func(f dagrun.ConversationFile) bool { return f.Name == name })
	if i < 0 {
		return update, true, nil
	}
	at := t.head.Files[i]
	file, err := fileutil.OpenInRoot(root, reader.name)
	if err != nil {
		return update, false, err
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil {
		return update, false, err
	}
	hash := sha256.New()
	if info.Size() >= at.Size {
		if _, err := io.CopyN(hash, file, at.Size); err != nil {
			return update, false, err
		}
		if hex.EncodeToString(hash.Sum(nil)) == at.SHA256 {
			// The file is at the end of its bytes at the head.
			update.Append, reader.offset = true, at.Size
			return update, info.Size() > at.Size, nil
		}
	}
	placed, ok := t.rewritten[name]
	if !ok {
		return update, true, nil
	}
	// A CLI that ended early can have left the file as Rewrite made it. The
	// store then keeps its own form, from which Rewrite starts again.
	if _, err := io.Copy(hash, file); err != nil {
		return update, false, err
	}
	return update, hex.EncodeToString(hash.Sum(nil)) != placed, nil
}

// fileReader reads the file name of root from offset. It opens the file
// at its first read and closes it at its end.
type fileReader struct {
	root   *os.Root
	name   string
	offset int64
	file   *os.File
	ended  bool
}

func (r *fileReader) Read(p []byte) (int, error) {
	if r.ended {
		return 0, io.EOF
	}
	if r.file == nil {
		file, err := fileutil.OpenInRoot(r.root, r.name)
		if err != nil {
			return 0, err
		}
		if _, err := file.Seek(r.offset, io.SeekStart); err != nil {
			_ = file.Close()
			return 0, err
		}
		r.file = file
	}
	n, err := r.file.Read(p)
	if errors.Is(err, io.EOF) {
		r.ended = true
		_ = r.Close()
	}
	return n, err
}

// Close closes the file while it is open.
func (r *fileReader) Close() error {
	if r.file == nil {
		return nil
	}
	err := r.file.Close()
	r.file = nil
	return err
}

// release ends a turn that keeps nothing, also after the step's timeout
// or stop ended ctx.
func (t *chatTurn) release(ctx context.Context) {
	if t.ended {
		return
	}
	t.ended = true
	if err := t.conv.ReleaseTurn(context.WithoutCancel(ctx), t.activeID); err != nil && !errors.Is(err, dagrun.ErrTurnNotActive) {
		// The next turn of the step replaces a turn left active.
		_, _ = fmt.Fprintf(t.log, "chat: the turn was not released: %v\n", err)
	}
}

// started records pid, the process of the CLI of the turn.
func (t *chatTurn) started(pid int) {
	if t == nil {
		return
	}
	if err := t.placed.Started(pid); err != nil {
		_, _ = fmt.Fprintf(t.log, "chat: the process of the CLI was not recorded: %v\n", err)
	}
}

// close releases a turn that was not kept and removes the files of the
// conversation, the session state, and the folders that the turn made from
// the CLI's folders. What it cannot remove stays in the journal of the
// turns, for the next sweep.
func (t *chatTurn) close(ctx context.Context) {
	if t == nil {
		return
	}
	t.release(ctx)
	if t.placed == nil {
		return
	}
	if err := t.placed.End(ctx); err != nil {
		_, _ = fmt.Fprintf(t.log, "chat: %v\n", err)
	}
}
