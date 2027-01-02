// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

package migration

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dagucloud/dagu/v3/internal/cmn/config"
	"github.com/dagucloud/dagu/v3/internal/eventstore"
	"github.com/dagucloud/dagu/v3/internal/incident"
	"github.com/dagucloud/dagu/v3/internal/ir"
	"github.com/dagucloud/dagu/v3/internal/namespace"
	persisfile "github.com/dagucloud/dagu/v3/internal/persis/file"
	"github.com/dagucloud/dagu/v3/internal/persis/file/namespaceregistry"
	"github.com/dagucloud/dagu/v3/internal/service/chatbridge"
	incidentservice "github.com/dagucloud/dagu/v3/internal/service/incident"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// putProvider saves a provider whose ID and name are id.
func putProvider(t *testing.T, incidents incident.Store, id, routingKey string) {
	t.Helper()
	require.NoError(t, incidents.SaveProvider(context.Background(), &incident.Provider{
		ID: id, Name: id, Type: incident.ProviderPagerDuty, Enabled: true,
		PagerDuty: &incident.PagerDutyProvider{RoutingKey: routingKey},
	}))
}

// putPolicies saves the policies of a DAG, or of the whole store for the DAG
// "", with a policy for each of providers.
func putPolicies(t *testing.T, incidents incident.Store, dag string, enabled bool, providers ...string) {
	t.Helper()
	set := &incident.PolicySet{Scope: incident.PolicyScopeGlobal, Enabled: true}
	if dag != "" {
		set.Scope, set.DAGName = incident.PolicyScopeDAG, dag
	}
	for _, id := range providers {
		set.Policies = append(set.Policies, incident.Policy{ID: id, ProviderID: id, Enabled: enabled})
	}
	require.NoError(t, incidents.SavePolicySet(context.Background(), set))
}

// putIncident saves an open incident of provider for a run of dag in
// workspace.
func putIncident(t *testing.T, incidents incident.Store, provider, workspace, dag string) {
	t.Helper()
	require.NoError(t, incidents.SaveState(context.Background(), &incident.IncidentState{
		ID: dag, ProviderID: provider, PolicyID: provider, Workspace: workspace, DAGName: dag,
		DedupKey: "dagu:" + dag, Status: incident.IncidentStatusOpen, OpenedAt: time.Now(),
	}))
}

// putSharedProviders saves the providers of a v2 install, where the global
// policies and those of workspace con name shared, the policies of billing's
// DAG invoices, which are turned off, name dag, and an open incident of
// invoices names open. An open incident of cleanup, a DAG of the default
// namespace, names stays, and nothing names unused.
func putSharedProviders(t *testing.T, cfg *config.Config) {
	t.Helper()
	incidents := newV2Settings(t, cfg).incidents
	for _, id := range []string{"shared", "dag", "open", "stays", "unused"} {
		putProvider(t, incidents, id, "key-"+id)
	}
	putPolicies(t, incidents, "", true, "shared")
	putPolicies(t, incidents, "invoices", false, "dag")
	require.NoError(t, incidents.SavePolicySet(context.Background(), &incident.PolicySet{
		Scope: incident.PolicyScopeWorkspace, Workspace: "con", Enabled: true,
		Policies: []incident.Policy{{ID: "con", ProviderID: "shared", Enabled: true}},
	}))
	putIncident(t, incidents, "open", "billing", "invoices")
	putIncident(t, incidents, "stays", "", "cleanup")
}

func incidentStore(t *testing.T, cfg *config.Config, name string) incident.Store {
	t.Helper()
	settings, err := persisfile.NewNamespaceSettings(cfg, persisfile.NewServerStores(cfg), name)
	require.NoError(t, err)
	incidents, err := settings.IncidentStore()
	require.NoError(t, err)
	return incidents
}

// routingKeys returns the routing key of each provider of incidents, by its
// ID.
func routingKeys(t *testing.T, incidents incident.Store) map[string]string {
	t.Helper()
	providers, err := incidents.ListProviders(context.Background())
	require.NoError(t, err)
	keys := make(map[string]string, len(providers))
	for _, p := range providers {
		keys[p.ID] = p.PagerDuty.RoutingKey
	}
	return keys
}

