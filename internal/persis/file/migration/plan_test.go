// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

package migration

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dagucloud/dagu/v3/internal/cmn/config"
	"github.com/dagucloud/dagu/v3/internal/persis/file/namespacerecord"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// v2Install returns the configuration of a v2 install in root, with the
// paths v2 derives by default, the legacy suspend flags directory, and a
// queue defined in config.yaml, after the switch to namespaces.
func v2Install(root string) *config.Config {
	data := filepath.Join(root, "data")
	logs := filepath.Join(root, "logs")
	admin := filepath.Join(logs, "admin")
	cfg := &config.Config{}
	cfg.Queues.Config = []config.QueueConfig{{Name: "shared"}}
	cfg.Paths = config.PathsConfig{
		DAGsDir:               filepath.Join(root, "dags"),
		NamespacesDir:         filepath.Join(root, "namespaces"),
		DataDir:               data,
		LogDir:                logs,
		AdminLogsDir:          admin,
		EventStoreDir:         filepath.Join(admin, "events"),
		ArtifactDir:           filepath.Join(data, "artifacts"),
		DAGRunsDir:            filepath.Join(data, "dag-runs"),
		DAGRunWorkDir:         filepath.Join(data, "dag-run-work"),
		DAGStateDir:           filepath.Join(data, "dag-state"),
		QueueDir:              filepath.Join(data, "queue"),
		ProcDir:               filepath.Join(data, "proc"),
		SuspendFlagsDir:       filepath.Join(data, "suspend"),
		SuspendFlagsDirLegacy: filepath.Join(root, "suspend"),
		ViewsDir:              filepath.Join(data, "views"),
		ServiceRegistryDir:    filepath.Join(data, "service-registry"),
		UsersDir:              filepath.Join(data, "users"),
		APIKeysDir:            filepath.Join(data, "apikeys"),
		WebhooksDir:           filepath.Join(data, "webhooks"),
		WorkspacesDir:         filepath.Join(data, "workspaces"),
	}
	return cfg
}

// v2State maps each file of a v2 install, relative to its root, to where
// the default namespace's stores read it once migration is done. A file
// mapped to itself is server-wide state, state the migration does not own,
// or a legacy suspend flag that v2 copied into the primary directory, and
// stays. The items of a queue defined in config.yaml stay with the default
// namespace's queue.
var v2State = map[string]string{
	"data/dag-runs/etl/2026/01/02/run_1/status.jsonl":                  "data/namespaces/default/runs/etl/2026/01/02/run_1/status.jsonl",
	"data/dag-runs-ephemeral/etl/run_2/status.jsonl":                   "data/namespaces/default/state/dag-runs-ephemeral/etl/run_2/status.jsonl",
	"data/dag-run-work/etl/run_1/work.txt":                             "data/namespaces/default/state/dag-run-work/etl/run_1/work.txt",
	"logs/etl/run_1.log":                                               "data/namespaces/default/logs/etl/run_1.log",
	"logs/admin/audit/2026-01-02.jsonl":                                "logs/admin/audit/2026-01-02.jsonl",
	"logs/admin/events/2026-01-02.jsonl":                               "data/namespaces/default/state/events/2026-01-02.jsonl",
	"data/artifacts/etl/run_1/report.md":                               "data/namespaces/default/artifacts/etl/run_1/report.md",
	"data/proc/etl/etl/proc_1":                                         "data/namespaces/default/state/proc/etl/etl/proc_1",
	"data/queue/etl/item_low_20260102_000000_000000000Z_run_3.json":    "data/namespaces/default/state/queue/etl/item_low_20260102_000000_000000000Z_run_3.json",
	"data/queue/shared/item_low_20260102_000000_000000000Z_run_4.json": "data/namespaces/default/state/queue/shared/item_low_20260102_000000_000000000Z_run_4.json",
	"data/suspend/etl.suspend":                                         "data/namespaces/default/state/suspend/etl.suspend",
	"suspend/etl.suspend":                                              "suspend/etl.suspend",
	"suspend/old.suspend":                                              "data/namespaces/default/state/suspend/old.suspend",
	"data/dag-state/etl.json":                                          "data/namespaces/default/state/dag-state/etl.json",
	"data/views/v1.json":                                               "data/namespaces/default/state/views/v1.json",
	"data/dag-settings/etl.json":                                       "data/namespaces/default/state/dag-settings/etl.json",
	"data/dag-pins/u1.json":                                            "data/namespaces/default/state/dag-pins/u1.json",
	"data/secrets/token.json":                                          "data/namespaces/default/settings/secrets/token.json",
	"data/profiles/prod.json":                                          "data/namespaces/default/settings/profiles/prod.json",
	"data/webhooks/w1.json":                                            "data/namespaces/default/settings/webhooks/w1.json",
	"data/webhook-dag-claims/etl.json":                                 "data/namespaces/default/settings/webhook-dag-claims/etl.json",
	"data/backfills/b1.json":                                           "data/namespaces/default/state/backfills/b1.json",
	"data/cache/dag-index/index.json":                                  "data/namespaces/default/state/cache/dag-index/index.json",
	"data/notifications/routes/etl.json":                               "data/namespaces/default/settings/notifications/routes/etl.json",
	"data/notifications/channels/slack.json":                           "data/namespaces/default/settings/notifications/channels/slack.json",
	"data/notifications/workspace.json":                                "data/notifications/workspace.json",
	"data/notifications/monitor-state.json":                            "data/namespaces/default/state/notifications/monitor-state.json",
	"data/incidents/policies/etl.json":                                 "data/namespaces/default/settings/incidents/policies/etl.json",
	"data/incidents/providers/pager.json":                              "data/namespaces/default/settings/incidents/providers/pager.json",
	"data/scheduler/dags/etl.json":                                     "data/namespaces/default/state/scheduler/dags/etl.json",
	"data/scheduler/paused.json":                                       "data/scheduler/paused.json",
	"data/scheduler/locks/.dagu_lock/heartbeat":                        "data/scheduler/locks/.dagu_lock/heartbeat",
	"data/users/u1.json":                                               "data/users/u1.json",
	"data/namespaces/default/library/runs/lib/status.jsonl":            "data/namespaces/default/library/runs/lib/status.jsonl",
}

