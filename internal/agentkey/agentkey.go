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
	"strings"
	"time"

	"github.com/dagucloud/dagu/v3/internal/agentcli"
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

// New returns the key value of agent, set now. It fails for an agent that
// takes no key and for a value that the CLI of the agent cannot use. An error
// never quotes the value.
func New(agent, value string) (Key, error) {
	cli, err := cliOf(agent)
	if err != nil {
		return Key{}, err
	}
	if err := check(cli, value); err != nil {
		return Key{}, err
	}
	return Key{Agent: agent, CLI: cli.Name, Value: value, UpdatedAt: time.Now().UTC()}, nil
}

// cliOf returns the CLI of agent, which takes a key.
func cliOf(agent string) (*agentcli.CLI, error) {
	agents := Agents()
	names := make([]string, len(agents))
	for i, known := range agents {
		if known.Name == agent {
			return known.CLI, nil
		}
		names[i] = known.Name
	}
	return nil, fmt.Errorf("agent %q takes no key; the agents that take one are %s", agent, strings.Join(names, ", "))
}

// Agents returns the agents whose key Dagu can keep, sorted by name.
func Agents() []agentcli.Provider {
	var agents []agentcli.Provider
	for _, cli := range agentcli.All() {
		if cli.AgentKey != nil {
			agents = append(agents, agentcli.Provider{Name: cli.Name, CLI: cli})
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
