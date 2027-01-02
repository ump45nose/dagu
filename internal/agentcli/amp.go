// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

package agentcli

import "github.com/dagucloud/dagu/v3/internal/ir"

// The provider amp runs Amp.
func init() {
	define(CLI{
		Name:       "amp",
		KeyEnv:     "AMP_API_KEY",
		Harness:    Invocation{Binary: "amp", Prompt: Prompt{Mode: ir.HarnessPromptModeFlag, Flag: "-x"}},
		SkillAgent: &SkillAgent{ID: "amp"},
		// https://ampcode.com/docs/cli: the variable takes precedence over
		// saved accounts.
		AgentKey: &AgentKey{},
	})
}
