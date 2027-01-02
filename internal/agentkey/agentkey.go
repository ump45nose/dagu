// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

// Package agentkey defines the keys that Dagu keeps for the agents of a
// namespace (Spec 067, "Agent keys"). The vendor of a CLI issues such a key
// for use without a person, and Dagu gives it to the process of that CLI
// alone.
package agentkey

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/dagucloud/dagu/v3/internal/agentcli"
	"github.com/dagucloud/dagu/v3/internal/ir"
)

// ErrNotFound reports an agent without a key.
var ErrNotFound = errors.New("agent key not found")

// maxBytes is the longest key, in bytes.
const maxBytes = 8192

// Key is the key of an agent of a namespace.
type Key struct {
	// Agent is the name of the agent, as a provider names it.
	Agent string
	// CLI is the name of the CLI whose vendor issued the key.
	CLI string
	// Value is the secret. A list leaves it out.
	Value string
	// UpdatedAt is when Value was set.
	UpdatedAt time.Time
}

// Store keeps the keys of the agents of one namespace, encrypted.
type Store interface {
	// List returns the keys without their values, sorted by agent.
	List(ctx context.Context) ([]Key, error)
	// Get returns the key of agent, or ErrNotFound.
	Get(ctx context.Context, agent string) (*Key, error)
	// Set stores key in place of the one that its agent has.
	Set(ctx context.Context, key Key) error
	// Delete removes the key of agent, or returns ErrNotFound.
	Delete(ctx context.Context, agent string) error
}

// New returns the key value of agent, one of agents, set now. It fails for an
// agent that is none of them and for a value that the CLI of the agent cannot
// use. An error never quotes the value.
func New(agents []agentcli.Provider, agent, value string) (Key, error) {
	names := make([]string, len(agents))
	for i, known := range agents {
		if known.Name == agent {
			if err := check(known.CLI, value); err != nil {
				return Key{}, err
			}
			return Key{Agent: agent, CLI: known.CLI.Name, Value: value, UpdatedAt: time.Now().UTC()}, nil
		}
		names[i] = known.Name
	}
	return Key{}, Unknown(agent, names)
}

// Unknown returns the error of agent, which is none of names, the agents that
// take a key.
func Unknown(agent string, names []string) error {
	if cli, ok := agentcli.OfAgent(agent); ok && cli.AgentKey != nil && agent != cli.Name {
		return fmt.Errorf("no agent %q is registered; add it to harnesses in the base config of the namespace, with cli: %s", agent, cli.Name)
	}
	return fmt.Errorf("agent %q takes no key; the agents that take one are %s", agent, strings.Join(names, ", "))
}

// Agents returns the agents of a namespace whose key Dagu can keep, sorted by
// name: the built-in CLIs, and the entries of defs, the harnesses of its base
// config.
func Agents(defs ir.HarnessDefinitions) []agentcli.Provider {
	names := slices.AppendSeq(agentcli.Names(), maps.Keys(defs))
	slices.Sort(names)
	var agents []agentcli.Provider
	for _, name := range slices.Compact(names) {
		if agent := agentcli.Resolve(name, defs); agent.CLI != nil && agent.CLI.AgentKey != nil {
			agents = append(agents, agent)
		}
	}
	return agents
}

func check(cli *agentcli.CLI, value string) error {
	switch {
	case value == "":
		return errors.New("the key is empty")
	case len(value) > maxBytes:
		return fmt.Errorf("the key has %d bytes, above the limit of %d", len(value), maxBytes)
	case strings.ContainsFunc(value, func(r rune) bool { return r <= ' ' || r > '~' }):
		return errors.New("the key has a space or another character that no key has; paste the key alone")
	case cli.AgentKey.Check != nil:
		return cli.AgentKey.Check(value)
	}
	return nil
}

// Value returns the key that store keeps for agent, which runs cli, or ""
// when it keeps none. It fails for a key that was set while the name ran
// another CLI, whose vendor alone may get it.
func Value(ctx context.Context, store Store, agent, cli string) (string, error) {
	key, err := store.Get(ctx, agent)
	switch {
	case errors.Is(err, ErrNotFound):
		return "", nil
	case err != nil:
		return "", err
	case key.CLI != cli:
		return "", fmt.Errorf("the key was set while %s ran %s, and it now runs %s; set its key again with \"dagu agent set-key %s\"", agent, key.CLI, cli, agent)
	}
	return key.Value, nil
}
