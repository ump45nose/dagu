// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

package cmd

import (
	"context"
	"errors"
	"fmt"
	"text/tabwriter"

	"github.com/spf13/cobra"

	api "github.com/dagucloud/dagu/v3/api/v1"
	"github.com/dagucloud/dagu/v3/internal/agentkey"
)

// agentCommandName names the command group.
const agentCommandName = "agent"

var (
	agentKeyStdinFlag = commandLineFlag{
		name:   "key-stdin",
		usage:  "Read the key from the first line of stdin",
		isBool: true,
	}
	agentKeyInput = secretInput{prompt: "Key", name: "key", stdinFlag: agentKeyStdinFlag}
)

// Agent returns the command group for agents and their keys (Spec 067, "Agent
// keys").
func Agent() *cobra.Command {
	cmd := newCommandGroup(&cobra.Command{
		Use:     agentCommandName,
		Aliases: []string{"agents"},
		Args:    cobra.NoArgs,
		Short:   "List agents, and set or remove their keys",
		Long: `Work with the keys of agents. An agent is a name for an agent CLI, such as
copilot, and one login. Its key is the one that the vendor of the CLI issues
for use without a person. Dagu keeps it encrypted in a namespace and gives it
to the process of the CLI in each step of the namespace that runs the agent,
on the host, in a sandbox, and on a worker.

Every subcommand calls the server's REST API. With a remote context it
acts on that server; with the local context it calls the server that this
host's configuration describes, which must be running. No command prints a
key.`,
	})
	cmd.AddCommand(agentListCommand(), agentSetKeyCommand(), agentRemoveKeyCommand())
	return cmd
}

func agentListCommand() *cobra.Command {
	return agentCommand(&cobra.Command{
		Use:   "list",
		Short: "List the agents that take a key, and which of them have one",
		Args:  cobra.NoArgs,
	}, nil, func(ctx *Context, c *connectionCLI, _ []string) error {
		return c.listAgents(ctx)
	})
}

func agentSetKeyCommand() *cobra.Command {
	return agentCommand(&cobra.Command{
		Use:   "set-key <name>",
		Short: "Set or replace the key of an agent",
		Long: `Set the key of an agent, in place of the one that it has. The key is read
from the first line of stdin with --key-stdin, or asked for without echo on a
terminal. No flag takes the key as a value.

The agent is a CLI that takes a key, or an entry of harnesses for one, such as
copilot-work, in the base config of the namespace.

A step uses the key when it has no connection and sets no credential of the
CLI itself. The agent can read the key, so give a step that works on untrusted
text a model connection instead.`,
		Example: `  dagu agent set-key copilot
  dagu agent set-key droid --key-stdin < key.txt`,
		Args: cobra.ExactArgs(1),
	}, []commandLineFlag{agentKeyStdinFlag}, func(ctx *Context, c *connectionCLI, args []string) error {
		fromStdin, err := ctx.Command.Flags().GetBool(agentKeyStdinFlag.name)
		if err != nil {
			return err
		}
		return c.setAgentKey(ctx, args[0], fromStdin)
	})
}

func agentRemoveKeyCommand() *cobra.Command {
	return agentCommand(&cobra.Command{
		Use:   "remove-key <name>",
		Short: "Remove the key of an agent",
		Long: `Remove the key of an agent from the server. The steps of the agent then run
on the next login that they have, or fail without one. The key stays valid at
its vendor until you revoke it there.`,
		Args: cobra.ExactArgs(1),
	}, []commandLineFlag{connectionYesFlag}, func(ctx *Context, c *connectionCLI, args []string) error {
		yes, err := ctx.Command.Flags().GetBool(connectionYesFlag.name)
		if err != nil {
			return err
		}
		return c.removeAgentKey(ctx, args[0], yes)
	})
}

// agentCommand builds an agent subcommand. It works with the connectionCLI of
// the command, since a key belongs to a namespace as a connection does.
func agentCommand(cmd *cobra.Command, flags []commandLineFlag, run func(ctx *Context, c *connectionCLI, args []string) error) *cobra.Command {
	return NewCommand(cmd, flags, func(ctx *Context, args []string) error {
		c, err := newConnectionCLI(ctx)
		if err != nil {
			return err
		}
		return c.explain(c.whenUnserved(run(ctx, c, args), "agent keys"))
	})
}

func (c *connectionCLI) listAgents(ctx context.Context) error {
	agents, err := c.client.agents(ctx)
	if err != nil {
		return err
	}
	w := tabwriter.NewWriter(c.term.out, 0, 2, 2, ' ', 0)
	_, _ = fmt.Fprintln(w, "NAME\tCLI\tVARIABLE\tKEY")
	for _, agent := range agents {
		key := "none"
		if agent.KeySetAt != nil {
			key = "set at " + formatConnectionTime(agent.KeySetAt)
		}
		_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", agent.Name, agent.Cli, agent.KeyVariable, key)
	}
	return w.Flush()
}

// setAgentKey stores the key that it reads for the agent named name. The
// agents are read first, so that no key is asked for an agent that takes none.
func (c *connectionCLI) setAgentKey(ctx context.Context, name string, fromStdin bool) error {
	agent, err := c.findAgent(ctx, name)
	if err != nil {
		return err
	}
	key, err := c.readSecretInput(ctx, agentKeyInput, fromStdin)
	if err != nil {
		return err
	}
	if err := c.client.setAgentKey(ctx, agent.Name, key); err != nil {
		return err
	}
	c.term.printf("Set the key of agent %s in %s. Its CLI gets the key in %s.\n", agent.Name, c.ownerLabel(), agent.KeyVariable)
	return nil
}

func (c *connectionCLI) findAgent(ctx context.Context, name string) (*api.Agent, error) {
	agents, err := c.client.agents(ctx)
	if err != nil {
		return nil, err
	}
	names := make([]string, len(agents))
	for i, agent := range agents {
		if agent.Name == name {
			return &agent, nil
		}
		names[i] = agent.Name
	}
	return nil, agentkey.Unknown(name, names)
}

// removeAgentKey removes the key of the agent named name, and asks first
// unless yes.
func (c *connectionCLI) removeAgentKey(ctx context.Context, name string, yes bool) error {
	c.term.printf("Removing the key of agent %s deletes it from this server. The key stays valid at its vendor until you revoke it there.\n", name)
	if !yes {
		if !c.term.interactive {
			return errors.New("pass --yes to remove a key without a terminal")
		}
		ok, err := c.term.confirm(ctx, fmt.Sprintf("Remove the key of agent %s?", name), false)
		if err != nil {
			return err
		}
		if !ok {
			return errors.New("nothing removed")
		}
	}
	if err := c.client.deleteAgentKey(ctx, name); err != nil {
		return err
	}
	c.term.printf("The key of agent %s was removed from %s.\n", name, c.ownerLabel())
	return nil
}
