// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

package agentcli

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/dagucloud/dagu/v3/internal/connection"
	"github.com/dagucloud/dagu/v3/internal/ir"
)

// The provider grok runs Grok Build.
func init() {
	define(CLI{
		Name: "grok",
		// grok takes the login that it keeps before every other credential.
		KeyEnv: "XAI_API_KEY", KeyAfterLogin: true,
		// The earlier name of the key, a login itself, and a command that
		// prints a token.
		CredentialEnv: []string{"GROK_CODE_XAI_API_KEY", "GROK_AUTH", "GROK_AUTH_PROVIDER_COMMAND"},
		Harness: Invocation{
			Binary: "grok",
			Prompt: Prompt{Mode: ir.HarnessPromptModeArg, escape: grokPrompt},
			// grok ignores its stdin in headless mode.
			FoldScript: true, WorkDirOption: "cwd", WorkDirAlias: "workspace",
		},
		SkillAgent: &SkillAgent{ID: "grok", Root: ".grok"},
		Model: &ModelAdapter{
			Protocols: []connection.Protocol{
				connection.ProtocolAnthropicMessages, connection.ProtocolOpenAIResponses, connection.ProtocolOpenAIChat,
			},
			// --leader-socket runs the agent in another process, with the
			// route of that process, --oauth signs in, and --trust loads the
			// hooks, the MCP servers, and the instructions of the project.
			Conflicts: []string{"leader-socket", "oauth", "trust", "trust-folder"},
			HostCheck: checkGrokHost,
			Use:       useGrokConnection,
			Environ:   grokEnvironment,
			Files:     grokConfig,
		},
		Telemetry: &Telemetry{Environ: grokTelemetryEnviron, Usage: grokRequestUsage},
		Live: &Live{
			Args:       []string{"--output-format", "stream-json"},
			Format:     Refusal{"outputformat", "jsonschema", "includepartialmessages", "streampartialoutput"},
			Activities: grokLiveActivities,
			Text:       grokText,
		},
		// The config of an attempt holds its MCP servers.
		MCP: &MCP{
			Prefix:      grokToolPrefix,
			MaxToolName: 256,
			OfferedName: grokOfferedName,
			Harness: &MCPHarness{
				// The CLI runs as one agent, which holds the servers. The other
				// options can take away the tool that calls a server.
				Refused:    Refusal{"agent", "agents", "agentprofile", "tools", "disallowedtools", "excludetools"},
				RefusedEnv: []string{"GROK_AGENT"},
				Deliver:    grokAgentServers,
				Approve:    grokApprove,
			},
		},
		Agent: &Driver{
			// The managed configuration of grok, and the settings of Claude Code
			// that it also reads.
			SystemDirs:    []string{grokSystemDir, "/etc/claude-code"},
			Build:         grokCommand,
			Read:          parseGrokStream,
			Activities:    grokActivities,
			PartialLine:   grokPartialLine,
			System:        true,
			SignIn:        &HostSignIn{Command: "grok login", folderEnv: []string{grokSignInEnv, grokHomeEnv}, Environ: grokSignInEnvironment},
			Tools:         &grokTools,
			Skills:        SkillTools{},
			Schema:        true,
			Turns:         CLITurns{},
			BridgeMissed:  bridgeUnreached,
			GatewayMissed: gatewayUnreached,
			ToolCalls:     streamCalls,
		},
		Conversation: &Conversation{
			NewID:       derivedConversationID,
			Place:       grokConversationPlace,
			RealWorkDir: true,
			Files:       grokConversationFiles,
			Rewrite:     grokRewrite,
			Args:        grokTurnArgs,
			// --restore-code puts the files of the working directory back
			// to those of the session.
			Refused: Refusal{
				"resume", "load", "continue", "sessionid", "newsessionid", "fork", "forksession", "restorecode",
				"cwd", "workspace", "worktree", "worktreeref", "ref", "worktreebase",
				"single", "print", "promptfile", "promptjson",
			},
			// The index of the sessions in the home of grok would keep the text
			// of the conversation.
			SetEnv:    []string{"GROK_SESSION_SEARCH=0"},
			WorkDirOf: grokWorkDir,
		},
		Sandbox: &Sandbox{
			// Without the option, a headless run ends at the first tool that
			// needs an approval. Rules of --deny hold beside it.
			Unattended: map[string]any{"always-approve": true},
			Permission: Refusal{
				"alwaysapprove", "yolo", "dangerouslyskippermissions", "force", "allow", "allowedtools",
				"permissionmode", "mode", "plan", "autoreview",
			},
			Release:     &grokRelease,
			NotSignedIn: grokNotSignedIn,
			// grok renews the login under a lock beside the file, and then
			// replaces the file. A link to it would have a lock of its own in
			// each sandbox.
			SignIn: &SignIn{
				Files:   []string{grokSignInFile},
				Env:     grokSignInEnv,
				EnvFile: grokSignInFile,
				Args:    []string{"login", "--device-auth"},
			},
		},
	})
}

