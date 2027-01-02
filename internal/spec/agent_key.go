// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

package spec

import (
	"github.com/dagucloud/dagu/v3/internal/agentcli"
	"github.com/dagucloud/dagu/v3/internal/ir"
)

// KeyedAgents returns what agentcli.KeyedAgents does, of every step of dag
// and its local DAGs.
func KeyedAgents(dag *ir.DAG) (agents []string, open bool) {
	walkSteps(dag, func(step ir.Step, _ string) {
		names, refers := agentcli.KeyedAgents(dag, step)
		agents, open = append(agents, names...), open || refers
	})
	for _, child := range dag.LocalDAGs {
		if child != nil {
			names, refers := KeyedAgents(child)
			agents, open = append(agents, names...), open || refers
		}
	}
	return agents, open
}
