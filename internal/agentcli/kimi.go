// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

package agentcli

import (
	"encoding/json"
	"fmt"
	"math"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/dagucloud/dagu/v3/internal/connection"
	"github.com/dagucloud/dagu/v3/internal/ir"
)

// The provider kimi runs Kimi Code. With -p it runs each tool that its
// configuration does not deny without asking, and refuses its permission
// options.
func init() {
	define(CLI{
		Name: "kimi",
		Harness: Invocation{
			Binary:     "kimi",
			PrefixArgs: []string{"-p", "--stdin"},
			Prompt:     Prompt{Mode: ir.HarnessPromptModeStdin},
		},
		SkillAgent: &SkillAgent{ID: "kimi-code-cli"},
		Model: &ModelAdapter{
			Protocols: []connection.Protocol{
				connection.ProtocolAnthropicMessages, connection.ProtocolOpenAIResponses,
				connection.ProtocolOpenAIChat, connection.ProtocolGeminiGenerateContent,
			},
			// The Gemini API gets xhigh and max as high.
			ProtocolEfforts: map[connection.Protocol][]string{
				connection.ProtocolGeminiGenerateContent: {"low", "medium", "high"},
			},
			HostCheck: checkKimiHost,
			Environ:   kimiEnvironment,
			Files:     kimiConfig,
		},
		Live: &Live{
			Args:       []string{"--output-format", "stream-json"},
			Format:     Refusal{"outputformat"},
			Activities: kimiActivities,
			Text:       kimiText,
			// The text format writes every message of the agent, each with a
			// bullet and its other lines indented.
			Required: true,
		},
		MCP: &MCP{
			Prefix:      mcpToolPrefix,
			MaxToolName: 64,
			OfferedName: kimiOfferedName,
			Deliver:     kimiDeliver,
			Harness: &MCPHarness{
				// The definition of an agent can turn tools off.
				Refused: Refusal{"yolo", "yes", "autoapprove", "auto", "plan", "agent", "agentfile"},
				Deliver: kimiDeliver,
				// With -p, the CLI asks for no tool.
				Approve: func([]Server) []string { return nil },
			},
		},
		Agent: &Driver{
			SystemDirs:    []string{kimiSystemDir},
			Build:         kimiCommand,
			Read:          parseKimiStream,
			Activities:    kimiActivities,
			System:        true,
			Tools:         &kimiTools,
			Skills:        SkillTools{},
			Turns:         RelayTurns{IsTurn: everyRequest},
			BridgeMissed:  bridgeUnreached,
			GatewayMissed: gatewayUnreached,
			ToolCalls:     kimiToolCalls,
		},
		Conversation: &Conversation{
			Find:        kimiFind,
			IDOf:        kimiIDOf,
			Place:       kimiConversationPlace,
			RealWorkDir: true,
			Files:       kimiConversationFiles,
			Rewrite:     kimiRewrite,
			Args:        kimiTurnArgs,
			// An agent belongs to a new session, and --environment and
			// --worktree run the session in another folder.
			Refused: Refusal{
				"session", "resume", "continue", "agent", "agentfile", "environment", "environmentcwd", "worktree", "worktreebase",
			},
		},
		HarnessConnection: true,
		Sandbox:           &Sandbox{Release: &kimiRelease},
	})
}

// kimiRelease is the Linux build of Kimi Code that Moonshot AI publishes, with
// the digests of its release. It needs glibc and libstdc++.
var kimiRelease = Release{
	Version: kimiVersion,
	Builds: []Build{
		{
			Arch: "amd64", Libc: LibcGNU, URL: kimiBuildURL + "kimi-code-linux-x64.tar.gz", Program: "kimi",
			SHA256: "1de24a5bee0aa92459ff7a9e00a41043cf6f3e1b84e7e624b5c7dcfd866cefba",
		},
		{
			Arch: "arm64", Libc: LibcGNU, URL: kimiBuildURL + "kimi-code-linux-arm64.tar.gz", Program: "kimi",
			SHA256: "027d3d738d27291fb8955f003233e9afeb00e1d9bea403005ddca40233660670",
		},
	},
}

const (
	// kimiVersion is the version of kimiRelease.
	kimiVersion = "2.11.0"
	// kimiBuildURL is the address of the files of kimiRelease.
	kimiBuildURL = "https://github.com/MoonshotAI/kimi-code/releases/download/%40moonshot-ai/kimi-code%40" + kimiVersion + "/"
)