// grokRelease is the static Linux build of Grok Build that xAI publishes. xAI
// gives a digest only for its npm packages, which hold the same programs in a
// compression of their own.
var grokRelease = Release{
	Version: grokVersion,
	Builds: []Build{
		{Arch: "amd64", URL: grokBuildURL + "linux-x86_64", SHA256: "a13cf78925562bfd98517f272675d735f6881b4983ca40862bc89dee8f9e87f3"},
		{Arch: "arm64", URL: grokBuildURL + "linux-aarch64", SHA256: "2c57d898e74b9fb4628ed68cae197c8d7bf791414f3b3e541bb082f454167296"},
	},
}

const (
	// grokVersion is the version of grokRelease.
	grokVersion = "1.0.122"
	// grokBuildURL starts the address of each build of grokRelease.
	grokBuildURL = "https://x.ai/cli/grok-" + grokVersion + "-"
)

// grokPrompt returns the argument of the prompt. It joins the prompt to its
// option, since grok reads an argument that starts with "-" as an option.
func grokPrompt(prompt string) string {
	return "--single=" + prompt
}

// The grok adapter of Spec 093 "Adapters": an attempt of grok on a model
// connection uses a custom model, which points at the relay of the attempt
// and reads the relay secret from a variable, in a home of its own, which
// holds no login. Folder trust, which a new home gives no folder, keeps out
// the configuration of the project.

const (
	// grokHomeEnv names the home of grok, which holds its config, its login,
	// its sessions, and its state.
	grokHomeEnv = "GROK_HOME"
	// grokConfigFile is the user config of grok in GROK_HOME.
	grokConfigFile = "config.toml"
	// grokHomeDir is the home of grok in the home directory of its user, when
	// GROK_HOME is not set.
	grokHomeDir = ".grok"
	// grokSignInEnv names the file of the login, when it is not
	// grokSignInFile in the home of grok.
	grokSignInEnv  = "GROK_AUTH_PATH"
	grokSignInFile = "auth.json"
	// grokModelFlag selects the model, by its name in the config or by its ID.
	grokModelFlag = "model"
	// grokEffortFlag sets the effort level of the model.
	grokEffortFlag = "reasoning-effort"
	// grokModel is the name of the custom model in the config. It is in no
	// catalog of xAI, unlike the model ID of a connection can be.
	grokModel = "dagu"
	// grokStepHomeEnv holds the home directory that the commands of the agent
	// get, since that of the CLI is a folder of the attempt.
	grokStepHomeEnv = "STEP_HOME"
	// grokMaxOutputTokens is the most tokens that grok asks for in one answer
	// with Anthropic Messages, which needs a limit. The default of the CLI,
	// 128000, is over that of many models.
	grokMaxOutputTokens = 64000
)

// grokBackends are the APIs of a custom model of grok for the protocols of the
// grok consumer (Spec 093 "Choosing the Protocol").
var grokBackends = map[connection.Protocol]string{
	connection.ProtocolAnthropicMessages: "messages",
	connection.ProtocolOpenAIResponses:   "responses",
	connection.ProtocolOpenAIChat:        "chat_completions",
}

