// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

package agenttools

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"github.com/dagucloud/dagu/v3/internal/cmn/logger"
	"github.com/dagucloud/dagu/v3/internal/cmn/logger/tag"
	"github.com/dagucloud/dagu/v3/internal/connection"
	"github.com/dagucloud/dagu/v3/internal/ir"
	"github.com/dagucloud/dagu/v3/internal/runctx"
	"github.com/dagucloud/dagu/v3/internal/runtime"
)

// ErrNoMCPGateway refuses mcp_servers in a run without the MCP gateway, such
// as a workflow test case.
var ErrNoMCPGateway = errors.New("gateway_unavailable: this run has no MCP gateway")

// ToolForm is how the model or the CLI of a step takes a tool of a
// loopback MCP server: OfferedName returns the name under which the server
// offers a tool, or is nil when it offers each under its own name, Prefix
// starts the name that the server offers, which has at most Max characters
// then, and AddedInputs are the inputs that the CLI adds to each tool for its
// own use.
type ToolForm struct {
	Prefix      string
	Max         int
	OfferedName func(name string) string
	AddedInputs []string
}

// Offered returns the name under which the server offers the tool name.
func (f ToolForm) Offered(name string) string {
	if f.OfferedName == nil {
		return name
	}
	return f.OfferedName(name)
}

// ownNames are the own names of the tools of a loopback MCP server.
type ownNames struct {
	// prefix is the Prefix of the ToolForm of the CLI.
	prefix string
	// tools maps the name under which the server offers a tool to the tool's
	// own name.
	tools map[string]string
}

// of returns the own name of the tool that the CLI calls offered, and offered
// itself with false when the server offers no such tool.
func (n ownNames) of(offered string) (string, bool) {
	if own, ok := n.tools[offered]; ok {
		return own, true
	}
	return offered, false
}

// reported is of for name, a name in the output of the CLI, which can start
// with the prefix.
func (n ownNames) reported(name string) (string, bool) {
	if own, ok := n.of(strings.TrimPrefix(name, n.prefix)); ok {
		return own, true
	}
	return name, false
}

// AddedInput returns the input of AddedInputs that schema, the input schema
// of a tool, declares as a property or lists as required, or "" for none.
// The CLI would take such an input as its own, and the loopback MCP servers
// drop it from each call.
func (f ToolForm) AddedInput(schema map[string]any) string {
	properties, _ := schema["properties"].(map[string]any)
	for _, input := range f.AddedInputs {
		if _, ok := properties[input]; ok || requires(schema["required"], input) {
			return input
		}
	}
	return ""
}

// requires reports whether required, the required list of an input schema,
// names input.
func requires(required any, input string) bool {
	switch names := required.(type) {
	case []string:
		return slices.Contains(names, input)
	case []any:
		return slices.Contains(names, any(input))
	}
	return false
}

// StartMCP makes the start checks of servers, the mcp_servers of the step
// named step, and returns the gateway's policy of the attempt, whose calls
// write their lines to stepLog. sources maps each other tool name of the
// step, as form offers it, to the source of the tool, and form is how the
// model or the CLI takes a tool of the gateway. cli marks a step whose CLI
// reaches the gateway, whose inline entries may use no secret. The caller
// closes the session when the attempt ends.
func StartMCP(ctx context.Context, step string, servers []ir.MCPServer, sources map[string]string, form ToolForm, cli bool, stepLog io.Writer) (*MCPSession, error) {
	rCtx := runtime.GetDAGContext(ctx)
	if rCtx.MCPGateway == nil {
		return nil, ErrNoMCPGateway
	}
	// Only an entry that names a connection needs the run's gateway, which
	// on a worker is the coordinator's: the step serves an inline entry in
	// its own process.
	if slices.ContainsFunc(servers, func(s ir.MCPServer) bool { return !s.Inline() }) {
		if err := rCtx.MCPGateway.Admit(ctx); err != nil {
			return nil, err
		}
		// A run gets its connections when it declares one.
		if rCtx.Connections == nil {
			return nil, ErrNoMCPGateway
		}
	}
	attempt := newInlineAttempt(rCtx.MCPGateway.Attempt(step), cli)
	pinned, err := PinMCPServers(ctx, attempt, servers, sources, form)
	if err != nil {
		attempt.End()
		return nil, err
	}
	return NewMCPSession(ctx, attempt, pinned, stepLog), nil
}

