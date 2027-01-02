// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

package agentcli

import (
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
)

// A CLI on Windows reads the name of a variable in any letter case, so the
// host gives it no login by another spelling.
func TestStepLogin(t *testing.T) {
	t.Parallel()
	want := []string{"PATH=/bin", "ANTHROPIC_API_KEY=own"}
	if runtime.GOOS != "windows" {
		want = []string{"PATH=/bin", "Anthropic_Api_Key=host", "ANTHROPIC_API_KEY=own"}
	}

	assert.Equal(t, want, StepLogin(
		[]string{"PATH=/bin", "ANTHROPIC_API_KEY=host", "Anthropic_Api_Key=host", "ANTHROPIC_API_KEY=own"},
		[]string{"ANTHROPIC_API_KEY"}, []string{"ANTHROPIC_API_KEY=own"}))
}

// Each variable of the CLI is a login, unless it is empty.
func TestGivesLogin(t *testing.T) {
	t.Parallel()
	vars := Provider{Name: "tool-work", CLI: &toolCLI}.HostVars()
	for entry, want := range map[string]bool{
		"TOOL_KEY=own": true, "TOOL_PROVIDER=https://other.example": true, "TOOL_KEY=": false, "GH_TOKEN=own": false,
		"tool_key=own": runtime.GOOS == "windows",
	} {
		assert.Equal(t, want, GivesLogin([]string{entry}, vars), entry)
	}
}