// The kimi adapter of Spec 093 "Adapters": an attempt of kimi on a model
// connection uses the provider dagu of its config.toml, which points at the
// relay of the attempt and reads the relay secret from a variable. The config
// directory of the attempt is its KIMI_CODE_HOME, which holds no login and no
// setting but those of the adapter.

const (
	// kimiHomeEnv names the folder of the settings, the login, the MCP servers
	// and the sessions of the CLI.
	kimiHomeEnv = "KIMI_CODE_HOME"
	// kimiShellEnv names the shell program of the CLI on Windows, which
	// changes no route or credential, so the step's value stays.
	kimiShellEnv = "KIMI_SHELL_PATH"
	// kimiConfigFile is the file of the home that holds the settings.
	kimiConfigFile = "config.toml"
	// kimiModel is the name of the provider and of the model of config.toml
	// that stand for the relay.
	kimiModel = "dagu"
)

// kimiProviderTypes maps a protocol to the type of the provider of
// config.toml that speaks it.
var kimiProviderTypes = map[connection.Protocol]string{
	connection.ProtocolAnthropicMessages:     "anthropic",
	connection.ProtocolOpenAIResponses:       "openai_responses",
	connection.ProtocolOpenAIChat:            "openai",
	connection.ProtocolGeminiGenerateContent: "google-genai",
}

// kimiRouteEnvPrefixes start the names of the variables that give the CLI a
// model, a route, a credential or a header, in upper case. The CLI reads some
// of them beside the provider of config.toml.
var kimiRouteEnvPrefixes = []string{"KIMI_", "ANTHROPIC_", "OPENAI_", "GEMINI_", "GOOGLE_", "VERTEXAI_"}

// kimiEnvironment returns env with the relay secret as the only credential of
// kimi and home as its KIMI_CODE_HOME. It drops each variable of the route in
// any letter case, as Windows reads them. The relay's address is in the
// config.toml of the home.
func kimiEnvironment(env []string, _ Route, secret, home string) []string {
	out := make([]string, 0, len(env)+4)
	for _, entry := range env {
		key, _, _ := strings.Cut(entry, "=")
		key = strings.ToUpper(key)
		if key == relayKeyEnv || key != kimiShellEnv && slices.ContainsFunc(kimiRouteEnvPrefixes, func(prefix string) bool { return strings.HasPrefix(key, prefix) }) {
			continue
		}
		out = append(out, entry)
	}
	return append(LoopbackNoProxy(out), kimiHomeEnv+"="+home, relayKeyEnv+"="+secret)
}

// kimiConfig is the Files of kimi: the config.toml of the home of an attempt
// on route.
func kimiConfig(route Route) map[string][]byte {
	return map[string][]byte{kimiConfigFile: tomlDocument(kimiConnectionSettings(route))}
}

// kimiConnectionSettings returns the settings of an attempt on route. The CLI
// sends no telemetry, asks its vendor for no instructions, and sends each
// model request once, since Dagu decides the retries. It requires the context
// size of a model, and compacts the history too when the model refuses a request
// as too long. Without capabilities, a model that it does not know would take no
// images, and would get its thinking turned off, which some models refuse.
func kimiConnectionSettings(route Route) []string {
	settings := []string{
		"default_model = " + tomlString(kimiModel),
		"telemetry = false",
		"cloud_instructions = false",
		"loop_control.max_attempts_per_step = 1",
		"providers." + kimiModel + ".type = " + tomlString(kimiProviderTypes[route.Protocol]),
		"providers." + kimiModel + ".base_url = " + tomlString(route.BaseURL),
		"providers." + kimiModel + ".api_key_env = " + tomlString(relayKeyEnv),
		"models." + kimiModel + ".provider = " + tomlString(kimiModel),
		"models." + kimiModel + ".model = " + tomlString(route.Model),
		"models." + kimiModel + ".max_context_size = 262144",
		"models." + kimiModel + `.capabilities = ["image_in", "thinking"]`,
	}
	if route.Effort != "" {
		settings = append(settings, "thinking.effort = "+tomlString(route.Effort))
	}
	return settings
}

// kimiSystemDir is the folder of the system that kimi reads on Linux, which
// holds the policy of an organization.
const kimiSystemDir = "/etc/kimi/code"

// kimiHostPolicy returns the folder of the policy of an organization that kimi
// reads on this OS. Its settings, instructions and hooks rank above those of
// the attempt, and no switch of the CLI skips them.
func kimiHostPolicy() string {
	switch runtime.GOOS {
	case "darwin":
		return "/Library/Application Support/Kimi/Code"
	case "windows":
		return `C:\Program Files\Kimi\Code`
	}
	return kimiSystemDir
}

