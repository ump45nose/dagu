// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

package agent_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/dagucloud/dagu/v3/internal/agentkey"
	"github.com/dagucloud/dagu/v3/internal/cmn/config"
	"github.com/dagucloud/dagu/v3/internal/cmn/crypto"
	"github.com/dagucloud/dagu/v3/internal/connection"
	"github.com/dagucloud/dagu/v3/internal/ir"
	"github.com/dagucloud/dagu/v3/internal/persis"
	"github.com/dagucloud/dagu/v3/internal/persis/store"
	"github.com/dagucloud/dagu/v3/internal/persis/testutil"
	"github.com/dagucloud/dagu/v3/internal/runtime/agent"
	"github.com/dagucloud/dagu/v3/internal/test"
)

// ai.require_connections refuses a step that would run on the key of its
// agent, as it refuses one on the sign-in of its CLI.
func TestAgent_RequireConnectionsRefusesAgentKey(t *testing.T) {
	t.Parallel()
	enc, err := crypto.NewEncryptor("test-key")
	require.NoError(t, err)
	keys := store.NewAgentKeyStore(testutil.NewMemoryBackend().Collection(persis.CollectionAgentKeys), enc)
	for _, name := range []string{"amp", "copilot"} {
		key, err := agentkey.New(agentkey.Agents(nil), name, "made-up-key")
		require.NoError(t, err)
		require.NoError(t, keys.Set(t.Context(), key))
	}

	th := test.Setup(t, test.WithConfigMutator(func(cfg *config.Config) {
		cfg.AI.RequireConnections = true
	}))
	dag := th.DAG(t, `
steps:
  - name: local
    run: echo started
  - name: review
    action: harness.run
    with: {provider: copilot, prompt: Review.}
  - name: agent
    action: agent.run
    with: {provider: amp, prompt: Review.}
`)
	dagAgent := dag.Agent(test.WithAgentOptions(agent.Options{ConnectionChecker: agent.NewDisabledConnectionChecker(agent.WithAgentKeys(keys))}))
	err = dagAgent.Run(dagAgent.Context)
	require.ErrorIs(t, err, connection.ErrConnectionRequired)
	require.ErrorContains(t, err, `step "review": field 'with.connection': connection_required`)
	require.ErrorContains(t, err, `step "agent": field 'with.connection': connection_required`)
	for _, node := range dagAgent.Status(th.Context).Nodes {
		require.Equal(t, ir.NodeNotStarted, node.Status, "step %q ran", node.Step.Name)
	}
}