// useGrokConnection selects the custom model of the config, which holds the
// model ID of the route, and the effort level of the route. A session that
// continues keeps its effort level when no option names one.
func useGrokConnection(a *Attempt, route Route) {
	a.Options[grokModelFlag] = grokModel
	if route.Effort != "" {
		a.Options[grokEffortFlag] = route.Effort
	}
}

// grokConfig returns the config of the home for route: a custom model, which
// sends its requests to the relay of route in its protocol with the secret of
// relayKeyEnv as its bearer key. grok retries none of them, so the relay and
// the retry policy of the step decide each retry. The model has the effort
// level of route as its only one, which then is its default, and asks for no
// summary of its reasoning, which a model without reasoning refuses. The
// services of xAI have the address of the relay too, which refuses a request
// without the secret: a subagent can name a model of xAI. grok expands
// variables in each value, so the "$" of a model ID, which a run can set, is
// escaped.
func grokConfig(route Route) map[string][]byte {
	base := route.BaseURL
	if route.Protocol == connection.ProtocolAnthropicMessages {
		// grok appends /messages.
		base += "/v1"
	}
	model := []string{
		"model=" + tomlString(strings.ReplaceAll(route.Model, "$", "$$")),
		"base_url=" + tomlString(base),
		"env_key=" + tomlString(relayKeyEnv),
		"api_backend=" + tomlString(grokBackends[route.Protocol]),
		"max_retries=0",
		"subagent_rate_limit_max_attempts=0",
		`reasoning_summary="none"`,
	}
	if route.Effort != "" {
		model = append(model, "reasoning_efforts=["+tomlString(route.Effort)+"]")
	}
	if route.Protocol == connection.ProtocolAnthropicMessages {
		model = append(model, fmt.Sprintf("max_completion_tokens=%d", grokMaxOutputTokens))
	}
	return map[string][]byte{grokConfigFile: tomlDocument([]string{
		"model." + grokModel + "={" + strings.Join(model, ",") + "}",
		"models.default=" + tomlString(grokModel),
		// The model that names a session.
		"models.session_summary=" + tomlString(grokModel),
		"endpoints={cli_chat_proxy_base_url=" + tomlString(base) + ",xai_api_base_url=" + tomlString(base) + "}",
		"shell_environment_policy.set={" + homeEnv() + `="${` + grokStepHomeEnv + `}"}`,
	})}
}

// grokEnvironment returns env with the relay secret as the only credential of
// grok, and home as its home. The CLI fetches no settings, feature flags, or
// models of xAI. The address of the relay is in the config of home.
func grokEnvironment(env []string, _ Route, secret, home string) []string {
	return append(grokAttemptEnvironment(env, home), "GROK_REMOTE_FETCH=false", relayKeyEnv+"="+secret)
}

// grokSignInEnvironment returns env with the login that grok has with env in
// workDir as its only credential, and home as its home. grok renews the login
// by replacing the file in its folder, which a link to the file in home would
// not survive.
func grokSignInEnvironment(env []string, workDir, home string) ([]string, error) {
	file := envValue(env, grokSignInEnv)
	if file == "" {
		userHome, err := configDir(env, grokHomeEnv, grokHomeDir)
		if err != nil {
			return nil, fmt.Errorf("find the sign-in of grok: %w", err)
		}
		file = filepath.Join(userHome, grokSignInFile)
	}
	// The CLI can run in another folder than that of the step.
	file, err := inDir(workDir, file)
	if err != nil {
		return nil, fmt.Errorf("find the sign-in of grok: %w", err)
	}
	switch _, err := os.Stat(file); {
	case errors.Is(err, fs.ErrNotExist):
		return nil, fmt.Errorf("grok has no sign-in file: %w; %s", err, registry["grok"].Agent.SignIn.Advice(env))
	case err != nil:
		return nil, fmt.Errorf("find the sign-in of grok: %w", err)
	}
	return append(grokAttemptEnvironment(env, home), grokSignInEnv+"="+file), nil
}