// checkKimiHost is the HostCheck of kimi: the policy of an organization can
// change the model route, the tools or the system text of the attempt.
func checkKimiHost() error {
	path, err := firstHostConfig([]string{kimiHostPolicy()})
	if err != nil {
		return fmt.Errorf("check the managed policy of kimi on the host: %w", err)
	}
	if path != "" {
		return fmt.Errorf("kimi reads %s of the host, which can change the model route, the tools or the instructions of the CLI; a kimi step on a model connection does not run while it exists", path)
	}
	return nil
}

// The kimi driver of Spec 091, "The provider kimi": `kimi -p --stdin
// --output-format stream-json` reads the prompt from stdin and writes one JSON
// event per line. The CLI reads one settings file, so an attempt runs in a home
// of its own in its config directory, whose settings add the tools and the
// shell patterns of the step to those of the adapter. The tool bridge also
// serves the skills of the step, which the system text lists.

const (
	// kimiAgentHome is the home of an agent.run attempt, in its config
	// directory.
	kimiAgentHome = "agent"
	// kimiMCPFile is the file of the home that holds the MCP servers.
	kimiMCPFile = "mcp.json"
	// kimiAgentFile is the file of the home that defines the agent of an
	// attempt.
	kimiAgentFile = "dagu.md"
	// kimiShellTool is the shell tool of the CLI.
	kimiShellTool = "Bash"
	// kimiMCPWait is how long, in milliseconds, the CLI waits for its MCP
	// servers before its first model request.
	kimiMCPWait = 30000
	// kimiCallCeiling is the longest time limit, in milliseconds, of the CLI
	// for one call of a tool of an MCP server.
	kimiCallCeiling = math.MaxInt32
)

// kimiTools are the built-in tools of the CLI for each tool of Spec 090.
var kimiTools = ToolControl{
	Builtin: map[string][]string{
		"read": {"Read"}, "write": {"Write"}, "edit": {"Edit"}, "search": {"Grep", "Glob"}, "shell": {kimiShellTool},
	},
}

// kimiServerAuthEnv names, for each loopback MCP server, the variable from
// which the CLI reads the secret of the server, so no file holds it. A name
// that starts with DAGU_ would not reach the process of an agent step.
var kimiServerAuthEnv = map[string]string{BridgeServer: "TOOL_BRIDGE_AUTH", GatewayServer: "MCP_GATEWAY_AUTH"}

// kimiCommand is the Build of kimi: the command of an attempt for in, whose
// home it writes. HOME leads there too, since the CLI reads instructions,
// skills and agents of the user in ~/.agents, whatever its settings.
func kimiCommand(in Input) (Command, error) {
	servers, err := kimiServers(in.Servers)
	if err != nil {
		return Command{}, err
	}
	files := map[string][]byte{kimiConfigFile: tomlDocument(kimiAgentSettings(in)), kimiMCPFile: servers}
	home := filepath.Join(in.ConfigDir, kimiAgentHome)
	args := append(slices.Clone(in.Args), "-p", "--stdin", "--output-format", "stream-json",
		// The folder of the skills in the empty home, in place of those of
		// the project.
		"--skills-dir", filepath.Join(home, "skills"))
	prompt := in.Prompt
	if kimiGoalPrompt.MatchString(prompt) {
		prompt = "Task:\n" + prompt
	}
	if in.Turn != nil && in.Turn.Resume {
		// kimiRewrite puts the system text in the log of the session, which
		// keeps the definition of its agent.
		args = append(args, kimiTurnArgs(*in.Turn)...)
	} else {
		files[kimiAgentFile] = kimiAgentDefinition(strings.TrimSuffix(in.System, in.SkillList), in.SkillList)
		args = append(args, "--agent-file", filepath.Join(home, kimiAgentFile))
	}
	for name, content := range files {
		if _, err := in.Files.Private(path.Join(kimiAgentHome, name), content); err != nil {
			return Command{}, fmt.Errorf("write %s of kimi: %w", name, err)
		}
	}
	return Command{
		Args: args,
		Env: []string{
			kimiHomeEnv + "=" + home,
			"HOME=" + in.ConfigDir,
			"USERPROFILE=" + in.ConfigDir,
			// The CLI would end an agent that repeats a call as a success.
			"KIMI_CODE_REPEAT_BREAKER=0",
		},
		Stdin: []byte(prompt),
	}, nil
}

