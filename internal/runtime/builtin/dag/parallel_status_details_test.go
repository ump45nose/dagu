// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

package dag

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"sync"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/dagucloud/dagu/v3/internal/cmn/logger"
	"github.com/dagucloud/dagu/v3/internal/dagrun"
	"github.com/dagucloud/dagu/v3/internal/ir"
	"github.com/dagucloud/dagu/v3/internal/runtime"
	"github.com/dagucloud/dagu/v3/internal/runtime/executor"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParallelStatusDetailsIdentifyChildRuns(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name          string
		runParamsList []executor.RunParams
		results       map[string]*ir.RunStatus
		want          []ir.NodeStatusDetail
	}{
		{
			name: "unique child names omit params",
			runParamsList: []executor.RunParams{
				{RunID: "run-a", DAGName: "bnci/_intraday.yaml", Params: "SUBDAG=bnci/_intraday.yaml RUN_MODE=test"},
				{RunID: "run-b", DAGName: "bnsu/_intraday.yaml", Params: "SUBDAG=bnsu/_intraday.yaml RUN_MODE=test"},
			},
			results: map[string]*ir.RunStatus{
				"run-a": {Name: "intraday-bnci", DAGRunID: "run-a", Status: ir.Failed},
				"run-b": {Name: "intraday-bnsu", DAGRunID: "run-b", Status: ir.Succeeded},
			},
			want: []ir.NodeStatusDetail{
				{Label: "intraday-bnci", Status: ir.NodeFailed},
				{Label: "intraday-bnsu", Status: ir.NodeSucceeded},
			},
		},
		{
			name: "resolved child names take precedence when checking uniqueness",
			runParamsList: []executor.RunParams{
				{RunID: "run-a", DAGName: "intraday", Params: "CUSTOMER=a"},
				{RunID: "run-b", DAGName: "intraday", Params: "CUSTOMER=b"},
			},
			results: map[string]*ir.RunStatus{
				"run-a": {Name: "intraday-a", DAGRunID: "run-a", Status: ir.Failed},
				"run-b": {Name: "intraday-b", DAGRunID: "run-b", Status: ir.Succeeded},
			},
			want: []ir.NodeStatusDetail{
				{Label: "intraday-a", Status: ir.NodeFailed},
				{Label: "intraday-b", Status: ir.NodeSucceeded},
			},
		},
		{
			name: "duplicate child names retain params",
			runParamsList: []executor.RunParams{
				{RunID: "run-a", DAGName: "child", Params: "CUSTOMER=a"},
				{RunID: "run-b", DAGName: "child", Params: "CUSTOMER=b"},
			},
			results: map[string]*ir.RunStatus{
				"run-a": {Name: "child", DAGRunID: "run-a", Params: "CUSTOMER=a", Status: ir.Failed},
				"run-b": {Name: "child", DAGRunID: "run-b", Params: "CUSTOMER=b", Status: ir.Succeeded},
			},
			want: []ir.NodeStatusDetail{
				{Label: "child (CUSTOMER=a)", Status: ir.NodeFailed},
				{Label: "child (CUSTOMER=b)", Status: ir.NodeSucceeded},
			},
		},
		{
			name: "missing child names use existing fallbacks",
			runParamsList: []executor.RunParams{
				{RunID: "run-a", Params: "CUSTOMER=a"},
				{RunID: "run-b"},
			},
			want: []ir.NodeStatusDetail{
				{Label: "CUSTOMER=a", Status: ir.NodeNotStarted},
				{Label: "run-b", Status: ir.NodeNotStarted},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			exec := &parallelExecutor{
				runParamsList: tt.runParamsList,
				states:        make(map[string]childState),
			}
			for runID, result := range tt.results {
				exec.states[runID] = childState{result: result}
			}

			assert.Equal(t, tt.want, exec.GetStatusDetails())
		})
	}
}