// Each namespace made from a workspace gets a copy of the providers that its
// policies, those of its DAGs, and its open incidents name, and the default
// namespace keeps every provider. A start killed before any of the copies goes
// on to the same result. The next successful run of the DAG then resolves its
// incident.
func TestRunGivesNamespacesTheirIncidentProviders(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	var in *workspaceInstall
	kills := 0
	for killed := true; killed; {
		in = newWorkspaceInstall(t)
		putSharedProviders(t, in.cfg)
		m := newStateMigrator(t, in.cfg)
		planned := m.planMoves
		m.planMoves = func(ctx context.Context, version int) ([]move, error) {
			if version != 10 {
				return planned(ctx, version)
			}
			left := kills
			return sharedSettingsPlanner(in.cfg, incidentProviders, func() error {
				if left == 0 {
					return errKilled
				}
				left--
				return nil
			})(ctx)
		}
		err := m.Run(ctx)
		if killed = err != nil; killed {
			require.ErrorIs(t, err, errKilled)
			require.NoError(t, newStateMigrator(t, in.cfg).Run(ctx))
			kills++
		}
		for name, want := range map[string]map[string]string{
			"billing": {"shared": "key-shared", "dag": "key-dag", "open": "key-open"},
			"con-2":   {"shared": "key-shared"},
			namespace.DefaultName: {
				"shared": "key-shared", "dag": "key-dag", "open": "key-open", "stays": "key-stays", "unused": "key-unused",
			},
		} {
			assert.Equal(t, want, routingKeys(t, incidentStore(t, in.cfg, name)), "%s, after %d kills", name, kills)
		}
		assert.NoDirExists(t, filepath.Join(in.cfg.Paths.DataDir, "incidents", "providers"))
	}
	assert.GreaterOrEqual(t, kills, 4, "billing gets three copies and con-2 one")

	assert.Equal(t, []map[string]any{
		{"routing_key": "key-open", "event_action": "resolve", "dedup_key": "dagu:invoices"},
	}, succeed(t, in.cfg, "billing", "invoices"))
	open, err := incidentStore(t, in.cfg, "billing").ListOpenStates(ctx)
	require.NoError(t, err)
	assert.Empty(t, open)
}

// An open incident goes to the namespace of the workspace that it names, also
// when another DAG has the same name, and the next successful run of each DAG
// resolves its own. A DAG needs no runs for it, since a cleanup may have
// deleted them. An incident of a workspace that is gone stays in the default
// namespace.
func TestRunMovesIncidentWithItsWorkspace(t *testing.T) {
	t.Parallel()
	in := newWorkspaceInstall(t)
	in.writeFile(t, "dags/billing-cleanup.yaml", "name: cleanup\nlabels:\n  - workspace: billing\nsteps:\n  - run: echo\n")
	in.writeRun(t, in.cfg.Paths.DAGRunsDir, "cleanup", "run_b", []string{"workspace=billing"}, 1)
	in.writeRun(t, in.cfg.Paths.DAGRunsDir, "cleanup", "run_d", nil, 1)
	in.writeDAG(t, "archive", "billing")
	incidents := newV2Settings(t, in.cfg).incidents
	for _, id := range []string{"billing", "none", "gone"} {
		putProvider(t, incidents, id, "key-"+id)
	}
	putIncident(t, incidents, "billing", "billing", "cleanup")
	putIncident(t, incidents, "billing", "billing", "archive")
	putIncident(t, incidents, "none", "", "cleanup")
	putIncident(t, incidents, "gone", "nowhere", "typo")

	require.NoError(t, newStateMigrator(t, in.cfg).Run(context.Background()))

	assert.Equal(t, map[string]string{"billing": "key-billing"}, routingKeys(t, incidentStore(t, in.cfg, "billing")))
	for _, resolved := range []struct{ namespace, dag, routingKey string }{
		{"billing", "cleanup", "key-billing"},
		{"billing", "archive", "key-billing"},
		{namespace.DefaultName, "cleanup", "key-none"},
		{namespace.DefaultName, "typo", "key-gone"},
	} {
		assert.Equal(t, []map[string]any{
			{"routing_key": resolved.routingKey, "event_action": "resolve", "dedup_key": "dagu:" + resolved.dag},
		}, succeed(t, in.cfg, resolved.namespace, resolved.dag), "%s in %s", resolved.dag, resolved.namespace)
	}
}

// succeed delivers a successful run of dag in the namespace called name to
// the incidents there, and returns the requests that PagerDuty gets.
func succeed(t *testing.T, cfg *config.Config, name, dag string) []map[string]any {
	t.Helper()
	pagerDuty := &pagerDutyRequests{t: t}
	service := incidentservice.New(incidentStore(t, cfg, name), incidentservice.WithHTTPClient(&http.Client{Transport: pagerDuty}))
	success := chatbridge.NotificationEvent{
		Type:   eventstore.TypeDAGRunSucceeded,
		Status: &ir.DAGRunStatus{Name: dag, DAGRunID: "run_2", AttemptID: "a1", Status: ir.Succeeded},
	}
	for _, destination := range service.NotificationDestinationsForEvent(success) {
		require.True(t, service.FlushNotificationBatch(context.Background(), destination,
			chatbridge.NotificationBatch{Events: []chatbridge.NotificationEvent{success}}, false))
	}
	return pagerDuty.bodies
}