// grokAttemptEnvironment returns env with home as the home of grok. grok also
// loads settings, skills, and instructions of other agents from the home
// directory of its user, so home is that directory too, and grokStepHomeEnv
// keeps the one of the step for the commands of the agent. It drops each
// variable whose name starts with GROK_, XAI_, or CURSOR_, in any letter case,
// as Windows reads them: such a variable can give the CLI another route,
// credential, login file, or configuration. Those for the telemetry of the
// operator stay.
func grokAttemptEnvironment(env []string, home string) []string {
	set := []string{
		homeEnv() + "=" + home,
		grokHomeEnv + "=" + home,
		grokStepHomeEnv + "=" + cmp.Or(envValue(env, homeEnv()), home),
	}
	out := make([]string, 0, len(env)+12)
	for _, entry := range env {
		key, _, _ := strings.Cut(entry, "=")
		key = strings.ToUpper(key)
		if strings.HasPrefix(key, "GROK_") && key != grokTelemetryEnv && !strings.HasPrefix(key, "GROK_OTEL_") || strings.HasPrefix(key, "XAI_") || strings.HasPrefix(key, "CURSOR_") ||
			key == relayKeyEnv || key == homeEnv() || key == grokStepHomeEnv {
			continue
		}
		out = append(out, entry)
	}
	return slices.Concat(LoopbackNoProxy(out), grokQuietEnv, set)
}

// grokQuietEnv turn off the product analytics of grok, and the model requests
// that it makes for an interactive session: a summary of each turn, a new
// title after more turns, and a recap.
var grokQuietEnv = []string{
	"GROK_TELEMETRY_ENABLED=false", "GROK_TURN_SUMMARY=false", "GROK_TITLE_REFRESH=false", "GROK_SESSION_RECAP=false",
}

// grokTelemetryEnv turns on the OTLP exports of grok to a collector of the
// operator.
const grokTelemetryEnv = "GROK_EXTERNAL_OTEL"

// grokTelemetryEnviron sends the log events of grok to endpoint, whatever
// encoding and compression the operator set for OTLP, and leaves its metrics as
// the operator set them. grok exports in protobuf alone.
func grokTelemetryEnviron(endpoint string) []string {
	return []string{
		grokTelemetryEnv + "=1",
		"OTEL_LOGS_EXPORTER=otlp",
		"OTEL_EXPORTER_OTLP_LOGS_PROTOCOL=http/protobuf",
		"OTEL_EXPORTER_OTLP_LOGS_COMPRESSION=gzip",
		"OTEL_EXPORTER_OTLP_LOGS_ENDPOINT=" + endpoint,
	}
}

// grokRequestUsage reads the event grok_code.api_request, which grok exports
// for each model request of the agent and its subagents.
func grokRequestUsage(event TelemetryEvent) (ir.ModelUsage, bool) {
	if event.Name != "grok_code.api_request" {
		return ir.ModelUsage{}, false
	}
	return ir.ModelUsage{
		Model: event.Attrs["model"], Calls: 1,
		InputTokens: event.Tokens("input_tokens"), CachedInputTokens: event.Tokens("cache_read_tokens"),
		CacheWriteTokens: event.Tokens("cache_creation_tokens"),
		OutputTokens:     event.Tokens("output_tokens"), ReasoningTokens: event.Tokens("reasoning_tokens"),
	}, true
}

// grokSystemDir is the folder of the system from which grok loads its managed
// configuration on Linux and macOS.
const grokSystemDir = "/etc/grok"

// grokHostConfigs returns the managed configuration of the host that grok
// reads on this OS, whatever its GROK_HOME: its own, and the settings of
// Claude Code, whose permissions it takes. There is none on Windows.
func grokHostConfigs() []string {
	switch runtime.GOOS {
	case "windows":
		return nil
	case "darwin":
		// A configuration profile delivers the managed preferences of the
		// domain ai.x.grok as these files.
		return append(slices.Clone(grokSystemConfigs),
			"/Library/Managed Preferences/ai.x.grok.plist",
			"/Library/Managed Preferences/*/ai.x.grok.plist",
			"/Library/Application Support/ClaudeCode/managed-settings.json")
	default:
		return append(slices.Clone(grokSystemConfigs), "/etc/claude-code/managed-settings.json")
	}
}

