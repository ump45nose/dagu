// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

package agentcli

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/dagucloud/dagu/v3/internal/connection"
	"github.com/dagucloud/dagu/v3/internal/ir"
)

// The provider antigravity runs the Antigravity CLI, agy.
func init() {
	define(CLI{
		Name: "antigravity",
		// The CLI reads the key only with the setting modelProvider.
		KeyEnv: antigravityKeyEnv, KeyAfterLogin: true,
		// The sign-in of Google Cloud, and the gateway of a company.
		CredentialEnv: []string{"AGY_ADC_AUTH", "AGY_LLM_GATEWAY_URL"},
		Harness: Invocation{
			Binary:   "agy",
			Prompt:   Prompt{Mode: ir.HarnessPromptModeStdin, max: antigravityMaxPrompt},
			promptOf: antigravityPrompt,
		},
		SkillAgent: &SkillAgent{ID: "antigravity-cli"},
		Model: &ModelAdapter{
			Protocols: []connection.Protocol{connection.ProtocolGeminiGenerateContent},
			// A remote agent and a shared server work outside the attempt, and
			// settings can name another provider.
			Conflicts: []string{"app-data-dir", "gemini-dir", "remote-agent", "remote-control", "server", "settings"},
			// The CLI takes the address of another server from an ID such as
			// host/models/name.
			ModelSegment: true,
			HostCheck:    checkAntigravityHost,
			Use:          useAntigravityConnection,
			Environ:      antigravityEnvironment,
			Files:        antigravityConfig,
		},
		Telemetry: &Telemetry{Environ: antigravityTelemetryEnviron, Usage: antigravityRequestUsage},
		Live: &Live{
			Args: antigravityStreamArgs,
			// The CLI refuses the other two without a format that the step chooses.
			Format:     Refusal{"outputformat", "inputformat", "jsonschema"},
			Activities: antigravityActivities,
			Text:       antigravityText,
		},
		// The CLI names a tool of a server as Gemini CLI does, and adds the
		// input toolSummary to it.
		MCP: &MCP{
			Prefix: geminiToolPrefix, MaxToolName: 64, AddedInputs: []string{"toolSummary"},
			Deliver: antigravityDeliver,
			Harness: &MCPHarness{
				// The definition of an agent can leave the servers out.
				Refused: Refusal{"agent"},
				Deliver: antigravityDeliver,
				Approve: antigravityApprove,
			},
		},
		Agent: &Driver{
			SystemDirs: []string{antigravitySystemDir},
			Build:      antigravityCommand,
			Read:       parseAntigravityStream,
			Activities: antigravityActivities,
			System:     true,
			SignIn:     &HostSignIn{Command: "agy login", Environ: antigravitySignInEnvironment},
			Tools:      &antigravityTools,
			Skills:     SkillTools{},
			Schema:     true,
			Turns:      RelayTurns{IsTurn: antigravityTurnRequest},
			// The CLI runs on without an MCP server that it cannot reach or
			// that refuses its secret, with no event about it.
			BridgeMissed:  bridgeUnreached,
			GatewayMissed: gatewayUnreached,
			ToolCalls:     streamCalls,
		},
		Conversation: &Conversation{
			Find:       antigravityFind,
			IDOf:       antigravityIDOf,
			Place:      antigravityPlace,
			KeepsSetup: true,
			TextSchema: true,
			CheckTools: checkAntigravityTurnTools,
			Files:      antigravityConversationFiles,
			Args:       antigravityTurnArgs,
			// An agent belongs to a new conversation.
			Refused: Refusal{"agent", "appdatadir", "continue", "conversation", "newproject", "project", "remoteagent", "resume"},
		},
		// On its own sign-in, harness.run uses ~/.gemini. The servers of a step
		// would be there for every agy of the user, and files that all
		// conversations share would keep the text of each.
		HarnessConnection: true,
		Sandbox: &Sandbox{
			// Without the option, agy denies each tool that needs an
			// approval. The option wins over --mode and the toolPermission
			// of --settings, and loosens --sandbox.
			Unattended:  map[string]any{"dangerously-skip-permissions": true},
			Permission:  Refusal{"dangerouslyskippermissions", "mode", "sandbox", "settings"},
			Release:     &antigravityRelease,
			NotSignedIn: "authentication required. Run 'agy login'",
			SignIn: &SignIn{
				Files:        []string{antigravityHomeDir + "/" + antigravitySignInFile},
				Home:         "HOME",
				HomeDir:      ".",
				ReplacesLink: true,
				Args:         []string{"login", "--no-browser"},
			},
		},
	})
}

