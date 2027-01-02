// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

package cloudreport

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/dagucloud/dagu/v3/internal/ir"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The steps of a report's runs in progress stay within maxActiveStepsBytes:
// the runs listed first carry theirs, and the runs past the budget carry
// none.
func TestRunsInProgressShareTheirStepsBudget(t *testing.T) {
	t.Parallel()

	statuses := map[string]*ir.DAGRunStatus{}
	var active []activeRun
	for i := range 30 {
		id := fmt.Sprint("run-", i)
		status := run("etl", id, ir.Running)
		for j := range 250 {
			name := fmt.Sprintf("%03d%s", j, strings.Repeat("\u0001", maxStepNameBytes))
			status.Nodes = append(status.Nodes, &ir.Node{Step: ir.Step{Name: name}, Status: ir.NodeNotStarted})
		}
		statuses[id] = status
		active = append(active, newActiveRun(status))
	}
	reader := runStepReader(&fakeRuns{statuses: statuses})

	entries := reader.entries(t.Context(), active, testClockStart)

	require.Len(t, entries, len(active))
	size, carried := 0, 0
	for _, entry := range entries {
		if len(entry.Steps) == 0 {
			continue
		}
		data, err := json.Marshal(entry.Steps)
		require.NoError(t, err)
		size += len(data)
		carried++
	}
	assert.LessOrEqual(t, size, maxActiveStepsBytes)
	assert.NotEmpty(t, entries[0].Steps, "the runs listed first carry their steps")
	assert.Empty(t, entries[len(entries)-1].Steps, "the runs past the budget carry none")
	assert.Less(t, carried, len(entries))
}

// Each step names the steps it waits for by their positions among the
// reported steps, explicit and inferred dependencies alike. A step without
// a name takes no position, a handler is no step, and a step past those
// reported is left out of the dependencies that name it.
func TestStepsNameTheirDependenciesByPosition(t *testing.T) {
	t.Parallel()

	status := run("etl", "run-1", ir.Succeeded)
	status.Nodes = []*ir.Node{
		{Step: ir.Step{}},
		{Step: ir.Step{Name: "extract"}},
		{Step: ir.Step{Name: "transform", Depends: []string{"extract", "extract"}}},
		{Step: ir.Step{
			Name:            "load",
			Depends:         []string{"transform"},
			InferredDepends: []ir.InferredDependency{{Step: "extract", Field: "rows"}},
		}},
	}
	status.OnSuccess = &ir.Node{Step: ir.Step{Name: "onSuccess"}}

	reported := runSteps(status, false)

	assert.Equal(t, 3, reported.StepsTotal)
	depends := map[string][]int{}
	for _, step := range reported.Steps {
		depends[step.Name] = step.Depends
	}
	assert.Equal(t, map[string][]int{"extract": nil, "transform": {0}, "load": {1, 0}}, depends)

	many := run("etl", "run-2", ir.Succeeded)
	for i := range maxRunSteps + 50 {
		many.Nodes = append(many.Nodes, &ir.Node{Step: ir.Step{Name: fmt.Sprint("step-", i)}})
	}
	many.Nodes[0].Step.Depends = []string{"step-1", fmt.Sprint("step-", maxRunSteps)}

	steps := runSteps(many, false).Steps

	require.Len(t, steps, maxRunSteps)
	assert.Equal(t, []int{1}, steps[0].Depends, "a step past those reported is left out")
}

func TestStepsBudgetOnlyReportedDependencies(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name         string
		count        int
		padding      int
		firstOmitted int
	}{
		{name: "step count", count: 2 * maxRunSteps, firstOmitted: maxRunSteps},
		{name: "encoded size", count: 100, padding: maxStepNameBytes - len("step-000"), firstOmitted: 70},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status := run("etl", "run-1", ir.Succeeded)
			var omitted []string
			for i := range tc.count {
				name := fmt.Sprintf("step-%03d%s", i, strings.Repeat("x", tc.padding))
				status.Nodes = append(status.Nodes, &ir.Node{Step: ir.Step{Name: name}, Status: ir.NodeSucceeded})
				if i >= tc.firstOmitted {
					omitted = append(omitted, name)
				}
			}
			withoutEdges := runSteps(status, false)
			require.LessOrEqual(t, len(withoutEdges.Steps), tc.firstOmitted)
			for _, node := range status.Nodes[:50] {
				node.Step.Depends = omitted
			}
			status.Nodes[0].Step.Depends = append([]string{status.Nodes[1].Step.Name}, omitted...)

			reported := runSteps(status, false)
			require.Equal(t, len(withoutEdges.Steps), len(reported.Steps))
			assert.Equal(t, []int{1}, reported.Steps[0].Depends)
			assert.LessOrEqual(t, encodedLen(reported), maxStepsBytes)
		})
	}
}