// TestRunMovesV2State proves that every store of the default namespace finds
// its v2 state after migration, and that server-wide state and the default
// namespace's library stay.
// Migration moves state by rename, by copy to another file system, and
// resumes a plan that a killed process left.
func TestRunMovesV2State(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		run  func(t *testing.T, cfg *config.Config)
	}{
		{name: "Rename", run: func(t *testing.T, cfg *config.Config) {
			require.NoError(t, newStateMigrator(t, cfg).Run(context.Background()))
		}},
		{name: "CopyToOtherFileSystem", run: func(t *testing.T, cfg *config.Config) {
			m := newStateMigrator(t, cfg)
			m.mover.sameFileSystem = otherFileSystem
			require.NoError(t, m.Run(context.Background()))
		}},
		{name: "ResumeAfterKill", run: func(t *testing.T, cfg *config.Config) {
			first := newStateMigrator(t, cfg)
			first.afterMove = func(index int) error {
				if index == 3 {
					return errKilled
				}
				return nil
			}
			require.ErrorIs(t, first.Run(context.Background()), errKilled)
			resumed := newStateMigrator(t, cfg)
			resumed.planMoves = refusePlanOf(t, firstPlanVersion, resumed.planMoves)
			require.NoError(t, resumed.Run(context.Background()))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			cfg := v2Install(root)
			for from := range v2State {
				writeFile(t, filepath.Join(root, from))
			}

			tc.run(t, cfg)

			for from, to := range v2State {
				assert.FileExists(t, filepath.Join(root, to))
				if from != to {
					assert.NoFileExists(t, filepath.Join(root, from))
				}
			}
			for _, dir := range []string{"data/dag-runs", "data/artifacts", "data/secrets"} {
				assert.NoDirExists(t, filepath.Join(root, dir))
			}
		})
	}
}

// With paths.log_dir set, the default namespace's logs move into
// <log_dir>/namespaces/default/, and the library's directory set apart
// there stays.
func TestRunMovesWithinSetApartDir(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	cfg := v2Install(root)
	cfg.Paths.Explicit.LogDir = true
	writeFile(t, filepath.Join(root, "logs", "etl", "run_1.log"))
	writeFile(t, filepath.Join(root, "logs", "namespaces", "default.library", "lib", "run.log"))

	require.NoError(t, newStateMigrator(t, cfg).Run(context.Background()))

	assert.FileExists(t, filepath.Join(root, "logs", "namespaces", "default", "etl", "run_1.log"))
	assert.FileExists(t, filepath.Join(root, "logs", "namespaces", "default.library", "lib", "run.log"))
	assert.NoDirExists(t, filepath.Join(root, "logs", "etl"))
}

