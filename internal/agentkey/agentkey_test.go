// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

package agentkey_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/dagucloud/dagu/v3/internal/agentkey"
	"github.com/dagucloud/dagu/v3/internal/cmn/crypto"
	"github.com/dagucloud/dagu/v3/internal/ir"
	"github.com/dagucloud/dagu/v3/internal/persis"
	"github.com/dagucloud/dagu/v3/internal/persis/store"
	"github.com/dagucloud/dagu/v3/internal/persis/testutil"
)

// An agent gets its own key, an agent without one gets none, and a key that
// was set while the name ran another CLI is refused, since its vendor is
// another.
func TestValue(t *testing.T) {
	t.Parallel()
	enc, err := crypto.NewEncryptor("test-key")
	require.NoError(t, err)
	keys := store.NewAgentKeyStore(testutil.NewMemoryBackend().Collection(persis.CollectionAgentKeys), enc)
	key, err := agentkey.New(agentkey.Agents(nil), "droid", "fk-made-up")
	require.NoError(t, err)
	require.NoError(t, keys.Set(t.Context(), key))

	value, err := agentkey.Value(t.Context(), keys, "droid", "droid")
	require.NoError(t, err)
	assert.Equal(t, "fk-made-up", value)

	value, err = agentkey.Value(t.Context(), keys, "amp", "amp")
	require.NoError(t, err)
	assert.Empty(t, value)

	value, err = agentkey.Value(t.Context(), keys, "droid", "amp")
	assert.EqualError(t, err, `the key was set while droid ran droid, and it now runs amp; set its key again with "dagu agent set-key droid"`)
	assert.Empty(t, value)
}

// The agents that take a key are the CLIs that do and the registered agents of
// those, in name order. A custom harness with the name of a CLI takes its place.
func TestAgents(t *testing.T) {
	t.Parallel()
	names := func(defs ir.HarnessDefinitions) []string {
		var names []string
		for _, agent := range agentkey.Agents(defs) {
			names = append(names, agent.Name+" runs "+agent.CLI.Name)
		}
		return names
	}
	assert.Equal(t, []string{"amp runs amp", "copilot runs copilot", "droid runs droid"}, names(nil))
	assert.Equal(t, []string{"copilot runs copilot", "copilot-work runs copilot", "droid runs droid"}, names(ir.HarnessDefinitions{
		"amp":          {Binary: "my-amp"},
		"claude-work":  {Agent: &ir.RegisteredAgent{CLI: "claude"}},
		"copilot":      {Agent: &ir.RegisteredAgent{CLI: "copilot", Model: "gpt-5"}},
		"copilot-work": {Agent: &ir.RegisteredAgent{CLI: "copilot"}},
	}))
}
