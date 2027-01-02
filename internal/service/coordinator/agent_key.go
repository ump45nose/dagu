// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

package coordinator

import (
	"context"
	"fmt"
	"slices"

	"github.com/dagucloud/dagu/v3/internal/agentkey"
	"github.com/dagucloud/dagu/v3/internal/cmn/logger"
	"github.com/dagucloud/dagu/v3/internal/cmn/logger/tag"
	"github.com/dagucloud/dagu/v3/internal/ir"
	"github.com/dagucloud/dagu/v3/internal/persis"
	"github.com/dagucloud/dagu/v3/internal/serviceregistry"
	"github.com/dagucloud/dagu/v3/internal/spec"
	coordinatorv1 "github.com/dagucloud/dagu/v3/proto/coordinator/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const agentKeyDenied = "agent key access denied"

// AgentKeyClient answers, for a run on a worker, the keys that Dagu keeps for
// the agents of its DAG.
type AgentKeyClient interface {
	// ResolveAgentKey sends req to owner, or to any coordinator when owner is
	// empty. An error from the coordinator keeps its gRPC status.
	ResolveAgentKey(ctx context.Context, owner serviceregistry.HostInfo, req *coordinatorv1.ResolveAgentKeyRequest) (*coordinatorv1.ResolveAgentKeyResponse, error)
}

func (cli *clientImpl) ResolveAgentKey(ctx context.Context, owner serviceregistry.HostInfo, req *coordinatorv1.ResolveAgentKeyRequest) (*coordinatorv1.ResolveAgentKeyResponse, error) {
	var resp *coordinatorv1.ResolveAgentKeyResponse
	err := cli.callOwnerOrAny(ctx, owner, "agent key", func(ctx context.Context, member serviceregistry.HostInfo, client *client) error {
		var err error
		resp, err = client.client.ResolveAgentKey(ctx, req)
		if err != nil {
			return err
		}
		if resp == nil {
			return fmt.Errorf("coordinator %s returned empty agent key response", member.ID)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return resp, nil
}

// ResolveAgentKey answers the key that the namespace of an attempt keeps for
// an agent, to the worker that the attempt was dispatched to, when the DAG of
// the attempt runs that agent. Without a key the answer is empty, whatever
// the DAG runs.
func (h *Handler) ResolveAgentKey(ctx context.Context, req *coordinatorv1.ResolveAgentKeyRequest) (*coordinatorv1.ResolveAgentKeyResponse, error) {
	if req.GetAgent() == "" || req.GetCli() == "" {
		return nil, status.Error(codes.InvalidArgument, "agent and cli are required")
	}
	lease, err := h.dispatchLease(ctx, relayIdentity{
		workerID: req.GetWorkerId(), attemptKey: req.GetAttemptKey(), attemptID: req.GetAttemptId(), claimToken: req.GetClaimToken(),
	}, agentKeyDenied)
	if err != nil {
		return nil, err
	}
	// The request names no namespace: the attempt's lease tells it.
	if ctx, err = h.inNamespace(ctx, lease.Namespace); err != nil {
		return nil, err
	}
	keys := h.stores(ctx).AgentKeys
	if keys == nil {
		return &coordinatorv1.ResolveAgentKeyResponse{}, nil
	}
	value, err := agentkey.Value(ctx, keys, req.GetAgent(), req.GetCli())
	if err != nil {
		return nil, status.Error(codes.FailedPrecondition, err.Error())
	}
	if value == "" {
		return &coordinatorv1.ResolveAgentKeyResponse{}, nil
	}
	attempt, err := h.authorizedAttempt(ctx, lease, agentKeyDenied)
	if err != nil {
		return nil, err
	}
	dag, err := h.authorizedDAG(ctx, attempt, req.GetDagName(), agentKeyDenied)
	if status.Code(err) == codes.PermissionDenied {
		return nil, status.Errorf(codes.PermissionDenied,
			"%s: DAG %q is not a child the run names as written, and a child named by a reference cannot use the key of an agent on the worker that runs its parent; name the child as written or give it a worker_selector",
			agentKeyDenied, req.GetDagName())
	}
	if err != nil {
		return nil, err
	}
	if agents, open := spec.KeyedAgents(dag); !open && !slices.Contains(agents, req.GetAgent()) {
		return nil, status.Errorf(codes.PermissionDenied, "%s: no step of DAG %q runs the agent %q without a connection", agentKeyDenied, dag.Name, req.GetAgent())
	}
	return &coordinatorv1.ResolveAgentKeyResponse{Key: value}, nil
}

// needsAgentKey reports whether a step of dag can run on a key of keys, which
// may be nil. When a key cannot be read, the run needs one: a worker that asks
// for it fails the step, and an earlier one would run it on another login.
func needsAgentKey(ctx context.Context, dag *ir.DAG, keys agentkey.Store) bool {
	if keys == nil {
		return false
	}
	agents, open := spec.KeyedAgents(dag)
	if len(agents) == 0 && !open {
		return false
	}
	stored, err := keys.List(persis.WithStrictReads(ctx))
	if err != nil {
		logger.Warn(ctx, "Agent keys cannot be listed for a dispatch", tag.DAG(dag.Name), tag.Error(err))
		return true
	}
	return slices.ContainsFunc(stored, func(key agentkey.Key) bool { return open || slices.Contains(agents, key.Agent) })
}
