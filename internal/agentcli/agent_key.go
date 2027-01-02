// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

package agentcli

import (
	"strings"

	"github.com/dagucloud/dagu/v3/internal/ir"
)

// AgentKey is how a CLI takes the key that Dagu keeps for an agent, which the
// vendor of the CLI issues for use without a person (Spec 067, "Agent keys").
// A CLI has one only when its vendor documents that the CLI uses the key also
// where a login is stored, so that no attempt runs on another account.
type AgentKey struct {
	// Env names the variable of the key.
	Env string
	// TokenEnv names the variables of other tokens, which the CLI uses only
	// without Env.
	TokenEnv []string
	// ProviderEnv names the variables that send the model requests of the
	// CLI to a provider with a credential of its own, also with Env.
	ProviderEnv []string
	// Check returns an error for a key that the CLI ignores, which would
	// leave it on a stored login. It is nil for a CLI that ignores none.
	Check func(key string) error
}

// IsCredential reports whether name is the name of a variable by which a step
// gives the CLI a credential of its own. An attempt of a step that sets one
// gets no key that Dagu keeps.
func (k *AgentKey) IsCredential(name string) bool {
	return isVariable(name, k.Env) || isVariable(name, k.TokenEnv...) || isVariable(name, k.ProviderEnv...)
}

// Environ returns env with key as the credential of the CLI. It drops the
// variables of ProviderEnv, which the CLI would follow instead.
func (k *AgentKey) Environ(env []string, key string) []string {
	out := make([]string, 0, len(env)+1)
	for _, entry := range env {
		name, _, _ := strings.Cut(entry, "=")
		if !isVariable(name, k.Env) && !isVariable(name, k.ProviderEnv...) {
			out = append(out, entry)
		}
	}
	return append(out, k.Env+"="+key)
}

// KeyedAgents returns the agents whose key step, a harness.run or agent.run
// step of dag, runs on when Dagu keeps one: that of each attempt that names
// no connection and whose CLI takes a key, outside a container. A name that
// selects nothing counts too: the snapshot of a run lacks the entries of
// harnesses, one of which can give the name to a CLI. open reports that the
// provider of such an attempt is a reference, which can name any agent.
func KeyedAgents(dag *ir.DAG, step ir.Step) (agents []string, open bool) {
	if step.ExecutorConfig.Type != "harness" || step.Container != nil || dag.Container != nil {
		return nil, false
	}
	for _, attempt := range ir.HarnessAttempts(step.ExecutorConfig.Config) {
		if _, connected := attempt[ir.HarnessConnectionKey]; connected {
			continue
		}
		name, _ := attempt["provider"].(string)
		name = strings.TrimSpace(name)
		if strings.Contains(name, "${") {
			open = true
			continue
		}
		provider := Resolve(name, dag.Harnesses)
		unknown := provider.CLI == nil && provider.Definition == nil
		if unknown || provider.CLI != nil && provider.CLI.AgentKey != nil {
			agents = append(agents, name)
		}
	}
	return agents, open
}
