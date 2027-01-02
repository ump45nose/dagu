// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

package harness

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/dagucloud/dagu/v3/internal/agentcli"
	"github.com/dagucloud/dagu/v3/internal/ir"
	"github.com/dagucloud/dagu/v3/internal/runctx"
	"github.com/dagucloud/dagu/v3/internal/runtime"
	"github.com/dagucloud/dagu/v3/internal/runtime/builtin/internal/agenttools"
	"github.com/dagucloud/dagu/v3/internal/runtime/executor"
)

// Spec 095, "Loopback Listener": what an attempt of an agent.run or a
// harness.run step with mcp_servers builds around its CLI for the MCP gateway
// of the step, and an attempt of a harness.run step with ask_user for the
// tool bridge that serves ask_user (RFC 040).

// reasonGatewayUnavailable is the reason of an attempt whose CLI did not
// reach the MCP gateway, or whose gateway cannot start.
const reasonGatewayUnavailable = "gateway_unavailable"

// startGateway starts the MCP gateway of the attempt for the step's
// mcp_servers, whose secret the step's logs mask, and returns its listener
// with the func that ends both. registry is the catalog of the tool bridge,
// or nil, whose names no tool of the gateway may take, calls records each
// call that the listener admits, and stepLog takes a line for each call. It
// returns no listener when the attempt reaches no MCP server: for a step
// with no mcp_servers, and for a correction of a typed reply. A stop of the
// step ends the start as the end of ctx does, with the reason interrupted.
func (a *agentHarness) startGateway(ctx context.Context, registry *agenttools.ToolRegistry, calls *agenttools.CallLog, stepLog io.Writer) (*agenttools.MCPListener, func(), error) {
	servers := a.mcpServers()
	if servers == nil {
		return nil, func() {}, nil
	}
	if a.driver == nil || a.driver.GatewayMissed == nil {
		return nil, nil, fmt.Errorf("agent.run: the provider %q has no MCP gateway", a.provider)
	}
	listener, closeGateway, err := a.openGateway(ctx, servers, bridgeNames(a.cli, registry), a.cli, calls, stepLog)
	switch {
	case errors.Is(err, errGatewayStopped):
		return nil, nil, executor.NewAgentError(ir.AgentKindError, 1, reasonInterrupted, err)
	case errors.Is(err, agenttools.ErrNoMCPGateway), errors.Is(err, errGatewayListener), gatewayRefused(err):
		return nil, nil, executor.NewAgentError(ir.AgentKindError, 1, reasonGatewayUnavailable, err)
	}
	return listener, closeGateway, err
}

// bridgeNames maps the name under which the tool bridge offers each tool of
// registry, which may be nil, to cli to the source of the tool, or to ask_user
// itself, which has none. No tool of the gateway may take such a name.
func bridgeNames(cli *agentcli.CLI, registry *agenttools.ToolRegistry) map[string]string {
	sources := make(map[string]string)
	form := toolForm(cli, agentcli.BridgeServer)
	for _, tool := range registry.ToolDefinitions() {
		sources[form.Offered(tool.Name)] = cmp.Or(tool.Source, tool.Name)
	}
	return sources
}

// gatewayRefused reports whether err is the refusal of a gateway that the run
// cannot use, such as one under a coordinator that does not serve it.
func gatewayRefused(err error) bool {
	var callErr *runctx.MCPCallError
	return errors.As(err, &callErr) && callErr.Outcome == runctx.MCPGatewayUnavailable
}

var (
	// errGatewayStopped is the error of a gateway whose start a stop of the
	// step ended.
	errGatewayStopped = errors.New("the step was stopped while its MCP gateway started")
	// errGatewayListener is the error of a gateway whose listener cannot
	// start.
	errGatewayListener = errors.New(reasonGatewayUnavailable)
)