// antigravityRelease is the Linux build of Antigravity CLI that Google
// publishes. The installer of Google refuses a system with musl.
var antigravityRelease = Release{
	Version: "1.6.7",
	Builds: []Build{
		{
			Arch: "amd64", Libc: LibcGNU, URL: antigravityBuildURL + "linux-x64/cli_linux_x64.tar.gz", Program: "antigravity",
			SHA256: "5b977614001ccb9463753b89073c78ad2a38cb1f28f411512f9f1764e8d7f597",
		},
		{
			Arch: "arm64", Libc: LibcGNU, URL: antigravityBuildURL + "linux-arm/cli_linux_arm64.tar.gz", Program: "antigravity",
			SHA256: "64e6b4a11b351e6b9a7bdd17763671cc0ed1bb49a439c2d0395d6057981b1200",
		},
	},
}

// antigravityBuildURL is the address of the folder of the builds of
// antigravityRelease, by platform.
const antigravityBuildURL = "https://storage.googleapis.com/antigravity-public/antigravity-cli/1.6.7-6098544143237120/"

// antigravityMaxPrompt is the longest prompt in bytes that Dagu gives the CLI.
// The CLI cuts a message to the model at 192,000 bytes, with about 400 bytes
// of its own text in it, and says so only to the model.
const antigravityMaxPrompt = 190_000

// antigravityPrompt is where agy, which inv runs, takes the prompt of attempt a.
// With --input-format other than text, it reads the prompt as messages in JSON.
func antigravityPrompt(inv Invocation, a Attempt) Prompt {
	prompt := inv.Prompt
	prompt.NotText = notTextOption(inv.Flags(a.Options))
	return prompt
}

// The antigravity adapter of Spec 093 "Adapters": an attempt of agy on a model
// connection sends its requests to the relay as the base URL of the Gemini
// API, with the relay secret as its Gemini API key. The private folder of the
// attempt holds its settings in place of ~/.gemini.

const (
	// antigravityDirFlag is the option of the folder that holds all settings,
	// agents, servers, and state of the CLI, ~/.gemini by default. The docs
	// do not name it. The CLI has no variable for the folder, and refuses an
	// option that it does not know, so a version without this one fails.
	antigravityDirFlag = "--gemini_dir"
	// antigravityHomeDir is that folder in the home directory of the user.
	antigravityHomeDir = ".gemini"
	// antigravitySettingsFile is the settings file of the user in the folder.
	antigravitySettingsFile = "antigravity-cli/settings.json"
	// antigravityKeyEnv holds the key of the Gemini API. The CLI reads it
	// only with the setting modelProvider.
	antigravityKeyEnv = "GEMINI_API_KEY"
	// antigravityModel is the name in the settings of the model of an
	// attempt on a connection.
	antigravityModel = "dagu"
)

// useAntigravityConnection sets the options of an attempt of agy on route: its
// folder, and the model that the settings of the folder define.
func useAntigravityConnection(a *Attempt, route Route) {
	a.Args = append([]string{antigravityDirFlag + "=" + route.ConfigDir}, a.Args...)
	a.Options["model"] = antigravityModel
	if route.Effort != "" {
		a.Options["effort"] = route.Effort
	}
}

// antigravitySystemDir is the folder of the system that the CLI reads on
// Linux, which holds the settings of an administrator.
const antigravitySystemDir = "/etc/antigravity"

// antigravityProgramData is the variable by which the CLI finds the settings
// of an administrator on Windows.
const antigravityProgramData = "ProgramData"

// antigravityProgramDataDir returns the folder of that variable for Dagu, or
// the one that the CLI takes without it.
func antigravityProgramDataDir() string {
	return cmp.Or(os.Getenv(antigravityProgramData), `C:\ProgramData`)
}

