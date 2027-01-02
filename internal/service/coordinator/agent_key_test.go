// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

package coordinator_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"github.com/dagucloud/dagu/v3/internal/agentkey"
	"github.com/dagucloud/dagu/v3/internal/cmn/crypto"
	"github.com/dagucloud/dagu/v3/internal/dispatch"
	"github.com/dagucloud/dagu/v3/internal/ir"
	"github.com/dagucloud/dagu/v3/internal/persis"
	"github.com/dagucloud/dagu/v3/internal/persis/store"
	"github.com/dagucloud/dagu/v3/internal/persis/testutil"
	"github.com/dagucloud/dagu/v3/internal/service/coordinator"
	"github.com/dagucloud/dagu/v3/internal/serviceregistry"
	runtestutil "github.com/dagucloud/dagu/v3/internal/testutil"
	coordinatorv1 "github.com/dagucloud/dagu/v3/proto/coordinator/v1"
)

// agentKeys keeps value for each of agents.
func agentKeys(t *testing.T, value string, agents ...string) agentkey.Store {
	t.Helper()
	enc, err := crypto.NewEncryptor("test-key")
	require.NoError(t, err)
	keys := store.NewAgentKeyStore(testutil.NewMemoryBackend().Collection(persis.CollectionAgentKeys), enc)
	for _, agent := range agents {
		key, err := agentkey.New(agentkey.Agents(nil), agent, value)
		require.NoError(t, err)
		require.NoError(t, keys.Set(t.Context(), key))
	}
	return keys
}

func agentStep(config map[string]any) ir.Step {
	return ir.Step{Name: "review", ExecutorConfig: ir.ExecutorConfig{Type: "harness", Config: config}}
}

// newKeyRun returns a client of a coordinator, and the request of worker-1 for
// the key of amp, whose attempt runs dag in a namespace that keeps a key for
// amp, copilot, and the registered agent amp-team.
func newKeyRun(t *testing.T, dag *ir.DAG) (coordinator.AgentKeyClient, *coordinatorv1.ResolveAgentKeyRequest) {
	t.Helper()
	ctx := context.Background()
	repo := runtestutil.NewFileDAGRunRepository(filepath.Join(t.TempDir(), "dag-runs"), persis.DAGRunRepositoryOptions{LatestStatusToday: true})
	now := time.Now().UTC()
	attempt, err := repo.CreateAttempt(ctx, dag, now, "run-1", persis.DAGRunCreateAttemptOptions{AttemptID: "attempt-1"})
	require.NoError(t, err)
	attemptKey := ir.GenerateAttemptKey(dag.Name, "run-1", dag.Name, "run-1", attempt.ID())
	require.NoError(t, attempt.Open(ctx))
	t.Cleanup(func() { require.NoError(t, attempt.Close(context.Background())) })
	require.NoError(t, attempt.Write(ctx, ir.DAGRunStatus{
		Name: dag.Name, DAGRunID: "run-1", AttemptID: attempt.ID(), AttemptKey: attemptKey, Status: ir.Running,
	}))
	keys := agentKeys(t, "of-weather", "amp", "copilot")
	require.NoError(t, keys.Set(ctx, agentkey.Key{Agent: "amp-team", CLI: "amp", Value: "of-weather"}))
	scope := dispatch.NamespaceScope{ID: "weather-id"}
	leases := store.NewDAGRunLeaseStore(testutil.NewMemoryBackend().Collection(persis.CollectionDAGRunLeases))
	require.NoError(t, leases.Upsert(ctx, dispatch.DAGRunLease{
		AttemptKey: attemptKey, AttemptID: attempt.ID(), WorkerID: "worker-1",
		DAGRun:     ir.DAGRunRef{Name: dag.Name, ID: "run-1"},
		Root:       ir.DAGRunRef{Name: dag.Name, ID: "run-1"},
		ClaimToken: "claim-1", ClaimedAt: now.UnixMilli(), LastHeartbeatAt: now.UnixMilli(),
		Namespace: scope,
	}))
	server, addr := startMockServer(t, coordinator.NewHandler(coordinator.HandlerConfig{
		DAGRunRepository:    repo,
		DAGRunLeaseStore:    leases,
		StaleLeaseThreshold: time.Minute,
		AgentKeys:           agentKeys(t, "of-the-default-namespace", "amp", "copilot", "droid"),
		Namespaces: oneNamespace{scope: scope, stores: &coordinator.NamespaceStores{
			Name: "weather", DAGRunRepository: repo, AgentKeys: keys,
		}},
	}))
	t.Cleanup(server.Stop)
	host, port := parseHostPort(addr)
	client, ok := coordinator.New(&mockServiceMonitor{members: []serviceregistry.HostInfo{{
		ID: "coord-1", Host: host, Port: port, Status: serviceregistry.ServiceStatusActive,
	}}}, coordinator.DefaultConfig()).(coordinator.AgentKeyClient)
	require.True(t, ok)
	return client, &coordinatorv1.ResolveAgentKeyRequest{
		WorkerId: "worker-1", AttemptKey: attemptKey, AttemptId: attempt.ID(), ClaimToken: "claim-1", Agent: "amp", Cli: "amp",
	}
}