// The model usage of a run's handlers counts toward the 32 KiB of its steps.
// Handlers carry none only when theirs would pass it without any step, so a
// finished run still fits a report alone; otherwise steps make room for it.
func TestHandlerModelUsageStaysInTheStepsBudget(t *testing.T) {
	t.Parallel()

	status := run("etl", "run-1", ir.Succeeded)
	status.Nodes = []*ir.Node{{Step: ir.Step{Name: "ask"}, Status: ir.NodeSucceeded}}
	// Every byte of the names encodes as an escape of six.
	var models []ir.ModelUsage
	for i := range maxStepModels {
		models = append(models, ir.ModelUsage{Provider: strings.Repeat("<", maxProviderBytes),
			Model: fmt.Sprint(i, strings.Repeat("<", maxModelBytes-1)), Calls: 1})
	}
	for _, handler := range []**ir.Node{&status.OnInit, &status.OnSuccess, &status.OnFailure, &status.OnAbort, &status.OnExit, &status.OnWait} {
		*handler = &ir.Node{Status: ir.NodeSucceeded, ModelUsage: &ir.StepModelUsage{Models: models}}
	}

	reported := runSteps(status, true)

	assert.LessOrEqual(t, encodedLen(reported), maxStepsBytes)
	assert.Len(t, reported.Steps, 1)
	assert.Len(t, reported.Handlers, 6)

	many := run("etl", "run-2", ir.Succeeded)
	for i := range 100 {
		name := fmt.Sprintf("step-%03d%s", i, strings.Repeat("x", maxStepNameBytes-len("step-000")))
		many.Nodes = append(many.Nodes, &ir.Node{Step: ir.Step{Name: name}, Status: ir.NodeSucceeded})
	}
	many.OnExit = &ir.Node{Status: ir.NodeSucceeded, ModelUsage: &ir.StepModelUsage{
		Models: []ir.ModelUsage{{Provider: "anthropic", Model: "claude-sonnet-5-5", Calls: 1, InputTokens: 10}}}}

	reported = runSteps(many, true)

	assert.LessOrEqual(t, encodedLen(reported), maxStepsBytes)
	assert.Less(t, len(reported.Steps), 100)
	assert.NotEmpty(t, reported.Handlers["onExit"].Models, "steps make room for a handler's usage")
}

// Memory and CPU never cost a step its place, its edges, or its model usage:
// a run whose steps do not fit with them is reported as if it had none.
func TestStepUsageGivesWayToSteps(t *testing.T) {
	t.Parallel()

	// sandboxed is a run of count steps and a handler, which carry what a
	// sandboxed step records when used is set.
	sandboxed := func(count, padding int, used bool) *ir.DAGRunStatus {
		status := run("etl", "run-1", ir.Succeeded)
		node := func(name string, depends ...string) *ir.Node {
			node := &ir.Node{Step: ir.Step{Name: name, Depends: depends}, Status: ir.NodeSucceeded,
				ModelUsage: &ir.StepModelUsage{NotReported: "gemini"}}
			if used {
				node.Usage = &ir.StepUsage{MemoryPeak: 1288490188, MemoryLimit: 4294967296, MemoryShared: true,
					CPUTimeMs: 304000, CPULimit: 2, RunTimeMs: 190000}
				node.Sandbox = &ir.NodeSandbox{Limits: []string{"memory"}}
			}
			return node
		}
		name := func(i int) string { return fmt.Sprintf("step-%03d%s", i, strings.Repeat("x", padding)) }
		status.Nodes = append(status.Nodes, node(name(0)))
		for i := 1; i < count; i++ {
			status.Nodes = append(status.Nodes, node(name(i), name(i-1)))
		}
		status.OnExit = node("onExit")
		return status
	}

	for _, tc := range []struct {
		name           string
		count, padding int
		fits           bool
	}{
		{name: "every step fits with its usage", count: 100, fits: true},
		{name: "every step fits without it", count: maxRunSteps},
		{name: "not every step fits without it", count: maxRunSteps, padding: maxStepNameBytes / 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			with := runSteps(sandboxed(tc.count, tc.padding, true), true)

			without := runSteps(sandboxed(tc.count, tc.padding, false), true)
			assert.LessOrEqual(t, encodedLen(with), maxStepsBytes)
			if tc.fits {
				assert.Equal(t, without, with.withoutResources())
				assert.NotZero(t, with.Steps[tc.count-1].Usage)
				assert.NotZero(t, with.Handlers["onExit"].Usage)
				return
			}
			assert.Equal(t, without, with)
		})
	}
}

// A run in progress carries no usage.
func TestRunInProgressCarriesNoUsage(t *testing.T) {
	t.Parallel()

	status := run("etl", "run-1", ir.Running)
	status.Nodes = []*ir.Node{{Step: ir.Step{Name: "build"}, Status: ir.NodeSucceeded,
		Usage: &ir.StepUsage{MemoryPeak: 1288490188}, Sandbox: &ir.NodeSandbox{Limits: []string{"memory"}}}}
	reader := runStepReader(&fakeRuns{statuses: map[string]*ir.DAGRunStatus{status.DAGRunID: status}})

	entries := reader.entries(t.Context(), []activeRun{newActiveRun(status)}, testClockStart)

	require.Len(t, entries, 1)
	data, err := json.Marshal(entries[0].Steps)
	require.NoError(t, err)
	assert.JSONEq(t, `[{"name": "build", "status": "succeeded"}]`, string(data))
}