// antigravityHostConfig returns the file of the settings of an administrator
// that the CLI reads on this OS. They rank above those of the attempt, and no
// option skips them.
func antigravityHostConfig() string {
	switch runtime.GOOS {
	case "darwin":
		return "/Library/Application Support/Antigravity/admin_settings.json"
	case "windows":
		return filepath.Join(antigravityProgramDataDir(), "Antigravity", "admin_settings.json")
	}
	return antigravitySystemDir + "/admin_settings.json"
}

// checkAntigravityHost is the HostCheck of antigravity: the settings of an
// administrator can name another gateway of the model, other permissions, and
// other MCP servers.
func checkAntigravityHost() error {
	path, err := firstHostConfig([]string{antigravityHostConfig()})
	if err != nil {
		return fmt.Errorf("check the settings of an administrator for agy on the host: %w", err)
	}
	if path != "" {
		return fmt.Errorf("agy reads %s of the host, which can change the route and the tools of the CLI; an antigravity step that Dagu gives its settings does not run while it exists", path)
	}
	return nil
}

// antigravityEnvironment returns env with the relay of route as the only route
// of the CLI and secret as its only credential. The CLI sends a failed model
// request only once, since Dagu decides the retries.
func antigravityEnvironment(env []string, route Route, secret, dir string) []string {
	return append(antigravityAttemptEnvironment(env, dir),
		"GOOGLE_GEMINI_BASE_URL="+route.BaseURL,
		antigravityKeyEnv+"="+secret,
		"AGY_CLI_MODEL_API_MAX_RETRIES=0",
	)
}

// antigravityAttemptEnvironment returns env for an attempt that runs in dir, a
// folder of its own. It drops each variable whose name starts with one of
// antigravityEnvPrefixes, in any letter case, as Windows reads them: among
// them are keys, tokens, and the addresses of other model services. The
// telemetry settings of the operator stay.
func antigravityAttemptEnvironment(env []string, dir string) []string {
	out := slices.DeleteFunc(slices.Clone(env), func(entry string) bool {
		key := strings.ToUpper(entry)
		return !strings.HasPrefix(key, "ANTIGRAVITY_OTEL_") && slices.ContainsFunc(antigravityEnvPrefixes, func(prefix string) bool { return strings.HasPrefix(key, prefix) })
	})
	if runtime.GOOS == "windows" {
		// The CLI reads the settings that checkAntigravityHost looks for.
		out = slices.DeleteFunc(out, func(entry string) bool {
			key, _, _ := strings.Cut(entry, "=")
			return strings.EqualFold(key, antigravityProgramData)
		})
		out = append(out, antigravityProgramData+"="+antigravityProgramDataDir())
	}
	// The CLI would replace its own program while another step runs it.
	return append(LoopbackNoProxy(out), "AGY_CLI_DISABLE_AUTO_UPDATE=1", antigravityDirEnv+"="+dir)
}

// antigravityEnvPrefixes start the names of the variables of the CLI.
var antigravityEnvPrefixes = []string{"AGY_", "ANTIGRAVITY_", "CLOUD_CODE_", "GEMINI_", "GOOGLE_", "JETSKI_"}

// antigravityConfig is the Files of antigravity: the settings of an attempt on
// route.
func antigravityConfig(route Route) map[string][]byte {
	content, _ := json.Marshal(antigravityConnectionSettings(route.Model))
	return map[string][]byte{antigravitySettingsFile: content}
}

// antigravityConnectionSettings returns the settings of an attempt on a model
// connection with the model ID model, which the CLI sends as written. The CLI
// knows only some models by their ID, so the settings define the model.
func antigravityConnectionSettings(model string) map[string]any {
	return map[string]any{
		"modelProvider": "gemini",
		"customModelsConfig": map[string]any{
			"customModels": map[string]any{antigravityModel: map[string]any{"modelName": "gemini-api://" + model}},
		},
	}
}

// antigravitySignInFile is the sign-in of the CLI in its folder, where the
// system has no keychain that the CLI can use.
const antigravitySignInFile = "antigravity-cli/antigravity-oauth-token"

