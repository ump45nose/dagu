// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

package distr_test

import (
	"fmt"
	"os"
	"path/filepath"
	goruntime "runtime"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/dagucloud/dagu/v3/internal/agentkey"
	"github.com/dagucloud/dagu/v3/internal/ir"
	"github.com/dagucloud/dagu/v3/internal/namespace"
	persisfile "github.com/dagucloud/dagu/v3/internal/persis/file"
)

// An agent on a worker gets the key that the coordinator keeps for it, also in
// a child DAG in the process of its parent, and no step beside it does. The
// log that the worker sends masks the key.
func TestAgentKeyOnWorker(t *testing.T) {
	t.Parallel()
	if goruntime.GOOS == "windows" {
		t.Skip("the fake CLI is a shell script")
	}
	const key = "kept-agent-key"
	bin := t.TempDir()
	// The digits show that the key arrives, which the log masks.
	require.NoError(t, os.WriteFile(filepath.Join(bin, "amp"), []byte(`#!/bin/sh
echo "key=$AMP_API_KEY length=${#AMP_API_KEY}"
`), 0o755))
	f := newTestFixture(t, fmt.Sprintf(`
worker_selector:
  test: "true"
env:
  - PATH=%[1]s:${PATH}
steps:
  - name: agent
    action: harness.run
    with: {provider: amp, prompt: Review.}
  - name: beside
    run: echo "key=$AMP_API_KEY length=${#AMP_API_KEY}"
  - name: child
    action: dag.run
    with: {dag: review-child}
---
name: review-child
env:
  - PATH=%[1]s:${PATH}
steps:
  - name: text-agent
    action: agent.run
    with: {provider: amp, prompt: Review.}
`, bin), withLogPersistence())
	settings, err := persisfile.NewNamespaceSettings(f.coord.Config, persisfile.NewServerStores(f.coord.Config), namespace.DefaultName)
	require.NoError(t, err)
	kept, err := agentkey.New("amp", key)
	require.NoError(t, err)
	require.NoError(t, settings.AgentKeyStore().Set(f.coord.Context, kept))

	_, err = f.dispatchDirect()
	require.NoError(t, err)
	status := f.waitForStatus(ir.Succeeded, executionStatusTimeout())

	masked := fmt.Sprintf("key=******* length=%d\n", len(key))
	require.Equal(t, masked, stdoutOf(t, status.Nodes[0]))
	require.Equal(t, "key= length=0\n", stdoutOf(t, status.Nodes[1]))
	child := readDistributedSubAttemptStatus(t, f, ir.NewDAGRunRef(status.Name, status.DAGRunID), status.Nodes[2].SubRuns[0].DAGRunID)
	require.Equal(t, masked, stdoutOf(t, child.Nodes[0]))
}

func stdoutOf(t *testing.T, node *ir.Node) string {
	t.Helper()
	log, err := os.ReadFile(node.Stdout)
	require.NoError(t, err)
	return string(log)
}