// A run's handlers are reported apart from its steps, by kind.
func TestHandlersAreReportedByKind(t *testing.T) {
	t.Parallel()

	status := run("etl", "run-1", ir.Succeeded)
	status.Nodes = []*ir.Node{{Step: ir.Step{Name: "extract"}}}
	status.OnInit = &ir.Node{Step: ir.Step{Name: "init"}}
	status.OnWait = &ir.Node{Step: ir.Step{Name: "wait"}}
	status.OnSuccess = &ir.Node{Step: ir.Step{Name: "success"}}
	status.OnFailure = &ir.Node{Step: ir.Step{Name: "failure"}}
	status.OnAbort = &ir.Node{Step: ir.Step{Name: "abort"}}
	status.OnExit = &ir.Node{Step: ir.Step{Name: "exit"}}

	reported := runSteps(status, false)

	require.Len(t, reported.Steps, 1)
	assert.Equal(t, "extract", reported.Steps[0].Name)
	assert.Equal(t, 1, reported.StepsTotal, "handlers are not counted among the steps")
	assert.ElementsMatch(t, []string{"onInit", "onWait", "onSuccess", "onFailure", "onAbort", "onExit"},
		slices.Collect(maps.Keys(reported.Handlers)))
}

func TestHandlerOnlyRunReports(t *testing.T) {
	t.Parallel()

	status := run("etl", "run-1", ir.Running)
	status.OnExit = &ir.Node{Step: ir.Step{Name: "onExit"}, Status: ir.NodeRunning}
	reader := runStepReader(&fakeRuns{statuses: map[string]*ir.DAGRunStatus{status.DAGRunID: status}})
	entries := reader.entries(t.Context(), []activeRun{newActiveRun(status)}, testClockStart)
	require.Len(t, entries, 1)
	active, err := json.Marshal(entries[0].reportedSteps)
	require.NoError(t, err)
	assert.JSONEq(t, `{"handlers":{"onExit":{"status":"running"}}}`, string(active))

	status.Status = ir.Succeeded
	status.OnExit.Status = ir.NodeSucceeded
	finished, err := json.Marshal(newFinishedRun(status, nil, testClockStart).reportedSteps)
	require.NoError(t, err)
	assert.JSONEq(t, `{"handlers":{"onExit":{"status":"succeeded"}}}`, string(finished))
}

// A step carries its times in whole seconds from its run's start, as the
// run's start is reported, and its retries only when it was retried. A
// step that finished before it started took no time, and a run without a
// start carries no step times.
func TestStepsCarryTheirTimesInSecondsFromTheRunsStart(t *testing.T) {
	t.Parallel()

	status := run("etl", "run-1", ir.Succeeded)
	status.StartedAt = "2026-10-10T09:00:00.700Z"
	status.Nodes = []*ir.Node{
		{Step: ir.Step{Name: "extract"}, Status: ir.NodeSucceeded,
			StartedAt: "2026-10-10T09:00:00.900Z", FinishedAt: "2026-10-10T09:01:14.200Z", RetryCount: 1},
		{Step: ir.Step{Name: "load"}, Status: ir.NodeSucceeded,
			StartedAt: "2026-10-10T09:01:14Z", FinishedAt: "2026-10-10T09:01:10Z"},
		{Step: ir.Step{Name: "notify"}, Status: ir.NodeNotStarted, StartedAt: "-"},
	}
	status.OnExit = &ir.Node{Step: ir.Step{Name: "onExit"}, Status: ir.NodeRunning, StartedAt: "2026-10-10T09:01:15Z"}

	data, err := json.Marshal(runSteps(status, false))

	require.NoError(t, err)
	assert.JSONEq(t, `{
		"steps": [
			{"name": "extract", "status": "succeeded", "start": 0, "took": 74, "retries": 1},
			{"name": "load", "status": "succeeded", "start": 74, "took": 0},
			{"name": "notify", "status": "not_started"}
		],
		"handlers": {"onExit": {"status": "running", "start": 75}},
		"steps_total": 3
	}`, string(data))

	status.StartedAt = ""
	for _, step := range runSteps(status, false).Steps {
		assert.Nil(t, step.Start, step.Name)
		assert.Nil(t, step.Took, step.Name)
	}
}

// A handler can share a regular step's name, but only regular steps are
// waited for, so a dependency on that name points at the regular step.
func TestADependencyNamesTheStepNotTheHandler(t *testing.T) {
	t.Parallel()

	status := run("etl", "run-1", ir.Succeeded)
	status.Nodes = []*ir.Node{
		{Step: ir.Step{Name: "onSuccess"}},
		{Step: ir.Step{Name: "load", Depends: []string{"onSuccess"}}},
	}
	status.OnSuccess = &ir.Node{Step: ir.Step{Name: "onSuccess"}}

	steps := runSteps(status, false).Steps

	require.Len(t, steps, 2)
	assert.Equal(t, []int{0}, steps[1].Depends)
}

// runStepReader reads the steps of every run through runs.
func runStepReader(runs RunFinder) *stepReader {
	return &stepReader{runs: func(string) RunFinder { return runs }}
}