// antigravitySignInEnvironment returns env with the sign-in that the CLI has
// with env in workDir as its only credential. dir is the folder of the CLI of
// the attempt, where it links the file of the sign-in. Without that file, the
// CLI finds its sign-in in the keychain of the system, or none. A CLI that
// renews the sign-in replaces the link with a file of its own, which goes away
// with the attempt. The user's file stays valid, since a renewal keeps the
// refresh token.
func antigravitySignInEnvironment(env []string, workDir, dir string) ([]string, error) {
	home, err := configDir(env, "", antigravityHomeDir)
	if err == nil {
		home, err = inDir(workDir, home)
	}
	if err != nil {
		return nil, fmt.Errorf("find the sign-in of agy: %w", err)
	}
	file := filepath.Join(home, filepath.FromSlash(antigravitySignInFile))
	switch _, err := os.Stat(file); {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return nil, fmt.Errorf("find the sign-in of agy: %w", err)
	default:
		link := filepath.Join(dir, filepath.FromSlash(antigravitySignInFile))
		if err := os.MkdirAll(filepath.Dir(link), 0o700); err != nil {
			return nil, fmt.Errorf("make the folder of the sign-in of agy: %w", err)
		}
		if err := os.Symlink(file, link); err != nil {
			return nil, fmt.Errorf("agy cannot use its sign-in, since Dagu could not create a link to it: %w; set connection", err)
		}
	}
	return antigravityAttemptEnvironment(env, dir), nil
}

// The antigravity driver of Spec 091, "Driven providers": `agy
// --output-format stream-json` reads the prompt from stdin and writes one
// JSON event per line. The folder of the CLI holds the MCP servers of the
// attempt and the definition of its agent, and a settings file of the attempt
// the permission rules of its tools. The tool bridge also serves the skills
// of the step, which the system text lists.

// The built-in tools of the CLI that a step can turn on, and the permission
// rules that match every call of one. The rule of write_file also matches
// each call of edit_file.
const (
	antigravityReadTool  = "read_file"
	antigravityWriteTool = "write_file"
	antigravityEditTool  = "edit_file"
	antigravityShellTool = "run_command"

	antigravityReadAll  = "read_file(*)"
	antigravityWriteAll = "write_file(*)"
	antigravityShellAll = "command(*)"
)

// antigravityTools are the built-in tools of the CLI for each tool of Spec
// 090. An agent with a definition of its own gets no tool that searches.
var antigravityTools = ToolControl{
	Builtin: map[string][]string{
		"read": {antigravityReadTool}, "write": {antigravityWriteTool}, "edit": {antigravityEditTool}, "shell": {antigravityShellTool},
	},
}

// antigravityCallNames names a call of each built-in tool of the CLI in
// tool_calls by its tool of Spec 090.
var antigravityCallNames = map[string]string{
	antigravityReadTool: "read", antigravityWriteTool: "write", antigravityEditTool: "edit", antigravityShellTool: "shell",
}

// antigravityFinishTool is the tool with which the model gives its typed
// result, which the CLI offers only to an agent that names it.
const antigravityFinishTool = "finish"

// antigravityAgent is the definition of the agent of an attempt. The CLI adds
// no system text, tool, or server of its own to it, and none of the project.
type antigravityAgent struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Tools       []string `json:"tools"`
	// MCPServers names servers of antigravityServersFile.
	MCPServers               []antigravityServerRef `json:"mcpServers"`
	ExcludeDefaultComponents bool                   `json:"excludeDefaultComponents"`
	InheritCustomizations    bool                   `json:"inheritCustomizations"`
	InheritMCP               bool                   `json:"inheritMcp"`
	Subagent                 bool                   `json:"subagent"`
}

// antigravityServerRef names a server that an agent uses.
type antigravityServerRef struct {
	Name string `json:"name"`
}

// antigravityServersFile holds the MCP servers in the folder of the CLI.
const antigravityServersFile = "config/mcp_config.json"

