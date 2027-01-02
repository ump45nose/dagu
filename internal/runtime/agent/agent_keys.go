// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

package agent

import (
	"context"

	"github.com/dagucloud/dagu/v3/internal/agentkey"
	"github.com/dagucloud/dagu/v3/internal/runtime"
)

// AgentKeySource is the part of a ConnectionChecker that gives a run the keys
// that Dagu keeps for the agents of its namespace (Spec 067, "Agent keys").
// The steps of a checker without it run as if Dagu kept none.
type AgentKeySource interface {
	// AgentKeys returns the keys of a run, or nil when the checker has none.
	AgentKeys() runtime.AgentKeys
}

// CheckerOption sets what a ConnectionChecker gives its runs beside their
// connections.
type CheckerOption func(*agentKeySource)

// WithAgentKeys gives the runs of a checker the keys of store, which keeps
// those of their namespace, whether or not connections are on.
func WithAgentKeys(store agentkey.Store) CheckerOption {
	return func(s *agentKeySource) { s.store = store }
}

// agentKeySource is the AgentKeySource of a checker of this process.
type agentKeySource struct{ store agentkey.Store }

func newAgentKeySource(opts []CheckerOption) agentKeySource {
	var s agentKeySource
	for _, opt := range opts {
		opt(&s)
	}
	return s
}

var (
	_ AgentKeySource = (*storeConnectionChecker)(nil)
	_ AgentKeySource = disabledConnectionChecker{}
)

func (s agentKeySource) AgentKeys() runtime.AgentKeys {
	if s.store == nil {
		return nil
	}
	return storeAgentKeys(s)
}

type storeAgentKeys struct{ store agentkey.Store }

func (k storeAgentKeys) AgentKey(ctx context.Context, agent, cli string) (string, error) {
	return agentkey.Value(ctx, k.store, agent, cli)
}

// agentKeys returns the keys of the agents of the run, or nil when its
// checker has none or the run is a workflow test case, which reads no
// credential that Dagu keeps.
func (a *Agent) agentKeys() runtime.AgentKeys {
	if a.testSideEffects != nil {
		return nil
	}
	source, ok := a.connectionChecker.(AgentKeySource)
	if !ok {
		return nil
	}
	return source.AgentKeys()
}