// openGateway makes the start checks of servers and starts the listener of
// the gateway of the attempt, whose secret the step's logs mask. It returns
// the listener with the func that ends both. sources maps each other tool
// name of the step, as cli gets it, to its source, cli is the CLI of the
// attempt, calls records each call that the listener admits, or is nil, and
// stepLog takes a line for each call.
// The gateway keeps the hold of a 429 of each connection from the gateway
// of the step's previous attempt. A stop of the step ends the start with
// errGatewayStopped; the attempt then stops waiting for a catalog, whose
// shared read goes on.
func (e *harnessExecutor) openGateway(ctx context.Context, servers []ir.MCPServer, sources map[string]string, cli *agentcli.CLI, calls *agenttools.CallLog, stepLog io.Writer) (*agenttools.MCPListener, func(), error) {
	e.mu.Lock()
	if e.stopRequested {
		e.mu.Unlock()
		return nil, nil, fmt.Errorf("%w: %w", errGatewayStopped, context.Canceled)
	}
	startCtx, cancel := context.WithCancel(ctx)
	e.gatewayCancel = cancel
	e.mu.Unlock()
	// The node records the last attempt, and the session of the attempt
	// keeps only the holds of the earlier ones.
	runtime.MCPRecordFrom(ctx).Restart()
	form := toolForm(cli, agentcli.GatewayServer)
	session, err := agenttools.StartMCP(startCtx, e.step.Name, servers, sources, form, true, stepLog)
	stopped := err != nil && ctx.Err() == nil && startCtx.Err() != nil
	cancel()
	e.mu.Lock()
	e.gatewayCancel = nil
	e.mu.Unlock()
	if stopped {
		return nil, nil, fmt.Errorf("%w: %w", errGatewayStopped, err)
	}
	if err != nil {
		return nil, nil, err
	}
	if e.mcpSession != nil {
		session.KeepHolds(e.mcpSession)
	}
	e.mcpSession = session
	listener, err := agenttools.StartMCPListener(ctx, session, agenttools.ToolResultMaxBytes(ctx, nil), calls, form)
	if err != nil {
		session.Close(ctx)
		return nil, nil, fmt.Errorf("%w: %w", errGatewayListener, err)
	}
	if e.maskSecrets != nil {
		e.maskSecrets(listener.Secret())
	}
	return listener, func() {
		_ = listener.Close()
		session.Close(ctx)
	}, nil
}

// toolForm returns how cli takes a tool of the loopback MCP server named
// server.
func toolForm(cli *agentcli.CLI, server string) agenttools.ToolForm {
	return agenttools.ToolForm{
		Prefix: cli.MCP.Prefix(server), Max: cli.MCP.MaxToolName, OfferedName: cli.MCP.OfferedName, AddedInputs: cli.MCP.AddedInputs,
	}
}

// loopbackListener is the listener of a loopback MCP server of an attempt:
// its tool bridge or its MCP gateway.
type loopbackListener interface {
	URL() string
	Port() int
	Secret() string
	ToolNames() []string
	OwnToolName(name string) (string, bool)
	Reached() bool
}

// ownToolName returns the own name of the tool of one of listeners that the
// CLI reports as name, or name itself when none offers it. No two tools of a
// step are offered under one name.
func ownToolName(name string, listeners ...loopbackListener) string {
	for _, listener := range listeners {
		if own, ok := listener.OwnToolName(name); ok {
			return own
		}
	}
	return name
}

// mcpServer returns the loopback MCP server named name that listener serves
// in a step with timeout, or 0 for none.
func mcpServer(name string, listener loopbackListener, timeout time.Duration) agentcli.Server {
	return agentcli.Server{Name: name, URL: listener.URL(), Secret: listener.Secret(), Tools: listener.ToolNames(), CallTimeout: timeout}
}

// noFallbackError ends a harness.run step at the attempt that returned it,
// with no later fallback attempt.
type noFallbackError struct{ err error }

func (e noFallbackError) Error() string { return e.err.Error() }

