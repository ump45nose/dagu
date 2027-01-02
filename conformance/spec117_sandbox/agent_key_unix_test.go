// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

//go:build linux || darwin

package spec117_sandbox_test

import (
	"fmt"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/dagucloud/dagu/v3/conformance/harness"
)

// ampStub is a CLI of the provider amp that tells whether it got the key of
// TestSandboxAgentKey, and prints it.
const ampStub = `#!/bin/sh
[ "$AMP_API_KEY" = made-up-agent-key ] && echo "got the key"
echo "key is $AMP_API_KEY"
`

// The CLI of an agent gets the key that dagu agent set-key stores, in its
// sandbox too, and the log of the step masks it. A later step in the same
// sandbox gets no key.
func TestSandboxAgentKey(t *testing.T) {
	t.Parallel()

	port := strconv.Itoa(harness.FreePort(t))
	h := newSandboxHost(t, smallSandboxes, "DAGU_HOST=127.0.0.1", "DAGU_PORT="+port)
	server := h.dagu.StartWithEnv(h.env, "server")
	t.Cleanup(server.Stop)
	var agents struct{ Agents []struct{ Name string } }
	getJSON(t, server, fmt.Sprintf("http://127.0.0.1:%s/api/v1/agents", port), &agents)
	require.NotEmpty(t, agents.Agents)
	h.dagu.RunWithStdin(h.env, strings.NewReader("made-up-agent-key\n"), "agent", "set-key", "amp", "--key-stdin").ExpectExitCode(0)

	h.dagu.WriteExecutable("stubs/amp", ampStub)
	steps := h.run(t, 0, "run_agent_key.yaml", "STUBS="+h.dagu.ProjectPath("stubs"))
	require.Equal(t, "got the key\nkey is *******\n", steps["agent"].Stdout)
	require.Equal(t, "no key\n", steps["beside"].Stdout)
}
