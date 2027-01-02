// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"

	"github.com/dagucloud/dagu/v3/api/v1"
	"github.com/dagucloud/dagu/v3/internal/agentcli"
	"github.com/dagucloud/dagu/v3/internal/agentkey"
	"github.com/dagucloud/dagu/v3/internal/audit"
	"github.com/dagucloud/dagu/v3/internal/auth"
	"github.com/dagucloud/dagu/v3/internal/cmn/logger"
	"github.com/dagucloud/dagu/v3/internal/cmn/logger/tag"
	"github.com/dagucloud/dagu/v3/internal/ir"
	"github.com/dagucloud/dagu/v3/internal/spec"
)

// The keys of agents (Spec 067, "Agent keys") have the rights and the audit
// category of connections, and exist whether or not connections are on.

var errAgentKeysUnavailable = &Error{
	HTTPStatus: http.StatusServiceUnavailable,
	Code:       api.ErrorCodeInternalError,
	Message:    "The store of agent keys is not available on this server",
}

// ListAgents lists the agents that take a key, and tells which of them have
// one in the API's namespace.
func (a *API) ListAgents(ctx context.Context, _ api.ListAgentsRequestObject) (api.ListAgentsResponseObject, error) {
	if _, err := a.agentKeyNamespace(ctx, auth.Role.IsSet); err != nil {
		return nil, err
	}
	agents, err := a.keyAgents(ctx)
	if err != nil {
		return nil, err
	}
	keys, err := a.agentKeyStore.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to list agent keys: %w", err)
	}
	resp := api.ListAgents200JSONResponse{Agents: []api.Agent{}}
	for _, agent := range agents {
		entry := api.Agent{Name: agent.Name, Cli: agent.CLI.Name, KeyVariable: agent.CLI.KeyEnv}
		if i := slices.IndexFunc(keys, func(key agentkey.Key) bool { return key.Agent == agent.Name }); i >= 0 {
			entry.KeySetAt = &keys[i].UpdatedAt
		}
		resp.Agents = append(resp.Agents, entry)
	}
	return resp, nil
}

// SetAgentKey stores the key of an agent in place of the one that it has.
func (a *API) SetAgentKey(ctx context.Context, request api.SetAgentKeyRequestObject) (api.SetAgentKeyResponseObject, error) {
	namespace, err := a.agentKeyNamespace(ctx, auth.Role.CanManageAudit)
	if err != nil {
		return nil, err
	}
	agents, err := a.keyAgents(ctx)
	if err != nil {
		return nil, err
	}
	key, err := agentkey.New(agents, request.AgentName, valueOf(request.Body.Key))
	if err != nil {
		return nil, badConnectionRequest(err.Error())
	}
	if err := a.agentKeyStore.Set(ctx, key); err != nil {
		return nil, fmt.Errorf("failed to store the agent key: %w", err)
	}
	a.logAudit(ctx, audit.CategoryConnection, "agent_key_set", map[string]any{"namespace": namespace, "agent": key.Agent, "cli": key.CLI})
	return api.SetAgentKey204Response{}, nil
}

// DeleteAgentKey removes the key of an agent, also of one that takes no key
// any more.
func (a *API) DeleteAgentKey(ctx context.Context, request api.DeleteAgentKeyRequestObject) (api.DeleteAgentKeyResponseObject, error) {
	namespace, err := a.agentKeyNamespace(ctx, auth.Role.CanManageAudit)
	if err != nil {
		return nil, err
	}
	err = a.agentKeyStore.Delete(ctx, request.AgentName)
	if errors.Is(err, agentkey.ErrNotFound) {
		return nil, &Error{HTTPStatus: http.StatusNotFound, Code: api.ErrorCodeNotFound, Message: fmt.Sprintf("Agent %q has no key", request.AgentName)}
	}
	if err != nil {
		return nil, fmt.Errorf("failed to remove the agent key: %w", err)
	}
	a.logAudit(ctx, audit.CategoryConnection, "agent_key_delete", map[string]any{"namespace": namespace, "agent": request.AgentName})
	return api.DeleteAgentKey204Response{}, nil
}

// keyAgents returns the agents of the API's namespace that take a key. The
// base config of the namespace registers those with a name of their own.
func (a *API) keyAgents(ctx context.Context) ([]agentcli.Provider, error) {
	if a.baseConfigStore == nil {
		return agentkey.Agents(nil), nil
	}
	var defs ir.HarnessDefinitions
	baseConfig, err := a.baseConfigStore.GetSpec(ctx)
	if err == nil {
		defs, err = spec.BaseHarnesses([]byte(baseConfig))
	}
	if err != nil {
		// The error can quote the base config, which a viewer may not read.
		logger.Error(ctx, "Failed to load base config", tag.Error(err))
		return nil, ErrFailedToLoadBaseConfig
	}
	return agentkey.Agents(defs), nil
}

// agentKeyNamespace returns the namespace of the keys that the API serves,
// once the caller is found to have a role there that allowed accepts.
func (a *API) agentKeyNamespace(ctx context.Context, allowed func(auth.Role) bool) (string, error) {
	if a.agentKeyStore == nil {
		return "", errAgentKeysUnavailable
	}
	return a.connectionOwner(ctx, allowed)
}