func (e noFallbackError) Unwrap() error { return e.err }

// checkHarnessConnections fails a harness.run step with MCP servers or a
// conversation before its first attempt when an attempt of configs runs a CLI that
// takes them only on a model connection, and has none.
func checkHarnessConnections(step ir.Step, configs []providerConfig) error {
	if step.AgentRun != nil || step.HarnessMCPServers == nil && !step.AskUser && !step.HoldsConversation() {
		return nil
	}
	for _, cfg := range configs {
		if err := cfg.provider().HarnessConnectionError(); err != nil && cfg.connection == "" {
			return fmt.Errorf("step %q: %w", step.Name, err)
		}
	}
	return nil
}

// checkMCPServers fails a harness.run step with mcp_servers or ask_user
// before its first attempt when it runs in a container, when an attempt of
// configs runs a CLI that does not reach the MCP gateway, or has an option that
// can set the CLI's MCP servers or tool permissions, by its name or by a value that
// the CLI would read as an option, when a variable of the step or of dag can
// set them, or when prompt, the resolved prompt, starts with "-" for the same
// reason (Spec 067 "MCP servers").
func checkMCPServers(step ir.Step, dag *ir.DAG, configs []providerConfig, prompt string) error {
	if step.HarnessMCPServers == nil && (!step.AskUser || step.AgentRun != nil) {
		return nil
	}
	if step.Container != nil || (dag != nil && dag.Container != nil) {
		return fmt.Errorf("step %q: %w", step.Name, ir.ErrHarnessMCPContainer)
	}
	for _, cfg := range configs {
		harness, err := cfg.provider().HarnessMCP()
		if err != nil {
			return fmt.Errorf("step %q: %w", step.Name, err)
		}
		if keys := harness.Refused.Keys(cfg.flags); len(keys) > 0 {
			return fmt.Errorf("step %q: %w", step.Name, ir.HarnessMCPOptionConflict(keys[0]))
		}
		if keys := ir.HarnessMCPSwitchValues(cfg.flags); len(keys) > 0 {
			return fmt.Errorf("step %q: %w", step.Name, ir.HarnessMCPSwitchValue(keys[0]))
		}
		args, _ := cfg.flags[ir.HarnessArgsKey].([]string)
		if options := harness.Refused.Args(args); len(options) > 0 {
			return fmt.Errorf("step %q: %w", step.Name, agentcli.MCPArgConflict(options[0]))
		}
		env := step.Env
		if dag != nil {
			env = slices.Concat(env, dag.Env)
		}
		if err := harness.EnvConflict(env); err != nil {
			return fmt.Errorf("step %q: %w", step.Name, err)
		}
	}
	// An ACP agent takes the prompt in a message, and a CLI that reads it
	// from stdin never reads it as an option.
	cliPrompt := slices.ContainsFunc(configs, func(cfg providerConfig) bool {
		return cfg.cli != nil && cfg.invocation().PromptOf(agentcli.Attempt{Options: cfg.flags, Args: cfg.args}).Mode != ir.HarnessPromptModeStdin
	})
	if cliPrompt && strings.HasPrefix(prompt, "-") {
		return fmt.Errorf("step %q: %w", step.Name, errMCPPromptSwitch)
	}
	return nil
}

// errMCPPromptSwitch refuses a prompt that the CLI would read as an option.
var errMCPPromptSwitch = errors.New(`option_conflict: the prompt starts with "-", which the CLI can read as an option that changes the MCP servers or the tool permissions, which mcp_servers and ask_user decide`)

// attemptGateway is what gives the CLI of one attempt of a harness.run step
// its loopback MCP servers: the MCP gateway of mcp_servers and the tool bridge
// of ask_user, each when the step has it.
type attemptGateway struct {
	// servers are the servers of the attempt, which the CLI must reach.
	servers []attemptServer
	// args go before every other argument of the CLI, so that no value of
	// the step and no "--" can take them or end the options before them.
	args []string
	// env holds the variables that the environment of the CLI gets.
	env       []string
	closeOnce sync.Once
}