// PinMCPServers makes the start checks of servers (Spec 095 "Tools", "Tool
// Names"): each connection is connected and its catalog readable, the url
// and the headers of each inline entry resolve and its server lists its
// tools, each name in tools and unattended is in the catalog, each name in
// unattended is offered, and each offered tool has a name that no other tool
// of the step has and that form accepts. sources maps each other tool name
// of the step, as form offers it, to its source. It returns each server with
// the catalog that attempt read and the tools offered.
func PinMCPServers(ctx context.Context, attempt runctx.MCPAttempt, servers []ir.MCPServer, sources map[string]string, form ToolForm) ([]MCPServer, error) {
	// taken maps each name of the step's tools to the tool that gives it,
	// for an error that names both.
	taken := make(map[string]string, len(sources))
	maps.Copy(taken, sources)
	record := runtime.MCPRecordFrom(ctx)
	attended, _ := attempt.(runctx.MCPAttendedTools)
	var pins []MCPServer
	for _, server := range servers {
		conn, err := mcpServerConnection(ctx, attempt, server)
		if err != nil {
			return nil, err
		}
		// what names the server in an error.
		what := fmt.Sprintf("connection %q", conn.Name)
		if server.Inline() {
			what = fmt.Sprintf("inline entry %q", conn.Name)
		}
		catalog, err := attempt.Tools(ctx, conn)
		if err != nil {
			record.Started(conn.Name, "", err)
			return nil, fmt.Errorf("mcp_servers: %w", err)
		}
		// A connection changed since the listing fails its calls, so its
		// account is left out rather than failing the start.
		account, err := attempt.Account(ctx, conn, catalog.Generation)
		if err != nil {
			logger.Debug(ctx, "Failed to read the account of an MCP connection", tag.Name(conn.Name), tag.Error(err))
		}
		record.Started(conn.Name, account, nil)
		listed := func(name string) bool {
			return slices.ContainsFunc(catalog.Tools, func(t connection.Tool) bool { return t.Name == name })
		}
		for _, name := range slices.Concat(server.Tools, server.Unattended) {
			if !listed(name) {
				return nil, fmt.Errorf("mcp_servers: %s lists no tool %q", what, name)
			}
		}
		for _, name := range server.Unattended {
			if server.Tools != nil && !slices.Contains(server.Tools, name) {
				return nil, fmt.Errorf("mcp_servers: %s: unattended names %q, which tools does not offer", what, name)
			}
		}
		pinned := MCPServer{Connection: conn, Catalog: catalog}
		for _, tool := range catalog.Tools {
			if server.Tools != nil && !slices.Contains(server.Tools, tool.Name) {
				continue
			}
			name := server.ToolName(tool.Name)
			source := fmt.Sprintf("the tool %q of mcp:%s", tool.Name, conn.Name)
			offered := form.Offered(name)
			if written := form.Prefix + offered; len(written) > form.Max {
				return nil, fmt.Errorf("mcp_servers: %s gets the name %q, of %d characters, above the limit of %d",
					source, written, len(written), form.Max)
			}
			if input := form.AddedInput(inputSchema(tool.InputSchema)); input != "" {
				return nil, fmt.Errorf("mcp_servers: %s declares the input %q, which the CLI adds to each tool for its own use",
					source, input)
			}
			if other, ok := taken[offered]; ok {
				return nil, fmt.Errorf("mcp_servers: the tool name %q comes from both %s and %s", offered, other, source)
			}
			taken[offered] = source
			pinned.Tools = append(pinned.Tools, MCPTool{
				Name:       name,
				Tool:       tool,
				Unattended: slices.Contains(server.Unattended, tool.Name) && (attended == nil || !attended.Attended(conn, tool.Name)),
			})
		}
		pins = append(pins, pinned)
	}
	return pins, nil
}

// mcpServerConnection returns the connection of server in the run's
// namespace, or, for an inline entry, the one that stands for it in attempt,
// which StartMCP gives.
func mcpServerConnection(ctx context.Context, attempt runctx.MCPAttempt, server ir.MCPServer) (*connection.Connection, error) {
	if !server.Inline() {
		return runtime.GetDAGContext(ctx).Connections.Connection(ctx, server.Connection)
	}
	inline, ok := attempt.(*inlineAttempt)
	if !ok {
		return nil, fmt.Errorf("mcp_servers: inline entry %q: %w", server.Name, ErrNoMCPGateway)
	}
	return inline.open(ctx, server)
}