// The wrapper of the Windows service keeps its logs in the log directory and
// holds them open, so a move of one would fail. The log of a sub-DAG run that
// ran in the process of its parent lies beside them, and moves.
func TestRunLeavesServiceLogs(t *testing.T) {
	t.Parallel()
	for name, adminLogs := range map[string]string{
		"AdminLogsInside":  filepath.Join("logs", "admin"),
		"AdminLogsOutside": "admin",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			cfg := v2Install(root)
			cfg.Paths.AdminLogsDir = filepath.Join(root, adminLogs)
			cfg.Paths.EventStoreDir = filepath.Join(cfg.Paths.AdminLogsDir, "events")
			logs := filepath.Join(root, "logs")
			serviceLogs := []string{"dagu-service.err.log", "dagu-service.out.log", "dagu-service.wrapper.log"}
			for _, name := range append(serviceLogs, "sub_1.log", filepath.Join("etl", "run_1.log")) {
				writeFile(t, filepath.Join(logs, name))
			}

			require.NoError(t, newStateMigrator(t, cfg).Run(context.Background()))

			moved := filepath.Join(root, "data", "namespaces", "default", "logs")
			for _, name := range serviceLogs {
				assert.FileExists(t, filepath.Join(logs, name))
				assert.NoFileExists(t, filepath.Join(moved, name))
			}
			assert.FileExists(t, filepath.Join(moved, "sub_1.log"))
			assert.FileExists(t, filepath.Join(moved, "etl", "run_1.log"))
			assert.NoDirExists(t, filepath.Join(logs, "etl"))
		})
	}
}

// A DAG named like the folder of namespaces in a path set apart keeps its
// state, which moves out of that folder. The namespaces' state there stays.
func TestRunMovesDAGNamedNamespaces(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	cfg := v2Install(root)
	cfg.Paths.Explicit.LogDir = true
	cfg.Paths.Explicit.DAGRunsDir = true
	runs := cfg.Paths.DAGRunsDir
	run := filepath.Join("namespaces", "dag-runs", "2026", "01", "02", "run_1", "status.jsonl")
	writeFile(t, filepath.Join(runs, run))
	writeFile(t, filepath.Join(cfg.Paths.LogDir, "namespaces", "dag-run_1", "run.log"))
	library := filepath.Join(runs, "namespaces", "default.library", "lib", "status.jsonl")
	writeFile(t, library)
	other := filepath.Join(runs, "namespaces", "ops")
	require.NoError(t, namespacerecord.Write(other, namespacerecord.Record{ID: "0f8e2c1a-5b7d-4e2f-9a61-3c4d5e6f7a8b", Name: "ops"}))

	require.NoError(t, newStateMigrator(t, cfg).Run(context.Background()))

	assert.FileExists(t, filepath.Join(runs, "namespaces", "default", run))
	assert.NoFileExists(t, filepath.Join(runs, run))
	assert.FileExists(t, filepath.Join(cfg.Paths.LogDir, "namespaces", "default", "namespaces", "dag-run_1", "run.log"))
	assert.FileExists(t, library)
	assert.DirExists(t, other)
}

// A v2 directory that is a symbolic link to another disk moves as a link,
// on any file system, so its state stays on that disk and the namespace's
// stores reach it. A relative link keeps reaching its target from its new
// place, also when it climbs out of a linked data directory, which the
// system resolves from the directory the link leads to.
func TestRunMovesSymlinkedDirAsLink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("creating symbolic links needs a privilege on Windows")
	}
	t.Parallel()
	for _, tc := range []struct {
		name       string
		otherDisk  bool
		linkedData bool
	}{
		{name: "SameFileSystem"},
		{name: "OtherFileSystem", otherDisk: true},
		{name: "LinkedDataDir", linkedData: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			cfg := v2Install(root)
			// The link's "../disk" is resolved from the real data directory.
			physical := cfg.Paths.DataDir
			if tc.linkedData {
				physical = filepath.Join(root, "phys", "data")
				require.NoError(t, os.MkdirAll(physical, 0o750))
				require.NoError(t, os.Symlink(physical, cfg.Paths.DataDir))
			}
			disk := filepath.Join(filepath.Dir(physical), "disk", "dag-runs")
			writeFile(t, filepath.Join(disk, "etl", "status.jsonl"))
			require.NoError(t, os.MkdirAll(cfg.Paths.DataDir, 0o750))
			require.NoError(t, os.Symlink(filepath.Join("..", "disk", "dag-runs"), cfg.Paths.DAGRunsDir))

			m := newStateMigrator(t, cfg)
			if tc.otherDisk {
				m.mover.sameFileSystem = otherFileSystem
			}
			require.NoError(t, m.Run(context.Background()))

			runs := filepath.Join(cfg.Paths.DataDir, "namespaces", "default", "runs")
			assert.FileExists(t, filepath.Join(runs, "etl", "status.jsonl"))
			info, err := os.Lstat(runs)
			require.NoError(t, err)
			assert.NotZero(t, info.Mode()&os.ModeSymlink, "the runs stay on their disk")
			assert.FileExists(t, filepath.Join(disk, "etl", "status.jsonl"))
			assert.NoFileExists(t, cfg.Paths.DAGRunsDir)
		})
	}
}