// A child run that ended keeps its status when a stop or a timeout ends the
// step. The status of any other tells whether it started, and what ended it.
func TestParallelStatusDetailsWhenStepEndsEarly(t *testing.T) {
	const (
		stepTimeout = time.Minute
		cleanUpTime = 5 * time.Second
	)
	succeeds := childEnds(&ir.RunStatus{Status: ir.Succeeded}, nil)
	waits := childEnds(&ir.RunStatus{Status: ir.Waiting}, nil)
	returnsNothing := childEnds(nil, syscall.EIO)
	retriesAfter := func(interval time.Duration) childAttempt {
		return childEnds(&ir.RunStatus{
			Status:             ir.Queued,
			PendingStepRetries: []ir.PendingStepRetry{{StepName: "work", Interval: interval}},
		}, nil)
	}
	runs := func(ctx context.Context) (*ir.RunStatus, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	runsAndReportsEnd := func(ctx context.Context) (*ir.RunStatus, error) {
		<-ctx.Done()
		return &ir.RunStatus{Status: ir.Aborted}, nil
	}
	endsWithRetryLeft := func(ctx context.Context) (*ir.RunStatus, error) {
		<-ctx.Done()
		return &ir.RunStatus{Status: ir.Aborted, PendingStepRetries: []ir.PendingStepRetry{{StepName: "work"}}}, nil
	}
	outlivesStep := func(ctx context.Context) (*ir.RunStatus, error) {
		<-ctx.Done()
		time.Sleep(2 * cleanUpTime)
		return &ir.RunStatus{Status: ir.Succeeded}, nil
	}

	const (
		succeeded  = ir.NodeSucceeded
		failed     = ir.NodeFailed
		aborted    = ir.NodeAborted
		waiting    = ir.NodeWaiting
		notStarted = ir.NodeNotStarted
	)
	for _, tt := range []struct {
		name          string
		maxConcurrent int
		// children holds the attempts of each child run, in order.
		children          [][]childAttempt
		stopped, timedOut []ir.NodeStatus
	}{
		{
			name:          "Running",
			maxConcurrent: 1,
			children:      [][]childAttempt{{succeeds}, {runs}, {succeeds}},
			stopped:       []ir.NodeStatus{succeeded, aborted, notStarted},
			timedOut:      []ir.NodeStatus{succeeded, failed, notStarted},
		},
		{
			name:          "RunningReportsEnd",
			maxConcurrent: 1,
			children:      [][]childAttempt{{succeeds}, {runsAndReportsEnd}, {succeeds}},
			stopped:       []ir.NodeStatus{succeeded, aborted, notStarted},
			timedOut:      []ir.NodeStatus{succeeded, aborted, notStarted},
		},
		{
			name:          "RunningEndsWithRetryLeft",
			maxConcurrent: 1,
			children:      [][]childAttempt{{succeeds}, {endsWithRetryLeft}, {succeeds}},
			stopped:       []ir.NodeStatus{succeeded, aborted, notStarted},
			timedOut:      []ir.NodeStatus{succeeded, aborted, notStarted},
		},
		{
			name:          "RunningOutlivesStep",
			maxConcurrent: 1,
			children:      [][]childAttempt{{succeeds}, {outlivesStep}, {succeeds}},
			stopped:       []ir.NodeStatus{succeeded, aborted, notStarted},
			timedOut:      []ir.NodeStatus{succeeded, failed, notStarted},
		},
		{
			name:          "CouldNotStart",
			maxConcurrent: 1,
			children:      [][]childAttempt{{returnsNothing}, {runs}, {succeeds}},
			stopped:       []ir.NodeStatus{failed, aborted, notStarted},
			timedOut:      []ir.NodeStatus{failed, failed, notStarted},
		},
		{
			name:          "WaitsForPerson",
			maxConcurrent: 1,
			children:      [][]childAttempt{{waits}, {runs}},
			stopped:       []ir.NodeStatus{aborted, aborted},
			timedOut:      []ir.NodeStatus{waiting, failed},
		},
		{
			name:          "WaitsForRetry",
			maxConcurrent: 1,
			children:      [][]childAttempt{{retriesAfter(time.Hour)}, {succeeds}},
			stopped:       []ir.NodeStatus{aborted, succeeded},
			timedOut:      []ir.NodeStatus{failed, succeeded},
		},
		{
			name:          "RetryRuns",
			maxConcurrent: 1,
			children:      [][]childAttempt{{retriesAfter(0), runs}, {succeeds}},
			stopped:       []ir.NodeStatus{aborted, succeeded},
			timedOut:      []ir.NodeStatus{failed, succeeded},
		},
		{
			name:          "RetryReturnedNothing",
			maxConcurrent: 2,
			children:      [][]childAttempt{{retriesAfter(0), returnsNothing}, {runs}},
			stopped:       []ir.NodeStatus{failed, aborted},
			timedOut:      []ir.NodeStatus{failed, failed},
		},
	} {
		start := func(t *testing.T) (*parallelExecutor, <-chan error) {
			exec, ctx := parallelStepOver(t, tt.maxConcurrent, cleanUpTime, tt.children)
			ctx, cancel := context.WithTimeout(ctx, stepTimeout)
			t.Cleanup(cancel)
			done := make(chan error, 1)
			go func() { done <- exec.Run(ctx) }()
			return exec, done
		}
		t.Run(tt.name+"/Stop", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				exec, done := start(t)
				time.Sleep(stepTimeout / 2)
				require.NoError(t, exec.Kill(syscall.SIGTERM))
				require.Error(t, <-done)
				synctest.Wait() // Each child run that the stop ends has returned.
				assert.Equal(t, tt.stopped, detailStatuses(exec))
				time.Sleep(stepTimeout) // Lets a child run that outlives the step end.
			})
		})
		t.Run(tt.name+"/Timeout", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				exec, done := start(t)
				require.ErrorIs(t, <-done, context.DeadlineExceeded)
				assert.Equal(t, tt.timedOut, detailStatuses(exec))
				time.Sleep(stepTimeout)
			})
		})
	}
}

