// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

package worker

import (
	"context"
	"errors"

	"github.com/dagucloud/dagu/v3/internal/runtime"
	"github.com/dagucloud/dagu/v3/internal/service/coordinator"
	"github.com/dagucloud/dagu/v3/internal/serviceregistry"
	coordinatorv1 "github.com/dagucloud/dagu/v3/proto/coordinator/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// AgentKeys returns the keys that the coordinator keeps for the agents of the
// run, or nil when its client cannot ask for them.
func (c *remoteConnections) AgentKeys() runtime.AgentKeys {
	client, ok := c.client.(coordinator.AgentKeyClient)
	if !ok {
		return nil
	}
	return &remoteAgentKeys{client: client, owner: c.owner, run: c.run, claimToken: c.claimToken}
}

// remoteAgentKeys asks the coordinator for the key of an agent, once for each
// attempt, and keeps none.
type remoteAgentKeys struct {
	client     coordinator.AgentKeyClient
	owner      serviceregistry.HostInfo
	run        coordinator.WorkerAttempt
	claimToken string
}

func (k *remoteAgentKeys) AgentKey(ctx context.Context, agent, cli string) (string, error) {
	resp, err := k.client.ResolveAgentKey(ctx, k.owner, &coordinatorv1.ResolveAgentKeyRequest{
		WorkerId: k.run.WorkerID, AttemptKey: k.run.AttemptKey, AttemptId: k.run.AttemptID, ClaimToken: k.claimToken,
		DagName: k.run.DAGName, Agent: agent, Cli: cli,
	})
	// A coordinator without the call keeps no key.
	if status.Code(err) == codes.Unimplemented {
		return "", nil
	}
	if err != nil {
		return "", errors.New(status.Convert(err).Message())
	}
	return resp.GetKey(), nil
}