// attemptServer is a loopback MCP server of an attempt: what names it in an
// error, its listener, and the func that ends it.
type attemptServer struct {
	what     string
	listener loopbackListener
	close    func()
}

// startAttemptGateway starts the MCP gateway and the tool bridge of an
// attempt of cfg in the harness.run step, whose gateway calls write their
// lines to stepLog, and delivers them to the CLI of cfg through files, with
// the approval of each tool that they offer. Its error ends the step with no
// fallback attempt.
func (e *harnessExecutor) startAttemptGateway(ctx context.Context, cfg providerConfig, stepLog io.Writer, files *attemptFiles) (_ *attemptGateway, err error) {
	g := &attemptGateway{}
	defer func() {
		if err != nil {
			g.close()
		}
	}()
	var servers []agentcli.Server
	secrets := append(runSecrets(ctx), e.attemptSecrets...)
	// registry holds the tools of the bridge, or is nil for a step without one.
	var registry *agenttools.ToolRegistry
	if e.questions != nil {
		if registry, err = registry.WithAskUser(ctx, nil, e.questions); err != nil {
			return nil, noFallbackError{fmt.Errorf("harness: %w", err)}
		}
	}
	if e.step.HarnessMCPServers != nil {
		listener, closeGateway, err := e.openGateway(ctx, e.step.HarnessMCPServers, bridgeNames(cfg.cli, registry), cfg.cli, nil, stepLog)
		if err != nil {
			return nil, noFallbackError{fmt.Errorf("harness: %w", err)}
		}
		g.servers = append(g.servers, attemptServer{what: "the MCP gateway", listener: listener, close: closeGateway})
		servers = append(servers, mcpServer(agentcli.GatewayServer, listener, e.step.Timeout))
		secrets = append(secrets, listener.Secret())
	}
	if registry != nil {
		bridge, err := e.openBridge(ctx, registry, nil, secrets, cfg.cli, 0)
		if err != nil {
			return nil, noFallbackError{fmt.Errorf("harness: %s: %w", reasonBridgeUnavailable, err)}
		}
		g.servers = append(g.servers, attemptServer{what: "the tool bridge", listener: bridge, close: func() { _ = bridge.Close() }})
		servers = append(servers, mcpServer(agentcli.BridgeServer, bridge, e.step.Timeout))
	}
	delivery, err := cfg.cli.MCP.Harness.Deliver(servers, files)
	if err != nil {
		return nil, noFallbackError{fmt.Errorf("harness: %s: write the MCP config: %w", reasonGatewayUnavailable, err)}
	}
	g.args, g.env = append(delivery.Args, cfg.cli.MCP.Harness.Approve(servers)...), delivery.Env
	return g, nil
}

// listeners returns the listeners of the servers of g, or none for a nil g.
func (g *attemptGateway) listeners() []loopbackListener {
	if g == nil {
		return nil
	}
	listeners := make([]loopbackListener, 0, len(g.servers))
	for _, server := range g.servers {
		listeners = append(listeners, server.listener)
	}
	return listeners
}

// close ends the servers of the attempt. It can run more than once.
func (g *attemptGateway) close() {
	g.closeOnce.Do(func() {
		for _, server := range g.servers {
			server.close()
		}
	})
}

// missed ends the servers of an attempt whose CLI exited with 0, so that no
// later request counts, and returns gateway_unavailable when a server
// accepted no request with the secret of the attempt. The CLI may have had
// effects, so the error ends the step with no fallback attempt.
func (g *attemptGateway) missed() error {
	g.close()
	for _, server := range g.servers {
		if !server.listener.Reached() {
			return noFallbackError{fmt.Errorf("harness: %s: the CLI exited without a request to %s with the secret of the attempt", reasonGatewayUnavailable, server.what)}
		}
	}
	return nil
}