// kimiGoalPrompt matches a prompt that the CLI reads as its command /goal,
// which sends the agent new requests until the model ends the goal. The CLI
// takes the white space of JavaScript.
var kimiGoalPrompt = regexp.MustCompile(`^[\s\v\p{Z}\x{feff}]*/goal([\s\v\p{Z}\x{feff}]|$)`)

// kimiSystemStart is the line between the instructions of the CLI and the system
// text of the step, by which a later turn of a conversation finds that text. The
// last such line counts, since the instructions of the CLI hold files of the
// project. In a session that harness.run started without a system text, such a
// line of a file costs the instructions after it.
const kimiSystemStart = "<!-- The system text of the Dagu step: -->"

// kimiSkillsStart is the line between the system text of the step and the list
// of its skills, which each turn has anew.
const kimiSkillsStart = "<!-- The skills of the Dagu step: -->"

// kimiOwnLines puts a second space in the two lines, to keep them out of the
// texts of a step.
var kimiOwnLines = strings.NewReplacer(
	kimiSystemStart, strings.Replace(kimiSystemStart, " ", "  ", 1), kimiSkillsStart, strings.Replace(kimiSkillsStart, " ", "  ", 1))

// kimiSystemText returns system, the system text of a step, and skills, the list
// of its skills or "", each after its line.
func kimiSystemText(system, skills string) string {
	text := kimiSystemStart + "\n" + kimiOwnLines.Replace(system)
	if skills != "" {
		text = strings.TrimRight(text, "\n") + "\n\n" + kimiSkillsStart + "\n" + kimiOwnLines.Replace(skills)
	}
	return text
}

// kimiAgentDefinition returns the definition of the agent of an attempt, whose
// instructions are those of the CLI with system and skills after them. Without
// one, a file of the project could replace the instructions of the CLI.
func kimiAgentDefinition(system, skills string) []byte {
	// The CLI replaces a variable that it knows, and ${role_additional} is
	// empty here.
	text := strings.ReplaceAll(kimiSystemText(system, skills), "${", "$${role_additional}{")
	return []byte("---\nname: dagu\ndescription: The agent of a Dagu step\n---\n\n${base_prompt}\n\n" + text + "\n")
}

// kimiAgentSettings returns the settings of an attempt for in: those of the
// adapter, and the tools and the shell patterns of the step. The CLI offers no
// other tool and refuses a call of one.
func kimiAgentSettings(in Input) []string {
	var builtin ir.BuiltinTools
	if in.Tools != nil && in.Tools.Builtin != nil {
		builtin = *in.Tools.Builtin
	}
	// The CLI turns on every tool for an empty list, so the list always has the
	// tools of the bridge, which the CLI has only with a bridge.
	enabled := []string{tomlString(mcpToolPrefix(BridgeServer) + "*"), tomlString(mcpToolPrefix(GatewayServer) + "*")}
	for _, name := range kimiTools.Settings(&builtin) {
		enabled = append(enabled, tomlString(name))
	}
	settings := append(kimiConnectionSettings(in.Route),
		// The CLI lists its own skills in its system text, which the agent has
		// no tool to read.
		"builtin_product_skills = false",
		"tools.enabled = ["+strings.Join(enabled, ", ")+"]",
		// The agent cannot change its own tools while it runs.
		"watch.enabled = false",
	)
	if builtin.Shell != nil {
		var rules []string
		for _, pattern := range kimiShellDenied(builtin.Shell) {
			rules = append(rules, "{ decision = \"deny\", pattern = "+tomlString(kimiShellTool+"("+pattern+")")+" }")
		}
		settings = append(settings, "permission.rules = ["+strings.Join(rules, ", ")+"]")
	}
	return settings
}

// What a "*" of a shell pattern stands for in a pattern of the CLI, a glob in
// which a plain "*" does not match "/". In a pattern of allow it is any text
// without an operator, a variable or a line end, by which the shell runs
// another command.
const (
	kimiAnyAllowed = "*([\t -#%'*-:=?-_a-{}~\u0080-\uffff])"
	kimiAnyDenied  = "*([\u0001-\uffff])"
)