// A link that leads nowhere in place of a folder of records, as while its
// disk is away, does not stop the migration. It stays where v2 reads it, and
// the report lists it.
func TestRunLeavesLinkThatLeadsNowhere(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("creating symbolic links needs a privilege on Windows")
	}
	t.Parallel()
	in := newWorkspaceInstall(t)
	notifications := filepath.Join(in.cfg.Paths.DataDir, "notifications")
	link := filepath.Join(notifications, "routes")
	require.NoError(t, os.MkdirAll(notifications, 0o750))
	require.NoError(t, os.Symlink(filepath.Join(in.root, "disk", "routes"), link))

	require.NoError(t, newStateMigrator(t, in.cfg).Run(context.Background()))

	_, err := os.Lstat(link)
	require.NoError(t, err)
	report, _, err := ReadReport(in.cfg)
	require.NoError(t, err)
	moved := slices.IndexFunc(report.Moves, func(mv ReportMove) bool { return mv.From == notifications })
	require.GreaterOrEqual(t, moved, 0)
	assert.Equal(t, []string{link}, report.Moves[moved].Stays)
}

// A linked v2 directory that holds state that stays, as the log directory
// holds the admin logs, keeps the namespace's entries on the disk it leads
// to: they move beside the admin logs into the directory a namespace's state
// set apart there takes, and the namespace's directory links to it.
func TestRunKeepsSplitLinkedDirOnItsDisk(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("creating symbolic links needs a privilege on Windows")
	}
	t.Parallel()
	root := t.TempDir()
	cfg := v2Install(root)
	disk := filepath.Join(root, "disk", "logs")
	writeFile(t, filepath.Join(disk, "etl", "run_1.log"))
	writeFile(t, filepath.Join(disk, "namespaces", "run_2.log"))
	writeFile(t, filepath.Join(disk, "admin", "audit", "a.jsonl"))
	require.NoError(t, os.Symlink(disk, cfg.Paths.LogDir))

	require.NoError(t, newStateMigrator(t, cfg).Run(context.Background()))

	logs := filepath.Join(cfg.Paths.DataDir, "namespaces", "default", "logs")
	assert.FileExists(t, filepath.Join(logs, "etl", "run_1.log"))
	assert.FileExists(t, filepath.Join(logs, "namespaces", "run_2.log"), "a DAG named namespaces keeps its logs")
	assert.FileExists(t, filepath.Join(disk, "namespaces", "default", "etl", "run_1.log"), "the logs stay on their disk")
	assert.FileExists(t, filepath.Join(cfg.Paths.LogDir, "admin", "audit", "a.jsonl"))
	assert.NoDirExists(t, filepath.Join(disk, "etl"))
}

