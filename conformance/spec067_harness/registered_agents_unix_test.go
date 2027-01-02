// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

//go:build unix

package spec067_harness_test

import (
	"os"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/dagucloud/dagu/v3/conformance/harness"
)

// Two registered agents of one CLI each run on their own login, and their
// model applies to a step that sets none. An agent without a login fails
// before its CLI starts, although the CLI has one on the host, and the next
// entry of fallback runs (Spec 067 "Registered agents").
func TestHarnessRegisteredAgents(t *testing.T) {
	t.Parallel()

	dagu := harness.NewRunner(t)
	dagu.WriteExecutable("bin/claude", `#!/bin/sh
echo "login ${CLAUDE_CONFIG_DIR:-of the host} ${ANTHROPIC_API_KEY}"
for arg; do [ "$prev" = --model ] && echo "model $arg"; prev=$arg; done
exit 0
`)
	dagu.WriteFile("agents.yaml", `working_dir: .
harnesses:
  claude-work: { cli: claude, config_dir: /srv/work, model: opus }
  claude-home: { cli: claude, config_dir: /srv/home }
  claude-none: { cli: claude }
harness:
  provider: claude-work
steps:
  - id: default
    action: harness.run
    with: { prompt: Review. }
  - id: own_model
    action: harness.run
    with: { prompt: Review., provider: claude-home, model: haiku }
  - id: fallback
    action: harness.run
    with: { prompt: Review., provider: claude-none, fallback: [{ provider: claude-home }] }
  - id: none
    action: harness.run
    with: { prompt: Review., provider: claude-none }
`)
	env := []string{"PATH=" + dagu.ProjectPath("bin") + ":" + os.Getenv("PATH"), "ANTHROPIC_API_KEY=key-of-the-host"}
	result := dagu.RunWithEnv(env, "start", "agents.yaml")
	result.ExpectExitCode(1)
	requireLines(t, stepStdout(t, result.Stdout(), 0), "login /srv/work ", "model opus")
	requireLines(t, stepStdout(t, result.Stdout(), 1), "login /srv/home ", "model haiku")
	requireLines(t, stepStdout(t, result.Stdout(), 2), "login /srv/home ")
	require.Contains(t, result.Stdout()+result.Stderr(), "claude-none has no login of its own: set config_dir or connection in its entry of harnesses")
	require.NotContains(t, result.Stdout()+result.Stderr(), "login of the host")
}