// kimiShellDenied returns the patterns of the CLI for the commands that shell
// does not allow: every command that no pattern of Allow matches, and each
// pattern of Deny. The CLI runs a command that no rule denies.
//
// The CLI matches a command that starts with "./" a second time without it. So
// a pattern of Allow, such as "git status", would also allow the program git of
// the working directory, and the second pattern denies each command with "./"
// that no pattern of Allow matches as it is written. A pattern of Deny matches
// both forms.
func kimiShellDenied(shell *ir.BuiltinShell) []string {
	allowed := kimiShellGlob(shell.Allow, kimiAnyAllowed)
	denied := []string{"!" + allowed, "(?=" + kimiLiteral("./") + ")(?!" + allowed + "(?![\u0001-\uffff]))" + kimiAnyDenied}
	if len(shell.Deny) > 0 {
		denied = append(denied, kimiShellGlob(shell.Deny, kimiAnyDenied))
	}
	return denied
}

// kimiShellGlob returns the pattern of the CLI for the commands that one of
// patterns, shell patterns of Spec 090, matches, with wildcard for each "*". A
// final " *", any arguments, also matches no argument.
func kimiShellGlob(patterns []string, wildcard string) string {
	var globs []string
	for _, pattern := range patterns {
		glob := strings.ReplaceAll(kimiLiteral(pattern), kimiLiteral("*"), wildcard)
		globs = append(globs, glob)
		if command, ok := strings.CutSuffix(glob, kimiLiteral(" ")+wildcard); ok {
			globs = append(globs, command)
		}
	}
	return "@(" + strings.Join(globs, "|") + ")"
}

// kimiLiteral returns the pattern of the CLI that matches only text. It writes
// each character but a letter or a digit as the escapes \uXXXX of a regular
// expression, which the globs of the CLI become. The globs give a quote, a
// backslash and "./" a meaning of their own, also behind a backslash.
func kimiLiteral(text string) string {
	var b strings.Builder
	for _, unit := range utf16.Encode([]rune(text)) {
		if unit < utf8.RuneSelf && (unicode.IsLetter(rune(unit)) || unicode.IsDigit(rune(unit))) {
			b.WriteByte(byte(unit))
		} else {
			fmt.Fprintf(&b, `\u%04x`, unit)
		}
	}
	return b.String()
}

// kimiMCPServer is a loopback MCP server in the MCP file of an attempt.
type kimiMCPServer struct {
	Transport string `json:"transport"`
	URL       string `json:"url"`
	AuthEnv   string `json:"bearerTokenEnvVar"`
	// Deferred false offers the model the tools of the server from its first
	// request on.
	Deferred bool `json:"deferred"`
	// CallTimeout is the time limit of one call, in milliseconds.
	CallTimeout int64 `json:"toolTimeoutMs"`
}

// kimiServers returns the MCP file of an attempt with servers.
func kimiServers(servers []Server) ([]byte, error) {
	entries := make(map[string]kimiMCPServer, len(servers))
	for _, server := range servers {
		auth, ok := kimiServerAuthEnv[server.Name]
		if !ok {
			return nil, fmt.Errorf("kimi takes no MCP server %q", server.Name)
		}
		entries[server.Name] = kimiMCPServer{
			Transport: "http", URL: server.URL, AuthEnv: auth, CallTimeout: kimiCallTimeout(server.CallTimeout),
		}
	}
	return json.Marshal(map[string]any{"mcpServers": entries})
}

// kimiCallTimeout returns the time limit of the CLI for one call of a tool:
// limit, the timeout of the step, rounded up to a millisecond, or
// kimiCallCeiling for none or a longer one.
func kimiCallTimeout(limit time.Duration) int64 {
	if limit <= 0 {
		return kimiCallCeiling
	}
	return min((limit + time.Millisecond - 1).Milliseconds(), kimiCallCeiling)
}

// kimiDeliver is the Deliver of kimi: the MCP file of the config directory of
// the attempt, the home of a harness.run attempt, and the secrets of servers.
func kimiDeliver(servers []Server, files Files) (Delivery, error) {
	content, err := kimiServers(servers)
	if err != nil {
		return Delivery{}, err
	}
	if _, err := files.Private(kimiMCPFile, content); err != nil {
		return Delivery{}, fmt.Errorf("write %s of kimi: %w", kimiMCPFile, err)
	}
	delivery := Delivery{Env: []string{fmt.Sprintf("KIMI_MCP_STARTUP_WAIT_MS=%d", kimiMCPWait)}}
	for _, server := range servers {
		delivery.Env = append(delivery.Env, kimiServerAuthEnv[server.Name]+"="+server.Secret)
	}
	return delivery, nil
}
