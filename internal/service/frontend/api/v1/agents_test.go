// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

package api_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	apigen "github.com/dagucloud/dagu/v3/api/v1"
	"github.com/dagucloud/dagu/v3/internal/agentkey"
	"github.com/dagucloud/dagu/v3/internal/audit"
	"github.com/dagucloud/dagu/v3/internal/auth"
	"github.com/dagucloud/dagu/v3/internal/cmn/config"
	"github.com/dagucloud/dagu/v3/internal/cmn/crypto"
	"github.com/dagucloud/dagu/v3/internal/dagsettings"
	"github.com/dagucloud/dagu/v3/internal/namespace"
	"github.com/dagucloud/dagu/v3/internal/persis"
	persiststore "github.com/dagucloud/dagu/v3/internal/persis/store"
	"github.com/dagucloud/dagu/v3/internal/persis/testutil"
	"github.com/dagucloud/dagu/v3/internal/runtime"
	apiv1 "github.com/dagucloud/dagu/v3/internal/service/frontend/api/v1"
)

// testAgentKey is the made-up key of the tests.
const testAgentKey = "fk-made-up-agent-key"

// registeredBaseConfig is a base config that registers an agent of copilot.
type registeredBaseConfig struct{ dagsettings.BaseConfigStore }

func (registeredBaseConfig) GetSpec(context.Context) (string, error) {
	return "harnesses: {copilot-work: {cli: copilot}, claude-work: {cli: claude, config_dir: /srv/claude}}", nil
}

// newAgentsTestAPI returns the API of the namespace ops, with connections off
// and a base config that registers the agent copilot-work, its store of agent
// keys, and its audit log.
func newAgentsTestAPI(t *testing.T) (*apiv1.API, agentkey.Store, *recordingAuditStore) {
	t.Helper()
	enc, err := crypto.NewEncryptor("test-key")
	require.NoError(t, err)
	keys := persiststore.NewAgentKeyStore(testutil.NewMemoryBackend().Collection(persis.CollectionAgentKeys), enc)
	entries := &recordingAuditStore{}
	cfg := &config.Config{}
	runs := runtime.NewManager(nil, nil, cfg, runtime.WithManagerNamespace(namespace.Namespace{Name: "ops"}))
	return apiv1.New(nil, nil, nil, nil, runs, cfg, nil, nil, prometheus.NewRegistry(), nil,
		apiv1.WithBaseConfigStore(registeredBaseConfig{}), apiv1.WithAgentKeyStore(keys), apiv1.WithAuditService(audit.New(entries))), keys, entries
}

func setAgentKey(ctx context.Context, a *apiv1.API, agent, key string) error {
	resp, err := a.SetAgentKey(ctx, apigen.SetAgentKeyRequestObject{AgentName: agent, Body: &apigen.SetAgentKeyRequest{Key: &key}})
	return expectResponse[apigen.SetAgentKey204Response](resp, err)
}

func deleteAgentKey(ctx context.Context, a *apiv1.API, agent string) error {
	resp, err := a.DeleteAgentKey(ctx, apigen.DeleteAgentKeyRequestObject{AgentName: agent})
	return expectResponse[apigen.DeleteAgentKey204Response](resp, err)
}