// antigravityMCPServer is a loopback MCP server in antigravityServersFile.
type antigravityMCPServer struct {
	ServerURL string            `json:"serverUrl"`
	Headers   map[string]string `json:"headers"`
	// TimeoutSeconds is the time limit of a call, or -1 for none: the stop of
	// the step ends a call.
	TimeoutSeconds int `json:"timeoutSeconds"`
	// Tools makes each tool of the server one of the request. The model finds
	// another one only by a tool that the agent does not have.
	Tools map[string]antigravityMCPTool `json:"tools"`
}

type antigravityMCPTool struct {
	Eager bool `json:"eager"`
}

// antigravitySettings are the settings of an attempt for its agent.
type antigravitySettings struct {
	// AgentMode is empty for the mode that only asks by the rules. In the mode
	// auto, which can be the default, a model decides.
	AgentMode   string                 `json:"agentMode"`
	Permissions antigravityPermissions `json:"permissions"`
}

// antigravityPermissions are the permission rules of the CLI. A run without a
// terminal ends at a call that no rule decides.
type antigravityPermissions struct {
	Allow []string `json:"allow"`
	Deny  []string `json:"deny"`
}

// antigravityCommand is the Build of antigravity: the command of an attempt
// for in. The folder of the CLI is the private folder of the attempt.
//
// The CLI keeps the definition of the agent of the first turn in the file of
// a conversation, and reads the rules and the servers at each start. So the
// agent of a conversation has every tool, the rules of each turn deny those
// that its step does not turn on, and the system text of a later turn goes
// before its prompt.
func antigravityCommand(in Input) (Command, error) {
	rules, err := antigravityRules(in)
	if err != nil {
		return Command{}, err
	}
	settings, err := json.Marshal(antigravitySettings{Permissions: rules})
	if err != nil {
		return Command{}, err
	}
	settingsPath, err := in.Files.ReadOnly("settings.json", settings)
	if err != nil {
		return Command{}, fmt.Errorf("write the settings of agy: %w", err)
	}

	// On a connection, the options hold the name of the model in the settings
	// of the adapter.
	model, _ := in.Attempt.Options["model"].(string)
	if model == "" {
		model = in.Model
	}
	args := slices.Concat(in.Args, []string{antigravityDirFlag + "=" + in.ConfigDir}, antigravityStreamArgs,
		// A prompt that starts with "/" is no command.
		[]string{"--disable-slash-commands", "--settings", settingsPath})
	if model != "" {
		args = append(args, "--model", model)
	}
	if in.Effort != "" {
		args = append(args, "--effort", in.Effort)
	}
	prompt, system := in.Prompt, antigravitySystem(in)
	if in.Turn != nil && in.Turn.Resume {
		args = append(args, antigravityTurnArgs(*in.Turn)...)
		prompt = FoldScript(system, prompt)
	} else {
		agent, err := writeAntigravityAgent(in, system)
		if err != nil {
			return Command{}, err
		}
		args = append(args, "--agent", agent)
		if in.Turn == nil && in.SchemaJSON != "" {
			args = append(args, "--json-schema", in.SchemaJSON)
		}
	}
	if err := checkPromptSize(prompt, antigravityMaxPrompt); err != nil {
		return Command{}, err
	}
	return Command{Args: args, Stdin: []byte(prompt)}, nil
}

// antigravitySystem returns the system text of an attempt for in. The CLI
// tells its agent no working directory, which its file tools need, as they
// take only absolute paths.
func antigravitySystem(in Input) string {
	if in.Tools == nil || len(in.Tools.Builtin.Names()) == 0 {
		return in.System
	}
	return FoldScript(in.System, "The working directory is "+in.WorkDir)
}

// antigravityRules returns the permission rules of an attempt for in.
func antigravityRules(in Input) (antigravityPermissions, error) {
	rules := antigravityPermissions{Allow: antigravityServerRules(in.Servers), Deny: []string{}}
	var builtin ir.BuiltinTools
	if in.Tools != nil && in.Tools.Builtin != nil {
		builtin = *in.Tools.Builtin
	}
	for _, tool := range []struct {
		rule string
		on   bool
	}{{antigravityReadAll, builtin.Read}, {antigravityWriteAll, builtin.Write || builtin.Edit}, {antigravityShellAll, builtin.Shell != nil}} {
		switch {
		case tool.on && tool.rule == antigravityShellAll:
			allow, deny, err := antigravityShellRules(builtin.Shell, runtime.GOOS == "windows")
			if err != nil {
				return antigravityPermissions{}, err
			}
			rules.Allow, rules.Deny = append(rules.Allow, allow...), append(rules.Deny, deny...)
		case tool.on:
			rules.Allow = append(rules.Allow, tool.rule)
		case in.Turn != nil:
			rules.Deny = append(rules.Deny, tool.rule)
		}
	}
	return rules, nil
}