// pagerDutyRequests answers each request as PagerDuty does and keeps its
// body.
type pagerDutyRequests struct {
	t      *testing.T
	bodies []map[string]any
}

func (p *pagerDutyRequests) RoundTrip(req *http.Request) (*http.Response, error) {
	defer func() { _ = req.Body.Close() }()
	var body map[string]any
	require.NoError(p.t, json.NewDecoder(req.Body).Decode(&body))
	p.bodies = append(p.bodies, body)
	return &http.Response{StatusCode: http.StatusAccepted, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
}

// An earlier release left the providers where v2 keeps them, for every
// namespace to use. Each namespace, also one that was not made from a
// workspace, gets a copy of those it uses, and the default namespace gets all
// of them, also when a start is killed between.
func TestRunMovesIncidentProvidersOfEarlierRelease(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	// v2.32 stopped at version 6, and version 9 moved the channels only.
	for _, version := range []int{6, 9} {
		in := newWorkspaceInstall(t)
		v2 := newV2Settings(t, in.cfg).incidents
		for _, id := range []string{"default", "policy", "dag", "open", "resolved", "unused"} {
			putProvider(t, v2, id, "key-"+id)
		}
		_, err := namespaceregistry.New(in.cfg.Paths.DataDir).Create(ctx, namespace.CreateInput{Name: "weather"})
		require.NoError(t, err)
		putPolicies(t, incidentStore(t, in.cfg, namespace.DefaultName), "", true, "default")
		weather := incidentStore(t, in.cfg, "weather")
		putPolicies(t, weather, "", true, "policy", "gone")
		putPolicies(t, weather, "forecast", false, "dag")
		putIncident(t, weather, "open", "", "forecast")
		require.NoError(t, weather.SaveState(ctx, &incident.IncidentState{
			ProviderID: "resolved", DAGName: "forecast", DedupKey: "old", Status: incident.IncidentStatusResolved,
		}))
		earlier := newStateMigrator(t, in.cfg)
		require.NoError(t, earlier.journal.writeStatus(statusFile{Progress: Progress{Phase: phaseDone}, Version: version}))

		killed := newStateMigrator(t, in.cfg)
		killed.afterMove = func(int) error { return errKilled }
		require.ErrorIs(t, killed.Run(ctx), errKilled)
		require.NoError(t, newStateMigrator(t, in.cfg).Run(ctx))

		assert.Equal(t, map[string]string{"policy": "key-policy", "dag": "key-dag", "open": "key-open"}, routingKeys(t, weather))
		assert.Equal(t, map[string]string{
			"default": "key-default", "policy": "key-policy", "dag": "key-dag", "open": "key-open",
			"resolved": "key-resolved", "unused": "key-unused",
		}, routingKeys(t, incidentStore(t, in.cfg, namespace.DefaultName)))
	}
}

// An undo gives v2 the default namespace's version of a provider, which wins
// over the copies, and the providers added since. The policies are those of
// v2 again, also for an install that had none.
func TestUndoGivesIncidentProvidersBack(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, hadIncidents := range []bool{true, false} {
		in := newWorkspaceInstall(t)
		want := map[string]string{"added": "key-added", "team": "key-team"}
		if hadIncidents {
			putSharedProviders(t, in.cfg)
			for _, id := range []string{"dag", "open", "stays", "unused"} {
				want[id] = "key-" + id
			}
			want["shared"] = "changed"
		}
		update(t, in.cfg)
		defaults, billing := incidentStore(t, in.cfg, namespace.DefaultName), incidentStore(t, in.cfg, "billing")
		putProvider(t, defaults, "added", "key-added")
		putProvider(t, billing, "team", "key-team")
		if hadIncidents {
			putProvider(t, defaults, "shared", "changed")
			putProvider(t, billing, "shared", "changed by billing")
		}
		putPolicies(t, defaults, "", true, "added")

		_, err := NewUndo(in.cfg, &fakeServices{}).Run(ctx)
		require.NoError(t, err)

		v2 := newV2Settings(t, in.cfg).incidents
		assert.Equal(t, want, routingKeys(t, v2))
		global, err := policySet(ctx, v2, incident.PolicyScopeGlobal, "", "")
		require.NoError(t, err)
		if hadIncidents {
			require.NotNil(t, global)
			assert.Equal(t, []string{"shared"}, policyIDs(global))
		} else {
			assert.Nil(t, global, "v2 had no policies")
		}
	}
}