// grokSystemConfigs are the managed configuration files of grokSystemDir.
var grokSystemConfigs = []string{grokSystemDir + "/requirements.toml", grokSystemDir + "/managed_config.toml"}

// checkGrokHost is the HostCheck of grok: a managed configuration of the host
// ranks above the config of the attempt and above its arguments.
func checkGrokHost() error {
	path, err := firstHostConfig(grokHostConfigs())
	if err != nil {
		return fmt.Errorf("check the configuration of grok on the host: %w", err)
	}
	if path != "" {
		return fmt.Errorf("grok reads %s of the host, which can change the model route, the tools or the commands of the CLI; an agent.run step of grok, and a harness.run step of grok on a model connection, do not run while it exists", path)
	}
	return nil
}

// The grok driver of Spec 091, "The provider grok": `grok --prompt-file` runs
// one prompt and writes the messages of the run as JSON, one on each line. The
// loopback MCP servers of the attempt add to the config of the adapter. The
// tool bridge also serves the skills of the step, which the system text lists.

// grokTools are the built-in tools of grok for each tool of Spec 090. The
// edit tool also writes a new file, so write and edit turn on together.
var grokTools = ToolControl{
	Builtin: map[string][]string{
		"read": {grokReadTool}, "write": {grokWriteTool, grokEditTool}, "edit": {grokWriteTool, grokEditTool},
		"search": {"grep", "list_dir"}, "shell": {grokShellTool},
	},
}

const (
	grokReadTool  = "read_file"
	grokWriteTool = "write"
	grokEditTool  = "search_replace"
	grokShellTool = "run_terminal_cmd"
)

// grokServerTools are the tools through which the model finds and calls those
// of the MCP servers.
var grokServerTools = []string{"search_tool", grokServerCallTool}

// grokServerCallTool is the tool that calls a tool of an MCP server.
const grokServerCallTool = "use_tool"

// grokAgentEnv are the variables of every attempt of agent.run beyond those of
// the adapter. They keep out what the account of a login adds: MCP servers, a
// managed configuration, and campaigns, which can change the settings, and
// take the workflows of the CLI out of the system prompt. The CLI cuts no result
// of an MCP server, since Dagu does: the CLI keeps the rest in a file, which an
// agent without a tool that reads cannot see.
var grokAgentEnv = []string{
	"GROK_MANAGED_MCPS_ENABLED=false", "GROK_MANAGED_CONFIG=false", "GROK_CAMPAIGNS=false", "GROK_WORKFLOWS=false",
	"GROK_MAX_MCP_OUTPUT_BYTES=" + strconv.Itoa(math.MaxInt32),
}

const (
	// grokSettingsFile holds the permissions of an attempt. grok reads that
	// file of Claude Code in the home directory. Its own option for a rule
	// splits it at each comma, and it has none that refuses what no rule
	// allows.
	grokSettingsFile = ".claude/settings.json"
	// grokPromptFile holds the prompt of an attempt, and grokAgentFile the
	// agent that an attempt runs as in place of the default one.
	grokPromptFile = "prompt.md"
	grokAgentFile  = "agent.md"
	// grokCallCeilingSec is the time limit of the CLI for one call of a tool
	// of a loopback MCP server with no CallTimeout: one year.
	grokCallCeilingSec = 365 * 24 * 60 * 60
)