// A key that is set is stored for the steps of the namespace, and no answer
// and no audit entry holds it, also while connections are off.
func TestAgentKeys(t *testing.T) {
	t.Parallel()
	a, keys, entries := newAgentsTestAPI(t)
	admin := asConnectionUser(auth.RoleAdmin, auth.AllWorkspaceAccess())
	list := func() []apigen.Agent {
		t.Helper()
		resp, err := a.ListAgents(admin, apigen.ListAgentsRequestObject{})
		require.NoError(t, err)
		assert.NotContains(t, mustJSON(t, resp), testAgentKey)
		return resp.(apigen.ListAgents200JSONResponse).Agents
	}

	assert.Equal(t, []apigen.Agent{
		{Name: "amp", Cli: "amp", KeyVariable: "AMP_API_KEY"},
		{Name: "copilot", Cli: "copilot", KeyVariable: "COPILOT_GITHUB_TOKEN"},
		{Name: "copilot-work", Cli: "copilot", KeyVariable: "COPILOT_GITHUB_TOKEN"},
		{Name: "droid", Cli: "droid", KeyVariable: "FACTORY_API_KEY"},
	}, list())

	require.NoError(t, setAgentKey(admin, a, "copilot-work", testAgentKey))
	stored, err := keys.Get(admin, "copilot-work")
	require.NoError(t, err)
	assert.Equal(t, testAgentKey, stored.Value)
	assert.Equal(t, "copilot", stored.CLI)
	agents := list()
	assert.Nil(t, agents[1].KeySetAt, "the key of copilot-work is not one of copilot")
	require.NotNil(t, agents[2].KeySetAt)
	assert.True(t, stored.UpdatedAt.Equal(*agents[2].KeySetAt))

	require.NoError(t, deleteAgentKey(admin, a, "copilot-work"))
	assert.Nil(t, list()[2].KeySetAt)
	requireStatus(t, http.StatusNotFound, deleteAgentKey(admin, a, "copilot-work"))

	var actions []string
	for _, entry := range entries.entries {
		assert.Equal(t, audit.CategoryConnection, entry.Category)
		actions = append(actions, entry.Action)
	}
	assert.Equal(t, []string{"agent_key_set", "agent_key_delete"}, actions)
	assert.NotContains(t, mustJSON(t, entries.entries), testAgentKey)
}

// A refused key says what to do and never quotes the key.
func TestSetAgentKeyRefuses(t *testing.T) {
	t.Parallel()
	a, _, _ := newAgentsTestAPI(t)
	admin := asConnectionUser(auth.RoleAdmin, auth.AllWorkspaceAccess())
	for _, tc := range []struct {
		name, agent, key, want string
	}{
		{"UnknownAgent", "claude", testAgentKey, `agent "claude" takes no key; the agents that take one are amp, copilot, copilot-work, droid`},
		{"UnregisteredAgent", "copilot-personal", testAgentKey, `no agent "copilot-personal" is registered; add it to harnesses in the base config of the namespace, with cli: copilot`},
		{"Empty", "droid", "", "the key is empty"},
		{"Space", "droid", testAgentKey + " ", "the key has a space or another character that no key has"},
		{"ClassicToken", "copilot", "ghp_made-up", "fine-grained"},
		{"ClassicTokenOfRegisteredAgent", "copilot-work", "ghp_made-up", "fine-grained"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := setAgentKey(admin, a, tc.agent, tc.key)
			requireStatus(t, http.StatusBadRequest, err)
			require.ErrorContains(t, err, tc.want)
			if tc.key != "" {
				assert.NotContains(t, err.Error(), tc.key)
			}
		})
	}
}

// A viewer of the namespace sees which agents have a key, and a manager sets
// and removes one, as with a connection.
func TestAgentKeysRoles(t *testing.T) {
	t.Parallel()
	a, _, _ := newAgentsTestAPI(t)
	grant := func(namespace string, role auth.Role) context.Context {
		return asConnectionUser(auth.RoleViewer, &auth.WorkspaceAccess{Grants: []auth.WorkspaceGrant{{Workspace: namespace, Role: role}}})
	}
	list := func(ctx context.Context) error {
		resp, err := a.ListAgents(ctx, apigen.ListAgentsRequestObject{})
		return expectResponse[apigen.ListAgents200JSONResponse](resp, err)
	}

	require.NoError(t, list(grant("ops", auth.RoleViewer)))
	requireForbidden(t, setAgentKey(grant("ops", auth.RoleDeveloper), a, "amp", testAgentKey))
	require.NoError(t, setAgentKey(grant("ops", auth.RoleManager), a, "amp", testAgentKey))
	requireForbidden(t, deleteAgentKey(grant("ops", auth.RoleDeveloper), a, "amp"))
	requireStatus(t, http.StatusNotFound, list(grant("billing", auth.RoleManager)))
	requireStatus(t, http.StatusNotFound, deleteAgentKey(grant("billing", auth.RoleManager), a, "amp"))
	require.NoError(t, deleteAgentKey(grant("ops", auth.RoleManager), a, "amp"))
}
