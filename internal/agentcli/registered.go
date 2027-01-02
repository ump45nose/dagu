// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

package agentcli

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/dagucloud/dagu/v3/internal/connection"
	"github.com/dagucloud/dagu/v3/internal/ir"
)

// OfAgent returns the built-in CLI of the agent name: the CLI of that name,
// or the one whose name and a hyphen start it, as in codex-work. A registered
// agent has no other name, so its name tells its CLI without its entry, and
// is a safe name of a folder.
func OfAgent(name string) (*CLI, bool) {
	prefix, _, _ := strings.Cut(name, "-")
	cli, ok := registry[prefix]
	return cli, ok && connection.ValidateName(name) == nil
}

// SignInOf returns the CLI of the agent name when a person can sign it in for
// the steps of a namespace (Spec 117, "Agents").
func SignInOf(name string) (*CLI, bool) {
	cli, ok := OfAgent(name)
	return cli, ok && cli.Sandbox != nil && cli.Sandbox.SignIn != nil && (name == cli.Name || cli.TakesLogin())
}

// ConfigDirEnv returns the variable that names the folder of the settings and
// the sign-in of the CLI, as config_dir of a registered agent does, or "" for
// a CLI that takes no config_dir.
func (c *CLI) ConfigDirEnv() string {
	if c.Agent == nil || c.Agent.SignIn == nil || len(c.Agent.SignIn.folderEnv) == 0 {
		return ""
	}
	// Those before the last name the folder of the sign-in alone.
	return c.Agent.SignIn.folderEnv[len(c.Agent.SignIn.folderEnv)-1]
}

// TakesLogin reports whether Dagu can give the CLI another login than the one
// that it keeps, and so an agent of the CLI another name: a model connection,
// config_dir, or a key that the CLI takes before its own login. It gives none to
// a CLI that signs in for a namespace and has no variable for its folder, since
// every sign-in of that CLI in a sandbox would have the same place.
func (c *CLI) TakesLogin() bool {
	if c.Sandbox != nil && c.Sandbox.SignIn != nil && c.ConfigDirEnv() == "" {
		return false
	}
	return c.Model != nil || c.ConfigDirEnv() != "" || c.KeyEnv != "" && !c.KeyAfterLogin
}

// Named reports whether the provider is a registered agent with a name other
// than that of its CLI, which never runs on the login that the CLI keeps.
func (p Provider) Named() bool {
	return p.Registered != nil && p.Name != p.Registered.CLI
}

// HostVars returns the variables by which a step gives the CLI of the provider
// a login of its own on the host: its key, another credential, or the folder
// of its sign-in.
func (p Provider) HostVars() []string {
	vars := p.credentialVars()
	if p.CLI != nil && p.CLI.Agent != nil && p.CLI.Agent.SignIn != nil {
		vars = append(vars, p.CLI.Agent.SignIn.FolderVars()...)
	}
	return vars
}

// SandboxVars is HostVars for a CLI in a sandbox. A command of a step that
// sets one gets no sign-in that Dagu keeps.
func (p Provider) SandboxVars() []string {
	vars := p.credentialVars()
	if p.CLI == nil || p.CLI.Sandbox == nil || p.CLI.Sandbox.SignIn == nil {
		return vars
	}
	for _, name := range p.CLI.Sandbox.SignIn.FolderVars() {
		// A login in HOME belongs to the CLI, and to no other name.
		if name != "HOME" || !p.Named() {
			vars = append(vars, name)
		}
	}
	return vars
}

// credentialVars returns the variables of the key and the other credentials of
// the CLI of the provider. Those that the login of the CLI replaces are no
// login of a Named provider.
func (p Provider) credentialVars() []string {
	if p.CLI == nil || p.CLI.KeyAfterLogin && p.Named() {
		return nil
	}
	return p.CLI.credentialVars()
}

// credentialVars returns KeyEnv, unless it is "", and CredentialEnv.
func (c *CLI) credentialVars() []string {
	vars := slices.Clone(c.CredentialEnv)
	if c.KeyEnv == "" {
		return vars
	}
	return slices.Insert(vars, 0, c.KeyEnv)
}

// LoginVars returns every variable that has a part in a credential of the CLI,
// also those that give it none in place of its own login.
func (c *CLI) LoginVars() []string {
	return append(c.credentialVars(), c.CredentialPartEnv...)
}

// GivesLogin reports whether env gives a CLI a login in one of vars.
func GivesLogin(env, vars []string) bool {
	return slices.ContainsFunc(env, func(entry string) bool {
		name, value, _ := strings.Cut(entry, "=")
		return value != "" && isVariable(name, vars...)
	})
}

// StepLogin returns env without the variables of vars that do not come from
// stepEnv, the variables that the step sets, or that are empty.
func StepLogin(env, vars, stepEnv []string) []string {
	return slices.DeleteFunc(slices.Clone(env), func(entry string) bool {
		name, value, _ := strings.Cut(entry, "=")
		return isVariable(name, vars...) && (value == "" || !slices.Contains(stepEnv, entry))
	})
}

// ContainerError returns the error of an attempt of the provider in a
// container, or nil. Dagu cannot take a variable or a folder away from an
// image, so a Named provider could run there on the login of another agent.
func (p Provider) ContainerError() error {
	if !p.Named() {
		return nil
	}
	return fmt.Errorf("%s cannot run in a container, because Dagu does not control the login there; use provider: %s, which runs on the login that the container has",
		p.Name, p.Registered.CLI)
}

// Attempts returns the attempts of config, the options of a harness step, as
// ir.HarnessAttempts does. One of a registered agent has the connection, the
// model, and the effort level of the agent, unless it sets its own.
func Attempts(config map[string]any, defs ir.HarnessDefinitions) []map[string]any {
	attempts := ir.HarnessAttempts(config)
	for i, attempt := range attempts {
		name, _ := attempt["provider"].(string)
		agent := Resolve(strings.TrimSpace(name), defs).Registered
		if agent == nil {
			continue
		}
		attempts[i] = maps.Clone(attempt)
		for key, value := range map[string]string{
			ir.HarnessConnectionKey: agent.Connection, "model": agent.Model, "effort": agent.Effort,
		} {
			if _, own := attempt[key]; !own && value != "" {
				attempts[i][key] = value
			}
		}
	}
	return attempts
}