// grokCommand is the Command of grok: the command of an attempt for in. The
// prompt is a file, which the CLI takes as written. The CLI gets the tools of
// --tools alone, and refuses each call that the permissions of its home do not
// allow.
func grokCommand(in Input) (Command, error) {
	prompt, err := in.Files.ReadOnly(grokPromptFile, []byte(in.Prompt))
	if err != nil {
		return Command{}, fmt.Errorf("write the prompt of grok: %w", err)
	}
	if _, err := in.Files.Private(grokConfigFile, tomlDocument(grokAgentSettings(in.Servers))); err != nil {
		return Command{}, fmt.Errorf("write the config of grok: %w", err)
	}
	var builtin *ir.BuiltinTools
	if in.Tools != nil {
		builtin = in.Tools.Builtin
	}
	permissions, err := json.Marshal(map[string]any{"permissions": newGrokPermissions(builtin, in.Servers)})
	if err != nil {
		return Command{}, err
	}
	if _, err := in.Files.Private(grokSettingsFile, permissions); err != nil {
		return Command{}, fmt.Errorf("write the permissions of grok: %w", err)
	}

	args := append(slices.Clone(in.Args), "--prompt-file", prompt, "--verbatim",
		"--output-format", "streaming-messages-json", "--include-partial-messages")
	// On a connection, the model is that of the config of the adapter.
	if model, _ := in.Attempt.Options[grokModelFlag].(string); cmp.Or(model, in.Model) != "" {
		args = append(args, "--"+grokModelFlag, cmp.Or(model, in.Model))
	}
	if in.Effort != "" {
		args = append(args, "--"+grokEffortFlag, in.Effort)
	}
	if in.Turn != nil {
		args = append(args, grokTurnArgs(*in.Turn)...)
	}
	tools := grokServerTools
	if builtin != nil {
		tools = slices.Concat(tools, grokTools.Settings(builtin))
	}
	settings := map[string]any{}
	if slices.Contains(tools, grokEditTool) && !slices.Contains(tools, grokReadTool) {
		settings["toolConfig"] = grokToolConfig(tools)
	}
	agent, err := in.Files.ReadOnly(grokAgentFile, grokAgent(settings, in.System))
	if err != nil {
		return Command{}, fmt.Errorf("write the agent file of grok: %w", err)
	}
	args = append(args, "--tools", strings.Join(tools, ","), "--agent", agent)
	if in.MaxTurns != nil {
		args = append(args, "--max-turns", strconv.Itoa(*in.MaxTurns))
	}
	if in.SchemaJSON != "" {
		args = append(args, "--json-schema", in.SchemaJSON)
	}
	// A command of the agent has the home of the attempt too.
	env := append(slices.Clone(grokAgentEnv), grokStepHomeEnv+"="+in.ConfigDir)
	return Command{Args: args, Env: env}, nil
}

// grokAgentSettings returns the settings of an attempt of agent.run with
// servers beyond those of the adapter. They ignore the skills of the home,
// where the CLI puts its own and those of the account of a login, and hold each
// server, whose secret is there and nowhere else.
func grokAgentSettings(servers []Server) []string {
	settings := []string{`skills.ignore=["~/"]`}
	for _, server := range servers {
		limit := int64(grokCallCeilingSec)
		if server.CallTimeout > 0 {
			limit = int64(math.Ceil(server.CallTimeout.Seconds()))
		}
		settings = append(settings, fmt.Sprintf(`mcp_servers.%s={url=%s,headers={Authorization=%s},tool_timeout_sec=%d}`,
			server.Name, tomlString(server.URL), tomlString("Bearer "+server.Secret), limit))
	}
	return settings
}

// grokPermissions are the permissions of an attempt of agent.run. Each rule
// names a tool as Claude Code does.
type grokPermissions struct {
	DefaultMode string   `json:"defaultMode"`
	Allow       []string `json:"allow,omitempty"`
	Deny        []string `json:"deny,omitempty"`
}