// Links among the entries of a directory keep leading where they led after the
// migration, and again in v2 after an undo, also when their disk is away
// during both. A link to something that moves along keeps its relative
// target, and any other one gets an absolute target. The links open the
// directory to nobody.
func TestRunKeepsLinksInMovedDir(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("creating symbolic links needs a privilege on Windows")
	}
	t.Parallel()
	for _, tc := range []struct {
		name string
		// setApart sets paths.dag_runs_dir, so the entries move one by one
		// into a directory inside it.
		setApart  bool
		otherDisk bool
	}{
		{name: "Rename"},
		{name: "SetApart", setApart: true},
		{name: "Copy", otherDisk: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			cfg := v2Install(root)
			cfg.Paths.Explicit.DAGRunsDir = tc.setApart
			v2Runs, disk := cfg.Paths.DAGRunsDir, filepath.Join(root, "disk")
			etl, report, away := filepath.Join(v2Runs, "etl"), filepath.Join(disk, "report"), filepath.Join(disk, "away")
			history := filepath.Join(cfg.Paths.ArtifactDir, "history")
			for _, dir := range []string{etl, report, away, history} {
				writeFile(t, filepath.Join(dir, "marker"))
			}
			type link struct {
				path, target, leadsTo string
				// along reports that what the link leads to moves along.
				along bool
			}
			links := []link{
				{"alias", "etl", etl, true},
				{"alias-of-alias", "alias", etl, true},
				{"etl/latest", "../etl", etl, true},
				{"report", "../../disk/report", report, false},
				{"away", "../../disk/away", away, false},
			}
			if !tc.setApart {
				// The artifacts stay beside the runs.
				links = append(links, link{"history", "../artifacts/history", history, true})
			}
			if tc.otherDisk {
				// Only a copy looks below the entries.
				links = append(links, link{"etl/report", "../../../disk/report", report, false})
			}
			for _, l := range links {
				require.NoError(t, os.Symlink(l.target, filepath.Join(v2Runs, l.path)))
			}
			requireLinks := func(runs string) {
				t.Helper()
				for _, l := range links {
					marker, err := os.ReadFile(filepath.Join(runs, l.path, "marker"))
					require.NoError(t, err)
					assert.Equal(t, filepath.Join(l.leadsTo, "marker"), string(marker), l.path)
					target, err := os.Readlink(filepath.Join(runs, l.path))
					require.NoError(t, err)
					if l.along {
						assert.Equal(t, l.target, target, l.path)
					}
				}
			}
			requireLinks(v2Runs)
			require.NoError(t, os.Chmod(v2Runs, 0o700)) //nolint:gosec // a directory of the test
			parked := away + ".parked"

			m := newStateMigrator(t, cfg)
			if tc.otherDisk {
				m.mover.sameFileSystem = otherFileSystem
			}
			require.NoError(t, os.Rename(away, parked))
			require.NoError(t, m.Run(context.Background()))
			require.NoError(t, os.Rename(parked, away))
			paths, err := cfg.NamespacePaths("default")
			require.NoError(t, err)
			requireLinks(paths.DAGRunsDir)
			if !tc.setApart {
				info, err := os.Stat(paths.DAGRunsDir)
				require.NoError(t, err)
				assert.Equal(t, os.FileMode(0o700), info.Mode().Perm())
			}

			require.NoError(t, os.Rename(away, parked))
			_, err = NewUndo(cfg, &fakeServices{}).Run(context.Background())
			require.NoError(t, err)
			require.NoError(t, os.Rename(parked, away))
			requireLinks(v2Runs)
		})
	}
}

// Migration waits until no run's process is live before it plans or moves
// anything, and reports the runs it waits for: runs it cancelled with
// StopRuns, and runs that finish on their own with AwaitRuns.
func TestRunWaitsForRuns(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		runs  func(func(context.Context) ([]string, error)) Runs
		phase Phase
	}{
		{name: "StopRuns", runs: func(live func(context.Context) ([]string, error)) Runs {
			return StopRuns(func(ctx context.Context) ([]string, []string, error) {
				runs, err := live(ctx)
				return runs, nil, err
			})
		}, phase: phaseStoppingRuns},
		{name: "AwaitRuns", runs: func(live func(context.Context) ([]string, error)) Runs {
			return AwaitRuns(live, cancelsNoRun)
		}, phase: phaseWaitingForRuns},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			cfg := v2Install(root)
			writeFile(t, filepath.Join(root, "data", "dag-runs", "etl", "status.jsonl"))
			m := newStateMigrator(t, cfg)
			ticks := make(chan time.Time)
			m.pollTicks = func() (<-chan time.Time, func()) { return ticks, func() {} }
			var exited atomic.Bool
			m.runs = tc.runs(func(context.Context) ([]string, error) {
				if exited.Load() {
					return nil, nil
				}
				return []string{"etl:run_1"}, nil
			})
			planned := m.planMoves
			m.planMoves = func(ctx context.Context, version int) ([]move, error) {
				assert.True(t, exited.Load(), "planned while a run was live")
				return planned(ctx, version)
			}

			done := runAsync(m)
			tickWaiting(t, ticks, done)
			assert.Equal(t, Progress{Phase: tc.phase, WaitingFor: []string{"etl:run_1"}}, m.Progress())
			assert.DirExists(t, filepath.Join(root, "data", "dag-runs"))

			exited.Store(true)
			require.NoError(t, tickUntilDone(ticks, done))
			assert.FileExists(t, filepath.Join(root, "data", "namespaces", "default", "runs", "etl", "status.jsonl"))
		})
	}
}

