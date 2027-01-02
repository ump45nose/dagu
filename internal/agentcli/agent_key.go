// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

package agentcli

import (
	"strings"

	"github.com/dagucloud/dagu/v3/internal/ir"
)

// AgentKey tells that Dagu can keep a key for an agent of a CLI, which the
// vendor of the CLI issues for use without a person, and that the CLI takes in
// its KeyEnv (Spec 067, "Agent keys"). A CLI has one only when it uses the key
// also where a login is stored, and does not go on with that login when its
// vendor refuses the key, so that no attempt runs on another account.
type AgentKey struct {
	// Args are the options that keep the CLI from a stored login, for a CLI
	// that goes on with one after a refused key. They leave it KeyEnv and
	// CredentialEnv.
	Args []string
	// Check returns an error for a key of a kind that the CLI never takes. It
	// is nil for a CLI that takes every kind.
	Check func(key string) error
}

// KeyEnviron returns env with key, the key that Dagu keeps, as the credential
// of the CLI. It drops the variables of CredentialEnv, which the CLI would
// follow instead.
func (c *CLI) KeyEnviron(env []string, key string) []string {
	out := make([]string, 0, len(env)+1)
	for _, entry := range env {
		name, _, _ := strings.Cut(entry, "=")
		if !isVariable(name, c.KeyEnv) && !isVariable(name, c.CredentialEnv...) {
			out = append(out, entry)
		}
	}
	return append(out, c.KeyEnv+"="+key)
}

// KeyedAgents returns the agents whose key step, a harness.run or agent.run
// step of dag, runs on when Dagu keeps one: that of each attempt that names
// no connection and whose CLI takes a key, outside a container. open reports
// that the provider of such an attempt is a reference, which can name any agent.
func KeyedAgents(dag *ir.DAG, step ir.Step) (agents []string, open bool) {
	if step.ExecutorConfig.Type != "harness" || step.Container != nil || dag.Container != nil {
		return nil, false
	}
	for _, attempt := range Attempts(step.ExecutorConfig.Config, dag.Harnesses) {
		if _, connected := attempt[ir.HarnessConnectionKey]; connected {
			continue
		}
		name, _ := attempt["provider"].(string)
		name = strings.TrimSpace(name)
		if strings.Contains(name, "${") {
			open = true
			continue
		}
		if cli := Resolve(name, dag.Harnesses).CLI; cli != nil && cli.AgentKey != nil {
			agents = append(agents, name)
		}
	}
	return agents, open
}
