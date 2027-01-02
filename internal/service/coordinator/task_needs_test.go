// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

package coordinator

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dagucloud/dagu/v3/internal/agentkey"
	"github.com/dagucloud/dagu/v3/internal/connection"
	"github.com/dagucloud/dagu/v3/internal/dispatch"
	"github.com/dagucloud/dagu/v3/internal/ir"
	"github.com/dagucloud/dagu/v3/internal/persis"
	"github.com/dagucloud/dagu/v3/internal/persis/store"
	"github.com/dagucloud/dagu/v3/internal/persis/testutil"
	"github.com/dagucloud/dagu/v3/internal/proto/convert"
	"github.com/dagucloud/dagu/v3/internal/queue"
	"github.com/dagucloud/dagu/v3/internal/spec"
	coordinatorv1 "github.com/dagucloud/dagu/v3/proto/coordinator/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const agentRunStep = "  - id: code\n    action: agent.run\n    with: {prompt: hello, provider: claude, connection: anthropic-main, model: claude-sonnet-4-6}\n"

// The needs load accepts what admission accepts, with no I/O: a queue
// override in place of a queue field that names an undeclared param, a
// params schema that a URL or a file names, which is not read, repeated
// values of a schema-backed param, and schedule overrides of such params.
func TestTaskNeedsLoadsWhatAdmissionAccepts(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		queue, prefix string
	}{
		"queue override": {"agents", "params:\n  - name: other\n    default: x\nqueue: ${params.lane}\n"},
		"schema URL":     {"", "params:\n  schema: http://127.0.0.1:1/schema.json\n  values: 'lane=first lane=last'\n"},
		// The schedule's overrides are checked against the schema, which the
		// load does not read, so the check is left to admission.
		"schema file with schedule params": {"", "params:\n  schema: ./params.schema.json\n" +
			"schedule:\n  - expression: \"0 5 * * *\"\n    params:\n      lane: fast\n"},
	} {
		for steps, want := range map[string]bool{
			"steps:\n" + agentRunStep:                true,
			"steps:\n  - id: build\n    run: make\n": false,
		} {
			task := &coordinatorv1.Task{Target: "needs", QueueName: tc.queue, Definition: tc.prefix + steps}
			_, err := loadNeedsDAG(t.Context(), task)
			require.NoError(t, err, name)
			consumers := loadTaskNeeds(t.Context(), task, nil).connectionConsumers
			assert.Equal(t, want, slices.Contains(consumers, spec.ConnectionConsumerAgentRun), name)
		}
	}
}

// A run that continues with a step on hold goes only to a worker that keeps the
// step from starting.
func TestTaskNeedsHold(t *testing.T) {
	t.Parallel()

	for _, held := range []bool{false, true} {
		node := &ir.Node{Step: ir.Step{Name: "deploy"}}
		if held {
			node.Hold = &ir.StepHold{By: "alice"}
		}
		previous, err := convert.DAGRunStatusToProto(&ir.DAGRunStatus{Nodes: []*ir.Node{node}})
		require.NoError(t, err)
		needs := loadTaskNeeds(t.Context(), &coordinatorv1.Task{
			Target: "needs", Definition: "steps:\n  - id: deploy\n    run: make\n", PreviousStatus: previous,
		}, nil)
		assert.Equal(t, held, !needs.metByRecord(dispatch.WorkerHeartbeatRecord{}))
		assert.True(t, needs.metByRecord(dispatch.WorkerHeartbeatRecord{ConnectionConsumers: spec.SupportedConnectionConsumers()}))
	}
}

// A retry that a person asked for below a running root run goes only to a worker that
// also runs the steps that the failure blocked.
func TestTaskNeedsLiveRetry(t *testing.T) {
	t.Parallel()

	needs := loadTaskNeeds(t.Context(), &coordinatorv1.Task{
		Target: "needs", Definition: "steps:\n  - id: deploy\n    run: make\n", LiveRetry: true,
	}, nil)
	assert.False(t, needs.metByRecord(dispatch.WorkerHeartbeatRecord{ConnectionConsumers: []string{spec.ConnectionConsumerHold}}))
	assert.True(t, needs.metByRecord(dispatch.WorkerHeartbeatRecord{ConnectionConsumers: spec.SupportedConnectionConsumers()}))
}

// A definition with the key identity goes only to a worker that can read the
// key, also when nothing uses the identity. The run of one step with nodes
// needs such a worker too, since the worker loads the whole definition.
func TestTaskNeedsIdentity(t *testing.T) {
	registerCommandExecutorCapsForCoordinatorTest()

	const (
		nodeStep = "  - id: clean\n    nodes: web\n    run: ls\n"
		secret   = "secrets: [{name: A, provider: vault, key: kv/a, options: {identity: vault-ops}}]\nsteps:\n"
	)
	for name, tc := range map[string]struct {
		definition, nodeStep string
		want                 bool
	}{
		"inline":                    {"steps:\n  - identity: {oidc: a}\n    run: ls\n", "", true},
		"connection":                {"identity: backup-s3\nsteps:\n  - run: ls\n", "", true},
		"secret":                    {secret + "  - run: ls\n", "", true},
		"none":                      {"steps:\n  - run: ls\n", "", false},
		"node step":                 {"steps:\n  - identity: {oidc: a}\n    run: ls\n" + nodeStep, "clean", true},
		"unused":                    {"identity: backup-s3\nsteps:\n  - identity: false\n    run: ls\n", "", true},
		"node step, DAG's identity": {"identity: backup-s3\nsteps:\n" + nodeStep, "clean", true},
		"node step, secret":         {secret + nodeStep, "clean", true},
	} {
		task := &coordinatorv1.Task{Target: "needs", Definition: tc.definition, NodeStep: tc.nodeStep}
		_, err := loadNeedsDAG(t.Context(), task)
		require.NoError(t, err, name)
		needs := loadTaskNeeds(t.Context(), task, nil)
		assert.True(t, needs.metByRecord(dispatch.WorkerHeartbeatRecord{ConnectionConsumers: []string{connection.ConsumerIdentity}}), name)
		assert.Equal(t, tc.want, !needs.metByRecord(dispatch.WorkerHeartbeatRecord{}), name)
	}
}