// The worker that holds an attempt gets the keys of the agents that the DAG of
// the attempt runs without a connection, from the namespace of the attempt
// alone, and no other worker gets one.
func TestResolveAgentKey(t *testing.T) {
	t.Parallel()
	client, request := newKeyRun(t, &ir.DAG{
		Name:      "review",
		Harnesses: ir.HarnessDefinitions{"amp-team": {Agent: &ir.RegisteredAgent{CLI: "amp"}}},
		Steps: []ir.Step{
			agentStep(map[string]any{"provider": "copilot", "connection": "main"}),
			agentStep(map[string]any{"provider": "amp-team"}),
		},
		LocalDAGs: map[string]*ir.DAG{
			"child": {Name: "child", Steps: []ir.Step{agentStep(map[string]any{"provider": "amp"})}},
		},
	})

	for name, tc := range map[string]struct {
		change func(*coordinatorv1.ResolveAgentKeyRequest)
		want   string
		code   codes.Code
	}{
		"agent of the run":        {change: func(*coordinatorv1.ResolveAgentKeyRequest) {}, want: "of-weather"},
		"agent of a child":        {change: func(r *coordinatorv1.ResolveAgentKeyRequest) { r.DagName = "child" }, want: "of-weather"},
		"registered agent":        {change: func(r *coordinatorv1.ResolveAgentKeyRequest) { r.Agent = "amp-team" }, want: "of-weather"},
		"agent on a connection":   {change: func(r *coordinatorv1.ResolveAgentKeyRequest) { r.Agent, r.Cli = "copilot", "copilot" }, code: codes.PermissionDenied},
		"no key in the namespace": {change: func(r *coordinatorv1.ResolveAgentKeyRequest) { r.Agent, r.Cli = "droid", "droid" }},
		"key of another CLI":      {change: func(r *coordinatorv1.ResolveAgentKeyRequest) { r.Cli = "droid" }, code: codes.FailedPrecondition},
		"unknown DAG":             {change: func(r *coordinatorv1.ResolveAgentKeyRequest) { r.DagName = "other" }, code: codes.PermissionDenied},
		"no claim token":          {change: func(r *coordinatorv1.ResolveAgentKeyRequest) { r.ClaimToken = "" }, code: codes.PermissionDenied},
		"wrong claim token":       {change: func(r *coordinatorv1.ResolveAgentKeyRequest) { r.ClaimToken = "claim-2" }, code: codes.PermissionDenied},
		"another worker":          {change: func(r *coordinatorv1.ResolveAgentKeyRequest) { r.WorkerId = "worker-2" }, code: codes.PermissionDenied},
		"another attempt":         {change: func(r *coordinatorv1.ResolveAgentKeyRequest) { r.AttemptId = "attempt-2" }, code: codes.PermissionDenied},
		"no agent":                {change: func(r *coordinatorv1.ResolveAgentKeyRequest) { r.Agent = "" }, code: codes.InvalidArgument},
	} {
		req := proto.Clone(request).(*coordinatorv1.ResolveAgentKeyRequest)
		tc.change(req)
		resp, err := client.ResolveAgentKey(t.Context(), serviceregistry.HostInfo{}, req)
		assert.Equal(t, tc.code, status.Code(err), "%s: %v", name, err)
		assert.Equal(t, tc.want, resp.GetKey(), name)
		if err != nil {
			assert.NotContains(t, err.Error(), "of-weather", name)
		}
	}
}

// A provider that is a reference can name any agent of the namespace.
func TestResolveAgentKeyReference(t *testing.T) {
	t.Parallel()
	client, request := newKeyRun(t, &ir.DAG{Name: "review", Steps: []ir.Step{agentStep(map[string]any{"provider": "${params.agent}"})}})
	for _, agent := range []string{"amp", "copilot"} {
		request.Agent, request.Cli = agent, agent
		resp, err := client.ResolveAgentKey(t.Context(), serviceregistry.HostInfo{}, request)
		require.NoError(t, err)
		assert.Equal(t, "of-weather", resp.GetKey())
	}
}
