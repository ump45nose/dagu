// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

package cmd

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	api "github.com/dagucloud/dagu/v3/api/v1"
)

var agentKeySetAt = time.Date(2027, 1, 2, 9, 30, 0, 0, time.UTC)

func agentReplies() map[string]any {
	return map[string]any{
		"GET /agents": api.AgentListResponse{Agents: []api.Agent{
			{Name: "copilot", Cli: "copilot", KeyVariable: "COPILOT_GITHUB_TOKEN"},
			{Name: "droid", Cli: "droid", KeyVariable: "FACTORY_API_KEY", KeySetAt: &agentKeySetAt},
		}},
		"PUT /agents/droid/key":    nil,
		"DELETE /agents/droid/key": nil,
	}
}

func TestAgentList(t *testing.T) {
	t.Parallel()
	_, client := newFakeConnectionAPI(t, agentReplies())
	c, out := testConnectionCLI(client, strings.NewReader(""), nil)

	require.NoError(t, c.listAgents(context.Background()))

	assert.Equal(t, "NAME     CLI      VARIABLE              KEY\n"+
		"copilot  copilot  COPILOT_GITHUB_TOKEN  none\n"+
		"droid    droid    FACTORY_API_KEY       set at "+formatConnectionTime(&agentKeySetAt)+"\n", out.String())
}

// set-key sends the first line of stdin, and never prints it.
func TestAgentSetKey(t *testing.T) {
	t.Parallel()
	const key = "fk-made-up-agent-key"
	fake, client := newFakeConnectionAPI(t, agentReplies())
	c, out := testConnectionCLI(client, strings.NewReader(key+"\n"), nil)

	require.NoError(t, c.setAgentKey(context.Background(), "droid", true))

	assert.Contains(t, fake.sent(), "PUT /agents/droid/key?namespace=ops&project=ops")
	var body map[string]any
	fake.body(t, "PUT /agents/droid/key", &body)
	assert.Equal(t, map[string]any{"key": key}, body)
	assert.Equal(t, "Set the key of agent droid in namespace ops. Its CLI gets the key in FACTORY_API_KEY.\n", out.String())
}

// set-key refuses an agent that takes no key, and a run that nobody can type a
// key in, before it sends anything.
func TestAgentSetKeyRefuses(t *testing.T) {
	t.Parallel()
	fake, client := newFakeConnectionAPI(t, agentReplies())
	c, _ := testConnectionCLI(client, strings.NewReader(""), nil)

	require.EqualError(t, c.setAgentKey(context.Background(), "claude", true), `agent "claude" takes no key; the agents that take one are copilot, droid`)
	require.ErrorContains(t, c.setAgentKey(context.Background(), "copilot-work", true), `no agent "copilot-work" is registered`)
	require.ErrorContains(t, c.setAgentKey(context.Background(), "droid", false), "pass --key-stdin with the key on stdin")
	for _, request := range fake.sent() {
		assert.NotContains(t, request, "PUT")
	}
}

// Without a terminal, remove-key needs --yes, and removes nothing without it.
func TestAgentRemoveKey(t *testing.T) {
	t.Parallel()
	fake, client := newFakeConnectionAPI(t, agentReplies())
	c, out := testConnectionCLI(client, strings.NewReader(""), nil)

	require.ErrorContains(t, c.removeAgentKey(context.Background(), "droid", false), "pass --yes")
	assert.Empty(t, fake.sent())

	require.NoError(t, c.removeAgentKey(context.Background(), "droid", true))
	assert.Equal(t, []string{"DELETE /agents/droid/key?namespace=ops&project=ops"}, fake.sent())
	assert.Contains(t, out.String(), "The key stays valid at its vendor until you revoke it there.\n")
}

// A server that predates agent keys is named as the reason, and the answer of
// a server that has them stays as it is.
func TestAgentKeysUnserved(t *testing.T) {
	t.Parallel()
	_, client := newFakeConnectionAPI(t, map[string]any{"DELETE /agents/droid/key": 404})
	c, _ := testConnectionCLI(client, strings.NewReader(""), nil)

	assert.EqualError(t, c.whenUnserved(c.listAgents(context.Background()), "agent keys"),
		"the server at "+client.baseURL+" does not serve agent keys; upgrade it to use this command")
	assert.EqualError(t, c.whenUnserved(c.removeAgentKey(context.Background(), "droid", true), "agent keys"), "Not Found")
}