// checkAntigravityTurnTools is the CheckTools of antigravity, whose rules alone
// turn tools off in a conversation: one rule covers write_file and edit_file,
// and a rule that denies read_file also denies both.
func checkAntigravityTurnTools(b *ir.BuiltinTools) error {
	if b != nil && (b.Write != b.Edit || b.Write && !b.Read) {
		return errors.New(`in a conversation, the provider "antigravity" turns on write and edit only together, and only with read`)
	}
	return nil
}

// antigravityServerRules returns the rules that allow every tool of servers.
func antigravityServerRules(servers []Server) []string {
	rules := make([]string, len(servers))
	for i, server := range servers {
		rules[i] = "mcp(" + geminiServerName(server.Name) + "/*)"
	}
	return rules
}

// antigravityApprove is the Approve of antigravity: the settings with the rules
// that allow the tools of servers. The CLI reads only its last --settings.
func antigravityApprove(servers []Server) []string {
	settings, _ := json.Marshal(map[string]any{"permissions": antigravityPermissions{Allow: antigravityServerRules(servers), Deny: []string{}}})
	return []string{"--settings", string(settings)}
}

// antigravityDeliver is the Deliver of antigravity: it writes loopback, the
// loopback MCP servers of an attempt, where the CLI reads the servers of its
// user. Without a definition of its agent, the CLI also loads those of the
// project, where one with the same name does not replace them.
func antigravityDeliver(loopback []Server, files Files) (Delivery, error) {
	servers := make(map[string]antigravityMCPServer, len(loopback))
	for _, server := range loopback {
		tools := make(map[string]antigravityMCPTool, len(server.Tools))
		for _, name := range server.Tools {
			tools[name] = antigravityMCPTool{Eager: true}
		}
		servers[geminiServerName(server.Name)] = antigravityMCPServer{
			ServerURL: server.URL, Headers: map[string]string{"Authorization": "Bearer " + server.Secret}, TimeoutSeconds: -1, Tools: tools,
		}
	}
	content, err := json.Marshal(map[string]any{"mcpServers": servers})
	if err != nil {
		return Delivery{}, err
	}
	if _, err := files.Private(antigravityServersFile, content); err != nil {
		return Delivery{}, fmt.Errorf("write the MCP servers of agy: %w", err)
	}
	return Delivery{}, nil
}

// writeAntigravityAgent writes the definition of the agent of an attempt for
// in with the system text system, and returns its name. The name is a new one
// each time, since an agent of the project takes the place of one with the
// same name.
func writeAntigravityAgent(in Input, system string) (string, error) {
	agent := antigravityAgent{
		Name: "dagu-" + uuid.NewString(), Description: "The agent of a Dagu step", Tools: []string{},
		MCPServers:               []antigravityServerRef{{geminiServerName(BridgeServer)}, {geminiServerName(GatewayServer)}},
		ExcludeDefaultComponents: true,
	}
	switch {
	case in.Turn != nil:
		agent.Tools = []string{antigravityReadTool, antigravityWriteTool, antigravityEditTool, antigravityShellTool}
	case in.Tools != nil && in.Tools.Builtin != nil:
		agent.Tools = append(agent.Tools, antigravityTools.Settings(in.Tools.Builtin)...)
	}
	if in.Turn == nil && in.SchemaJSON != "" {
		agent.Tools = append(agent.Tools, antigravityFinishTool)
	}
	header, err := json.Marshal(agent)
	if err != nil {
		return "", err
	}
	// JSON is YAML, the format of the header.
	if _, err := in.Files.Private("config/agents/"+agent.Name+".md", []byte("---\n"+string(header)+"\n---\n"+system)); err != nil {
		return "", fmt.Errorf("write the agent of agy: %w", err)
	}
	return agent.Name, nil
}

