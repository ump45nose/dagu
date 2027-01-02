// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

package cmd

import (
	"context"
	"net/http"
	"net/url"

	api "github.com/dagucloud/dagu/v3/api/v1"
)

// The agents REST API (Spec 067, "Agent keys"). A key belongs to the namespace
// that the client addresses.

func (c *remoteClient) agents(ctx context.Context) ([]api.Agent, error) {
	var out api.AgentListResponse
	if err := c.do(ctx, http.MethodGet, "/agents", nil, &out, nil); err != nil {
		return nil, err
	}
	return out.Agents, nil
}

func (c *remoteClient) setAgentKey(ctx context.Context, agent, key string) error {
	return c.do(ctx, http.MethodPut, agentKeyPath(agent), api.SetAgentKeyRequest{Key: &key}, nil, nil)
}

func (c *remoteClient) deleteAgentKey(ctx context.Context, agent string) error {
	return c.do(ctx, http.MethodDelete, agentKeyPath(agent), nil, nil, nil)
}

func agentKeyPath(agent string) string {
	return "/agents/" + url.PathEscape(agent) + "/key"
}