// newGrokPermissions returns the permissions of an attempt with the built-in
// tools b, or nil for none, and each tool of servers. The CLI refuses what no
// rule allows, but not the tools that only read, and takes the patterns of the
// shell from the rules. "@<path>" in a prompt gives the model the file also
// without a tool, unless a rule denies reading, which a tool that reads and the
// shell do not work with. The rule names every path, since one without a path
// also denies the tool that finds those of the MCP servers.
func newGrokPermissions(b *ir.BuiltinTools, servers []Server) grokPermissions {
	permissions := grokPermissions{DefaultMode: "dontAsk"}
	if b == nil || !b.Read && !b.Search && b.Shell == nil {
		permissions.Deny = []string{"Read(**)"}
	}
	if b != nil && b.Edit {
		permissions.Allow = append(permissions.Allow, "Edit")
	}
	if b != nil && b.Shell != nil {
		for _, pattern := range b.Shell.Allow {
			permissions.Allow = append(permissions.Allow, claudeShellTool+"("+pattern+")")
		}
		for _, pattern := range b.Shell.Deny {
			permissions.Deny = append(permissions.Deny, claudeShellTool+"("+pattern+")")
		}
	}
	for _, server := range servers {
		for _, tool := range server.Tools {
			permissions.Allow = append(permissions.Allow, mcpToolPrefix(server.Name)+tool)
		}
	}
	return permissions
}

// grokToolConfig returns the setting of an agent file that gives the edit tool
// without the read tool, which it else requires. It lists each of tools, since
// the agent has no other.
func grokToolConfig(tools []string) any {
	type tool struct {
		ID     string          `json:"id"`
		Params map[string]bool `json:"params,omitempty"`
	}
	list := make([]tool, len(tools))
	for i, name := range tools {
		list[i].ID = "GrokBuild:" + name
		if name == grokEditTool {
			list[i].Params = map[string]bool{"skip_read_before_edit": true}
		}
	}
	return map[string]any{"tools": list}
}

// grokAgent returns an agent file with settings, which keeps the tools and the
// main instructions of the default agent of grok, and adds system to the
// instructions. JSON is YAML too. grok takes the text as a template, in which
// "${{", "${%", and "${#" start a tag.
func grokAgent(settings map[string]any, system string) []byte {
	settings["name"], settings["description"] = grokModel, "Dagu"
	content, _ := json.Marshal(settings)
	system = grokTemplateTags.Replace(system)
	return slices.Concat([]byte("---\n"), content, []byte("\n---\n"), []byte(system))
}

// grokTemplateTags escapes each start of a template tag of grok: a tag that
// yields its "$" comes before the rest.
var grokTemplateTags = strings.NewReplacer("${{", `${{"$"}}{{`, "${%", `${{"$"}}{%`, "${#", `${{"$"}}{#`)

// grokAgentServers is the Deliver of harness.run for grok: an agent file with
// servers, which the CLI adds to those of the user. No option, variable or
// other file gives it a server for one run.
func grokAgentServers(servers []Server, files Files) (Delivery, error) {
	list := make([]map[string]claudeMCPServer, len(servers))
	for i, server := range servers {
		list[i] = map[string]claudeMCPServer{server.Name: {
			Type: "http", URL: server.URL, Headers: map[string]string{"Authorization": "Bearer " + server.Secret},
		}}
	}
	path, err := files.ReadOnly(grokAgentFile, grokAgent(map[string]any{"mcpServers": list}, ""))
	if err != nil {
		return Delivery{}, err
	}
	return Delivery{Args: []string{"--agent", path}}, nil
}

// grokApprove returns the allow rule of each tool of servers.
func grokApprove(servers []Server) []string {
	var args []string
	for _, server := range servers {
		for _, tool := range server.Tools {
			args = append(args, "--allow=MCPTool("+grokToolPrefix(server.Name)+tool+")")
		}
	}
	return args
}

// grokToolPrefix is the Prefix of grok.
func grokToolPrefix(server string) string { return server + grokServerSeparator }

// grokServerSeparator separates the name of an MCP server from that of its
// tool. grok leaves out a tool whose own name holds it or starts with "_".
const grokServerSeparator = "__"

// grokOfferedName is the OfferedName of grok: name with each separator, and a
// "_" at its start, as "-".
func grokOfferedName(name string) string {
	name = strings.ReplaceAll(name, grokServerSeparator, "-")
	if rest, ok := strings.CutPrefix(name, "_"); ok {
		name = "-" + rest
	}
	return name
}