// A definition with a sandboxed step goes only to a worker that can run a
// sandbox, whatever the switch of the coordinator, and needs no connection
// token. The run of a step with nodes that is not sandboxed needs none.
func TestTaskNeedsSandbox(t *testing.T) {
	registerCommandExecutorCapsForCoordinatorTest()

	const definition = "steps:\n  - id: code\n    sandbox: true\n    run: ls\n  - id: clean\n    nodes: web\n    run: ls\n"
	for name, tc := range map[string]struct {
		nodeStep string
		want     bool
	}{
		"run":       {"", true},
		"node step": {"clean", false},
	} {
		task := &coordinatorv1.Task{Target: "needs", Definition: definition, NodeStep: tc.nodeStep}
		_, err := loadNeedsDAG(t.Context(), task)
		require.NoError(t, err, name)
		needs := loadTaskNeeds(t.Context(), task, nil)
		assert.Equal(t, tc.want, slices.Contains(needs.connectionConsumers, spec.ConnectionConsumerSandbox), name)
		needs.apply(task)
		assert.False(t, task.NeedsConnectionTokens, name)
	}
}

// keptAgentKeys keeps a key for each agent that it names.
type keptAgentKeys struct {
	agentkey.Store
	agents []string
}

func (k keptAgentKeys) List(context.Context) ([]agentkey.Key, error) {
	var keys []agentkey.Key
	for _, agent := range k.agents {
		keys = append(keys, agentkey.Key{Agent: agent})
	}
	return keys, nil
}

// unreadableAgentKeys is a store with a record that it cannot read.
func unreadableAgentKeys(t *testing.T) agentkey.Store {
	t.Helper()
	records := testutil.NewMemoryBackend().Collection(persis.CollectionAgentKeys)
	require.NoError(t, records.Put(t.Context(), &persis.Record{ID: "amp", Data: []byte(`{"agent": 1}`)}))
	return store.NewAgentKeyStore(records, nil)
}

// A run goes only to a worker that asks for the key of an agent when Dagu
// keeps one for an agent that a step of the run, or of a DAG of its file,
// runs without a connection, and needs no connection token for it. A key that
// Dagu cannot read counts, since the step has to fail on it.
func TestTaskNeedsAgentKey(t *testing.T) {
	t.Parallel()

	const amp = "steps:\n  - id: review\n    action: harness.run\n    with: {provider: amp, prompt: hi}\n"
	kept := keptAgentKeys{agents: []string{"amp", "copilot"}}
	for name, tc := range map[string]struct {
		definition string
		keys       agentkey.Store
		want       bool
	}{
		"harness.run":   {amp, kept, true},
		"agent.run":     {strings.Replace(amp, "harness.run", "agent.run", 1), kept, true},
		"fallback":      {strings.Replace(amp, "{provider: amp,", "{provider: claude, fallback: [{provider: amp}],", 1), kept, true},
		"local DAG":     {"steps:\n  - id: call\n    action: dag.run\n    with: {dag: review}\n---\nname: review\n" + amp, kept, true},
		"reference":     {"params:\n  - name: agent\n    default: claude\n" + strings.Replace(amp, "amp", "'${params.agent}'", 1), kept, true},
		"unreadable":    {amp, unreadableAgentKeys(t), true},
		"other agent":   {strings.Replace(amp, "amp", "droid", 1), kept, false},
		"no key":        {amp, keptAgentKeys{}, false},
		"no store":      {amp, nil, false},
		"connection":    {strings.Replace(amp, "amp", "copilot, connection: main, model: gpt-5", 1), kept, false},
		"container":     {amp + "    container: {image: amp}\n", kept, false},
		"DAG container": {"container: {image: amp}\n" + amp, kept, false},
		"no agent":      {"steps:\n  - id: build\n    run: make\n", kept, false},
	} {
		task := &coordinatorv1.Task{Target: "needs", Definition: tc.definition}
		_, err := loadNeedsDAG(t.Context(), task)
		require.NoError(t, err, name)
		needs := loadTaskNeeds(t.Context(), task, tc.keys)
		assert.Equal(t, tc.want, slices.Contains(needs.connectionConsumers, spec.ConnectionConsumerAgentKey), name)
		if tc.want {
			needs.apply(task)
			assert.False(t, task.NeedsConnectionTokens, name)
		}
	}
}

// A coordinator refuses a run whose agent has a key that no matching worker
// asks for, and the run waits for an upgraded worker.
func TestAgentKeyShortfall(t *testing.T) {
	t.Parallel()

	old := []dispatch.WorkerHeartbeatRecord{{WorkerID: "old", LastHeartbeatAt: time.Now().UnixMilli()}}
	refusal := connectionShortfall(old, nil, "", []string{spec.ConnectionConsumerAgentKey})
	require.ErrorIs(t, refusal, errNoAgentKeyWorkers)
	assert.Equal(t, queue.NoAgentKeyWorker, queue.RefusedShortfall(refusal))
}
