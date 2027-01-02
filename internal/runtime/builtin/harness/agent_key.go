// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

package harness

import (
	"context"
	"fmt"

	"github.com/dagucloud/dagu/v3/internal/agentcli"
	cmnvalue "github.com/dagucloud/dagu/v3/internal/cmn/value"
	"github.com/dagucloud/dagu/v3/internal/runtime"
)

// attemptKey is the key that Dagu keeps for the agent of an attempt (Spec
// 067, "Agent keys"). It reaches the process of the CLI alone.
type attemptKey struct {
	cli   *agentcli.AgentKey
	value string
}

// agentKey returns the key of the agent of cfg, an attempt without a model
// connection, and masks it in the logs of the step. It returns nil when Dagu
// keeps none, when the CLI takes none, and when the step gives the CLI a
// credential of its own. It fails when the agent can have a key that it does
// not get, since the CLI would run on another login.
func (e *harnessExecutor) agentKey(ctx context.Context, cfg providerConfig) (*attemptKey, error) {
	keys := runtime.GetDAGContext(ctx).AgentKeys
	if keys == nil || cfg.cli == nil || cfg.cli.AgentKey == nil || e.givesCredential(ctx, cfg.cli.AgentKey) {
		return nil, nil
	}
	value, err := keys.AgentKey(ctx, cfg.name, cfg.cli.Name)
	if err != nil {
		return nil, fmt.Errorf("%s: read the key of agent %s: %w", e.errorPrefix(), cfg.name, err)
	}
	if value == "" {
		return nil, nil
	}
	if e.maskSecrets != nil {
		e.maskSecrets(value)
	}
	return &attemptKey{cli: cfg.cli.AgentKey, value: value}, nil
}

// givesCredential reports whether the step gives the CLI of key a credential
// of its own, in a variable that the workflow sets. A variable of the Dagu
// process is none. Nor is one of an agent.run step that holds a secret of the
// run, which does not reach the CLI (Spec 103).
func (e *harnessExecutor) givesCredential(ctx context.Context, key *agentcli.AgentKey) bool {
	set := runtime.GetEnv(ctx).Scope.Except(cmnvalue.EnvSourceOS, cmnvalue.EnvSourceTools).ToMap()
	for name, value := range set {
		if value != "" && key.IsCredential(name) && (e.step.AgentRun == nil || !holdsSecret(value, runSecrets(ctx))) {
			return true
		}
	}
	return false
}

// environ returns env with the key as the credential of the CLI. A nil k
// changes nothing.
func (k *attemptKey) environ(env []string) []string {
	if k == nil {
		return env
	}
	return k.cli.Environ(env, k.value)
}