// A stop that arrives while migration waits for runs moves nothing, even
// when the last run exits at that moment.
func TestRunStopsWhileWaitingForRuns(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	cfg := v2Install(root)
	writeFile(t, filepath.Join(root, "data", "dag-runs", "etl", "status.jsonl"))
	m := newStateMigrator(t, cfg)
	ctx, cancel := context.WithCancel(context.Background())
	m.runs = AwaitRuns(func(context.Context) ([]string, error) {
		cancel()
		return nil, nil
	}, cancelsNoRun)

	require.ErrorIs(t, m.Run(ctx), context.Canceled)
	assert.FileExists(t, filepath.Join(root, "data", "dag-runs", "etl", "status.jsonl"))
}

// A migration that waits for runs cancels none until it is asked to. Then,
// from its next check, it cancels each run still live, here the one of two
// that did not end meanwhile, waits for its process to exit, and reports it
// as cancelled. Asking again changes nothing.
func TestRunCancelsAwaitedRunsOnRequest(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	cfg := v2Install(root)
	writeFile(t, filepath.Join(root, "data", "dag-runs", "etl", "status.jsonl"))
	runs := &fakeRuns{live: []string{"etl:run_1", "etl:run_2"}}
	m := New(cfg, &fakeServices{}, AwaitRuns(runs.list, runs.stop))
	ticks := make(chan time.Time)
	m.pollTicks = func() (<-chan time.Time, func()) { return ticks, func() {} }

	done := runAsync(m)
	tickWaiting(t, ticks, done)
	runs.set("etl:run_1")
	tickWaiting(t, ticks, done)
	tickWaiting(t, ticks, done)
	assert.Equal(t, Progress{Phase: phaseWaitingForRuns, WaitingFor: []string{"etl:run_1"}}, m.Progress())
	assert.Empty(t, runs.cancelledRuns())

	m.CancelRuns()
	m.CancelRuns()
	// The runs show as stopping at once, however long the next check takes.
	stopping := Progress{Phase: phaseStoppingRuns, WaitingFor: []string{"etl:run_1"}}
	assert.Equal(t, stopping, m.Progress())
	tickWaiting(t, ticks, done)
	tickWaiting(t, ticks, done)

	assert.Equal(t, stopping, m.Progress())
	assert.Equal(t, []string{"etl:run_1"}, runs.cancelledRuns())
	assert.DirExists(t, filepath.Join(root, "data", "dag-runs"), "nothing moves while the run's process lives")
	runs.set()
	require.NoError(t, tickUntilDone(ticks, done))
	report, found, err := ReadReport(cfg)
	require.NoError(t, err)
	require.True(t, found)
	require.NotEmpty(t, report.Attention)
	assert.Equal(t, attentionCancelledRun, report.Attention[0].Kind)
	assert.Equal(t, []string{"etl:run_1"}, report.Attention[0].Items)
}

// cancelsNoRun fails the migration that cancels a run.
func cancelsNoRun(context.Context) ([]string, []string, error) {
	return nil, nil, errors.New("cancelled a run")
}

// fakeRuns stands in for the runs whose process is live.
type fakeRuns struct {
	mu        sync.Mutex
	live      []string
	cancelled []string
}

func (f *fakeRuns) set(live ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.live = live
}

func (f *fakeRuns) list(context.Context) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.live), nil
}

// stop cancels each live run once, as dagu stop does, and returns the live
// runs and every run that it cancelled.
func (f *fakeRuns) stop(context.Context) ([]string, []string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, run := range f.live {
		if !slices.Contains(f.cancelled, run) {
			f.cancelled = append(f.cancelled, run)
		}
	}
	return slices.Clone(f.live), slices.Clone(f.cancelled), nil
}

func (f *fakeRuns) cancelledRuns() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.cancelled)
}

func newStateMigrator(t *testing.T, cfg *config.Config) *Migrator {
	t.Helper()
	return New(cfg, &fakeServices{}, noLiveRuns)
}

func writeFile(t *testing.T, path string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o750))
	require.NoError(t, os.WriteFile(path, []byte(path), 0o600))
}