// antigravityCompactionPrompt starts the request with which the CLI asks the
// model to summarize the conversation, to compact it.
const antigravityCompactionPrompt = "You have been working on the task described above but have not yet completed"

// antigravityTurnRequest is the IsTurn of antigravity. The CLI compacts the
// conversation with a request whose last message starts with
// antigravityCompactionPrompt, below the conversation. It writes the prompt of
// a step in a tag, so no prompt looks like one. Every other request counts as
// a turn, one that Dagu cannot read included, so no request escapes the limit.
func antigravityTurnRequest(_ http.Header, body []byte) bool {
	var request struct {
		Contents []struct {
			Parts []struct {
				Text string `json:"text"`
			} `json:"parts"`
		} `json:"contents"`
	}
	if json.Unmarshal(body, &request) != nil || len(request.Contents) < 2 {
		return true
	}
	parts := request.Contents[len(request.Contents)-1].Parts
	return len(parts) == 0 || !strings.HasPrefix(parts[0].Text, antigravityCompactionPrompt)
}

// The conversation adapter of antigravity: the CLI chooses the ID, and the
// conversation is its SQLite database, which the CLI names after the ID.

const (
	// antigravityConversationsDir holds the databases in the folder of the CLI.
	antigravityConversationsDir = "antigravity-cli/conversations"
	// antigravityDirEnv tells antigravityPlace the folder of the CLI of an
	// attempt. The CLI takes the folder only as an option, and ignores the
	// variable.
	antigravityDirEnv = "AGY_GEMINI_DIR"
)

// antigravityPlace places the database in the folder of the CLI of an attempt
// with the variables env, whatever the working directory.
func antigravityPlace(env []string, _ string) (Placement, error) {
	dir := envValue(env, antigravityDirEnv)
	if dir == "" {
		return Placement{}, errors.New("the attempt of agy has no folder of its own")
	}
	return Placement{Dir: filepath.Join(dir, filepath.FromSlash(antigravityConversationsDir))}, nil
}

// antigravityTurnArgs is the Args of antigravity: the CLI chooses the ID in the
// first turn.
func antigravityTurnArgs(turn Turn) []string {
	if !turn.Resume {
		return nil
	}
	return []string{"--conversation", turn.ID}
}

// antigravityFind returns the ID of the one conversation whose database is in
// fsys, the folder of the files of every conversation.
func antigravityFind(fsys fs.FS) (string, string, error) {
	files, err := regularFiles(fsys, ".", func(string) bool { return true })
	if err != nil {
		return "", "", err
	}
	id, err := antigravityIDOf(files)
	return id, "", err
}

// antigravityIDOf returns the ID of the one conversation whose database names
// holds.
func antigravityIDOf(names []string) (string, error) {
	var ids []string
	for _, name := range names {
		if id, ok := strings.CutSuffix(name, ".db"); ok && canonicalUUID(id) {
			ids = append(ids, id)
		}
	}
	switch len(ids) {
	case 0:
		return "", errors.New("agy wrote no database, so its conversation cannot continue")
	case 1:
		return ids[0], nil
	}
	return "", fmt.Errorf("agy wrote the databases of %d conversations, where a conversation step needs one", len(ids))
}

// antigravityConversationFiles returns the database of conversation id in
// fsys. It fails while a write-ahead log beside it holds changes that the
// database lacks, which a CLI that did not end as it should can leave.
func antigravityConversationFiles(fsys fs.FS, id string) ([]string, error) {
	if !canonicalUUID(id) {
		return nil, fmt.Errorf("agy conversation ID %q is no UUID", id)
	}
	name := id + ".db"
	switch info, err := fs.Lstat(fsys, name+"-wal"); {
	case err == nil && info.Size() > 0:
		return nil, fmt.Errorf("agy did not finish the database of its conversation %s", id)
	case err != nil && !errors.Is(err, fs.ErrNotExist):
		return nil, err
	}
	return regularFiles(fsys, ".", func(rel string) bool { return rel == name })
}
