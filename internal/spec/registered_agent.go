// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

package spec

import (
	"fmt"
	"slices"
	"strings"

	"github.com/dagucloud/dagu/v3/internal/agentcli"
	"github.com/dagucloud/dagu/v3/internal/cmn/value"
	"github.com/dagucloud/dagu/v3/internal/ir"
)

// registeredCLIKey is the key that makes an entry of harnesses a registered
// agent.
const registeredCLIKey = "cli"

// registeredAgentKeys are the keys of a registered agent.
var registeredAgentKeys = []string{registeredCLIKey, ir.HarnessConnectionKey, "config_dir", "model", "effort"}

// parseRegisteredAgent reads raw, the entry name of harnesses with cli, as a
// registered agent (Spec 067 "Registered agents").
func parseRegisteredAgent(name string, raw map[string]any) (*ir.HarnessDefinition, error) {
	invalid := func(key string, err error) error {
		return ir.NewValidationError(fmt.Sprintf("harnesses.%s.%s", name, key), nil, err)
	}
	values := make(map[string]string, len(raw))
	for _, key := range sortedKeys(raw) {
		if !slices.Contains(registeredAgentKeys, key) {
			return nil, invalid(key, fmt.Errorf("an entry with cli takes only %s; Dagu knows how to run the CLI",
				strings.Join(registeredAgentKeys, ", ")))
		}
		text, _ := raw[key].(string)
		if text = strings.TrimSpace(text); text == "" {
			return nil, invalid(key, fmt.Errorf("%s must be a non-empty string", key))
		}
		if value.HasAnyReference(text) {
			return nil, invalid(key, fmt.Errorf("%s must be a literal value, not a reference", key))
		}
		values[key] = text
	}
	agent := &ir.RegisteredAgent{
		CLI: values[registeredCLIKey], Connection: values[ir.HarnessConnectionKey], ConfigDir: values["config_dir"],
		Model: values["model"], Effort: values["effort"],
	}

	cli, ok := agentcli.Lookup(agent.CLI)
	if !ok {
		return nil, invalid(registeredCLIKey, suggest(
			fmt.Errorf("%q is no built-in CLI; these are %s", agent.CLI, strings.Join(agentcli.Names(), ", ")), agent.CLI, agentcli.Names()))
	}
	if named, ok := agentcli.OfAgent(name); !ok || named != cli {
		return nil, ir.NewValidationError("harnesses."+name, nil, fmt.Errorf(
			"an entry with cli: %[1]s has the name %[1]s, or one that starts with %[1]s-, such as %[1]s-work, of up to 63 lowercase letters, digits, and hyphens", cli.Name))
	}
	if name != cli.Name && !cli.TakesLogin() {
		return nil, invalid(registeredCLIKey, fmt.Errorf(
			"Dagu cannot keep a second login of %[1]s apart from the one that it has; use provider: %[1]s", cli.Name))
	}
	if agent.Connection != "" {
		if cli.Model == nil {
			return nil, invalid(ir.HarnessConnectionKey, adapterMissing(cli.Name))
		}
		if err := validateLiteralName(agent.Connection); err != nil {
			return nil, invalid(ir.HarnessConnectionKey, err)
		}
	}
	if agent.ConfigDir != "" && cli.ConfigDirEnv() == "" {
		return nil, invalid("config_dir", fmt.Errorf("%s keeps no login in a folder that Dagu can choose; config_dir is for claude and codex", cli.Name))
	}
	if agent.Effort != "" {
		if err := cli.EffortError(agent.Effort, ""); err != nil {
			return nil, invalid("effort", err)
		}
	}
	return &ir.HarnessDefinition{Agent: agent}, nil
}