func TestParallelStatusDetailsWhenStoppedBeforeStart(t *testing.T) {
	t.Parallel()

	exec, ctx := parallelStepOver(t, 1, 0, make([][]childAttempt, 2))
	require.NoError(t, exec.Kill(syscall.SIGTERM))
	require.Error(t, exec.Run(ctx))
	assert.Equal(t, []ir.NodeStatus{ir.NodeNotStarted, ir.NodeNotStarted}, detailStatuses(exec))
}

// A stop can come before the step reads the results of child runs that ended
// or could not start. Each has its own status nevertheless.
func TestParallelStatusDetailsWhenResultsUnread(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		end := make(chan struct{})
		waits := childEnds(&ir.RunStatus{Status: ir.Waiting}, nil)
		succeedsAtEnd := func(context.Context) (*ir.RunStatus, error) {
			<-end
			return &ir.RunStatus{Name: "resolved", Status: ir.Succeeded}, nil
		}
		runs := func(ctx context.Context) (*ir.RunStatus, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		}
		missingAtEnd := dagLoader(func(context.Context) (*ir.DAG, error) {
			<-end
			return nil, os.ErrNotExist
		})
		exec, ctx := parallelStepOver(t, 3, 0, [][]childAttempt{{waits}, {succeedsAtEnd}, {}, {runs}, {}}, runtime.WithDAGLoader(missingAtEnd))
		exec.runParamsList[2].DAGName = "missing"
		done := make(chan error, 1)
		go func() { done <- exec.Run(ctx) }()
		synctest.Wait()

		_, err := exec.RetryChildStep(ctx, runtime.ChildStepRetry{
			Command: dagrun.Command{Target: dagrun.Target{Path: []dagrun.RetryHop{{RunID: "run-0"}}}},
			// The step reads no result while it applies the change.
			Change: func(context.Context) (bool, string, error) {
				close(end)
				synctest.Wait()
				return false, "", exec.Kill(syscall.SIGTERM)
			},
		})
		require.NoError(t, err)
		require.Error(t, <-done)
		assert.Equal(t, []ir.NodeStatusDetail{
			{Label: "child", Status: ir.NodeAborted},
			{Label: "resolved", Status: ir.NodeSucceeded},
			{Label: "missing", Status: ir.NodeFailed},
			{Label: "child", Status: ir.NodeAborted},
			{Label: "child", Status: ir.NodeNotStarted},
		}, exec.GetStatusDetails())
	})
}

// A child run has ended once its attempt has a result. A stop does not wait for
// the cleanup that follows.
func TestParallelStatusDetailsWhenStoppedDuringCleanup(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		exec, ctx := parallelStepOver(t, 1, 0, [][]childAttempt{{childEnds(&ir.RunStatus{Status: ir.Succeeded}, nil)}})
		held := heldCleanup{Logger: logger.NewLogger(logger.WithQuiet()), release: make(chan struct{})}
		done := make(chan error, 1)
		go func() { done <- exec.Run(logger.WithLogger(ctx, held)) }()
		synctest.Wait()

		require.NoError(t, exec.Kill(syscall.SIGTERM))
		require.Error(t, <-done)
		assert.Equal(t, []ir.NodeStatus{ir.NodeSucceeded}, detailStatuses(exec))
		held.release <- struct{}{} // Blocks for good if nothing held the cleanup.
	})
}

