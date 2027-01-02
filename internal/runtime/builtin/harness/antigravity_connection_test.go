// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

package harness

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/dagucloud/dagu/v3/internal/runtime"
)

// antigravity takes its config directory only as an option, so an attempt of
// harness.run on a model connection names that of the attempt, whose files hold
// the model of the connection and the MCP servers of the step (Spec 093
// "Adapters", Spec 067 "MCP servers").
func TestAntigravityConnection(t *testing.T) {
	t.Parallel()
	step := gatewayHarnessStep(map[string]any{"provider": "antigravity", "connection": "anthropic-main", "effort": "high"})
	run, err := setUpStep(t, "antigravity", step, nil, runtime.WithMCPGateway(&fakeMCPGateway{tools: []string{"search"}}))
	require.NoError(t, err)
	env, done := run.start(t, run.ctx)

	args := argsOf(t, run)
	require.Len(t, args, 9)
	folder := strings.TrimPrefix(args[4], "--gemini_dir=")
	assert.Equal(t, []string{"--settings", `{"permissions":{"allow":["mcp(dagu-gateway/*)"],"deny":[]}}`, "--output-format", "stream-json",
		"--gemini_dir=" + folder, "--effort", "high", "--model", "dagu"}, args)
	assert.Equal(t, "Review.", run.file(t, "stdin"))
	settings, err := os.ReadFile(filepath.Join(folder, "antigravity-cli", "settings.json")) //nolint:gosec // the test's own folder
	require.NoError(t, err)
	assert.Contains(t, string(settings), `"gemini-api://claude-sonnet-4-6"`)
	assert.Contains(t, env["GOOGLE_GEMINI_BASE_URL"], "http://127.0.0.1:")
	assert.NotContains(t, env["GEMINI_API_KEY"], environmentKey)

	var config struct {
		Servers map[string]struct {
			URL     string            `json:"serverUrl"`
			Headers map[string]string `json:"headers"`
		} `json:"mcpServers"`
	}
	data, err := os.ReadFile(filepath.Join(folder, "config", "mcp_config.json")) //nolint:gosec // the test's own folder
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(data, &config))
	server := config.Servers["dagu-gateway"]
	_, session := connectGateway(t, server.URL, strings.TrimPrefix(server.Headers["Authorization"], "Bearer "))
	require.NoError(t, session.Close())
	run.exit(t, "0")
	require.NoError(t, <-done)
	assert.NoDirExists(t, folder)
}

// antigravity reads a model ID with an address as another server, so the
// attempt fails before the CLI starts.
func TestAntigravityModelID(t *testing.T) {
	t.Parallel()
	for _, model := range []string{"other.example/models/foo", "models/foo", "foo:bar", "foo bar", strings.Repeat("m", 201)} {
		run, err := setUpCLI(t, "antigravity", map[string]any{"provider": "antigravity", "connection": "anthropic-main", "model": model}, nil)
		require.NoError(t, err)
		run.exit(t, "0") // Ends a CLI that starts anyway.
		require.ErrorContains(t, run.exec.Run(run.ctx), "antigravity cannot use the model", model)
		assert.NoFileExists(t, filepath.Join(run.out, "args"), model)
	}
}

// harness.run fails when the events of antigravity end without a result, and a
// CLI that failed keeps its exit code.
func TestAntigravityCutStream(t *testing.T) {
	t.Parallel()
	for code, want := range map[string]string{"0": "the CLI did not end with a result", "3": "exit status 3"} {
		run, err := setUpCLI(t, "antigravity", map[string]any{"provider": "antigravity", "connection": "anthropic-main"}, nil)
		require.NoError(t, err)
		_, done := run.start(t, run.ctx)
		run.finish(t, `{"event":"init","init":{"cwd":"/work"}}`, code)
		require.ErrorContains(t, <-done, want)
		assert.Empty(t, run.stdout.String())
		assert.Equal(t, map[string]int{"0": 1, "3": 3}[code], run.exec.(interface{ ExitCode() int }).ExitCode())
	}
}
