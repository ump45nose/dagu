// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

package worker

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"github.com/dagucloud/dagu/v3/internal/serviceregistry"
	coordinatorv1 "github.com/dagucloud/dagu/v3/proto/coordinator/v1"
)

// keyCoordinator answers ResolveAgentKey with key and err, and keeps the last
// request.
type keyCoordinator struct {
	*tokenCoordinator
	key     string
	err     error
	request *coordinatorv1.ResolveAgentKeyRequest
}

func (c *keyCoordinator) ResolveAgentKey(_ context.Context, _ serviceregistry.HostInfo, req *coordinatorv1.ResolveAgentKeyRequest) (*coordinatorv1.ResolveAgentKeyResponse, error) {
	c.request = req
	return &coordinatorv1.ResolveAgentKeyResponse{Key: c.key}, c.err
}

// A worker asks for a key with the attempt, the DAG, and the claim token of
// its run. A coordinator of an earlier release keeps no key, and any other
// error is one of the step.
func TestRemoteAgentKeys(t *testing.T) {
	t.Parallel()
	client := &keyCoordinator{tokenCoordinator: issuing(), key: "kept-key"}
	conns, _ := newTestConnections(client)
	keys := conns.AgentKeys()

	key, err := keys.AgentKey(t.Context(), "amp-team", "amp")
	require.NoError(t, err)
	assert.Equal(t, "kept-key", key)
	assert.True(t, proto.Equal(&coordinatorv1.ResolveAgentKeyRequest{
		WorkerId: "worker-1", AttemptKey: "key-1", AttemptId: "attempt-1", ClaimToken: "claim-1", DagName: "child",
		Agent: "amp-team", Cli: "amp",
	}, client.request), client.request)

	client.key, client.err = "", status.Error(codes.Unimplemented, "unknown method")
	key, err = keys.AgentKey(t.Context(), "amp", "amp")
	require.NoError(t, err)
	assert.Empty(t, key)

	client.err = status.Error(codes.PermissionDenied, "agent key access denied")
	_, err = keys.AgentKey(t.Context(), "amp", "amp")
	assert.EqualError(t, err, "agent key access denied")
}