// An attempt first prepares its child run. When the step ends meanwhile, the
// child run never started.
func TestParallelStatusDetailsWhenStepEndsBeforeLaunch(t *testing.T) {
	for name, endStep := range map[string]func(ctx context.Context, exec *parallelExecutor) error{
		"Stop": func(_ context.Context, exec *parallelExecutor) error { return exec.Kill(syscall.SIGTERM) },
		"Timeout": func(ctx context.Context, _ *parallelExecutor) error {
			<-ctx.Done()
			return nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var exec *parallelExecutor
				loader := dagLoader(func(ctx context.Context) (*ir.DAG, error) {
					return &ir.DAG{Name: "prepared"}, endStep(ctx, exec)
				})
				exec, ctx := parallelStepOver(t, 1, time.Second, make([][]childAttempt, 1), runtime.WithDAGLoader(loader))
				exec.runParamsList[0].DAGName = "prepared"
				ctx, cancel := context.WithTimeout(ctx, time.Minute)
				defer cancel()

				require.Error(t, exec.Run(ctx))
				synctest.Wait()
				assert.Equal(t, []ir.NodeStatus{ir.NodeNotStarted}, detailStatuses(exec))
			})
		})
	}
}

func detailStatuses(exec *parallelExecutor) []ir.NodeStatus {
	var statuses []ir.NodeStatus
	for _, detail := range exec.GetStatusDetails() {
		statuses = append(statuses, detail.Status)
	}
	return statuses
}

// parallelStepOver returns a parallel step whose child runs make the given
// attempts, and the context to run it in.
func parallelStepOver(
	t *testing.T, maxConcurrent int, cleanUpTime time.Duration, children [][]childAttempt, opts ...runtime.ContextOption,
) (*parallelExecutor, context.Context) {
	t.Helper()

	child := &ir.DAG{Name: "child", YamlData: []byte("name: child\nsteps:\n  - name: work\n    run: echo child\n")}
	root := &ir.DAG{Name: "root", MaxCleanUpTime: cleanUpTime, LocalDAGs: map[string]*ir.DAG{child.Name: child}}
	runner := &scriptedChildren{attempts: make(map[string][]childAttempt)}
	var params []executor.RunParams
	for i, attempts := range children {
		runID := fmt.Sprintf("run-%d", i)
		runner.attempts[runID] = attempts
		params = append(params, executor.RunParams{RunID: runID, DAGName: child.Name})
	}
	ctx := runtime.NewContext(executor.WithSubWorkflowRunner(context.Background(), runner), root, "root-run", "",
		append(opts, runtime.WithRootDAGRun(ir.NewDAGRunRef(root.Name, "root-run")))...)

	impl, err := newParallelExecutor(ctx, ir.Step{
		Name:     "fanout",
		SubDAG:   &ir.SubDAG{Name: child.Name},
		Parallel: &ir.ParallelConfig{MaxConcurrent: maxConcurrent},
	})
	require.NoError(t, err)
	exec := impl.(*parallelExecutor)
	exec.SetParamsList(params)
	return exec, ctx
}

// dagLoader loads the DAG of a child run that root does not define.
type dagLoader func(ctx context.Context) (*ir.DAG, error)

func (l dagLoader) GetDAG(ctx context.Context, _ string) (*ir.DAG, error) { return l(ctx) }

// heldCleanup is a logger that holds the cleanup of a child run, which logs
// before it removes the DAG file, until the test sends to release.
type heldCleanup struct {
	logger.Logger
	release chan struct{}
}

func (l heldCleanup) With(...slog.Attr) logger.Logger { return l }

func (l heldCleanup) Info(msg string, _ ...slog.Attr) {
	if msg == "Cleaning up temporary DAG file" {
		<-l.release
	}
}

// childAttempt is one attempt of a child run.
type childAttempt func(ctx context.Context) (*ir.RunStatus, error)

func childEnds(result *ir.RunStatus, err error) childAttempt {
	return func(context.Context) (*ir.RunStatus, error) { return result, err }
}

// scriptedChildren runs the attempts listed for each child run, by run ID.
type scriptedChildren struct {
	mu       sync.Mutex
	attempts map[string][]childAttempt
}

func (r *scriptedChildren) ShouldRun(context.Context, executor.SubWorkflowRequest) bool { return true }

func (r *scriptedChildren) Run(ctx context.Context, req executor.SubWorkflowRequest) (*ir.RunStatus, error) {
	r.mu.Lock()
	attempt := r.attempts[req.RunID][0]
	r.attempts[req.RunID] = r.attempts[req.RunID][1:]
	r.mu.Unlock()
	return attempt(ctx)
}

func (r *scriptedChildren) Retry(ctx context.Context, req executor.SubWorkflowRetryRequest) (*ir.RunStatus, error) {
	return r.Run(ctx, req.SubWorkflowRequest)
}

func (r *scriptedChildren) Cancel(context.Context, executor.SubWorkflowCancelRequest) error {
	return nil
}
