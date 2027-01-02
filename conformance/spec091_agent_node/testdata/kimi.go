package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/dagucloud/dagu/v3/internal/cmn/fileutil"
)

// cli is the fake of kimi. Its prompt is its stdin. It reads the provider
// dagu and the tools that are on from the config.toml of KIMI_CODE_HOME, and
// the MCP servers from the mcp.json there, whose secrets are in the variables
// that the file names.
var cli dialect = kimi{}

// kimi is the dialect of kimi: the relay is the provider of the model of
// default_model, and the stream is that of --output-format stream-json, which
// ends with the event session.resume_hint when the run ended well. A failed
// model request tells its reason on stderr alone.
type kimi struct{}

func (kimi) start(int) string {
	if argValue("--output-format") != "stream-json" {
		check(fmt.Errorf("kimi writes no events with %q", os.Args[1:]))
	}
	agent, err := fileutil.ReadFile(argValue("--agent-file"))
	check(err)
	if !strings.Contains(string(agent), "${base_prompt}") {
		check(fmt.Errorf("the agent of kimi lacks the instructions of the CLI: %q", agent))
	}
	prompt, err := io.ReadAll(os.Stdin)
	check(err)
	return string(prompt)
}

func (kimi) server(name string) (string, headers) {
	data, err := fileutil.ReadFile(filepath.Join(os.Getenv("KIMI_CODE_HOME"), "mcp.json"))
	check(err)
	var config struct {
		MCPServers map[string]struct {
			URL     string `json:"url"`
			AuthEnv string `json:"bearerTokenEnvVar"`
		} `json:"mcpServers"`
	}
	check(json.Unmarshal(data, &config))
	server, ok := config.MCPServers[name]
	if !ok {
		check(fmt.Errorf("no MCP server %q in mcp.json", name))
	}
	if enabled := kimiSettings()["tools.enabled"]; !strings.Contains(enabled, `"mcp__`+name+`__*"`) {
		check(fmt.Errorf("the tools of the MCP server %q are off: %s", name, enabled))
	}
	return server.URL, headers{"Authorization": "Bearer " + os.Getenv(server.AuthEnv)}
}

func (kimi) send() int {
	settings := kimiSettings()
	text := func(key string) string {
		var value string
		if err := json.Unmarshal([]byte(settings[key]), &value); err != nil {
			check(fmt.Errorf("the setting %s of config.toml: %w", key, err))
		}
		return value
	}
	model := "models." + text("default_model") + "."
	provider, id := "providers."+text(model+"provider")+".", text(model+"model")
	baseURL, key := text(provider+"base_url"), os.Getenv(text(provider+"api_key_env"))
	header := http.Header{}
	messages := []map[string]string{{"role": "user", "content": "contract"}}
	switch kind := text(provider + "type"); kind {
	case "anthropic":
		header.Set("X-Api-Key", key)
		header.Set("Anthropic-Version", "2023-06-01")
		return post(baseURL+"/v1/messages", header, map[string]any{"model": id, "max_tokens": 16, "messages": messages})
	case "openai_responses":
		header.Set("Authorization", "Bearer "+key)
		return post(baseURL+"/responses", header, map[string]any{"model": id, "input": "contract"})
	case "openai":
		header.Set("Authorization", "Bearer "+key)
		return post(baseURL+"/chat/completions", header, map[string]any{"model": id, "messages": messages})
	case "google-genai":
		header.Set("X-Goog-Api-Key", key)
		return post(baseURL+"/v1beta/models/"+id+":generateContent", header, map[string]any{
			"contents": []map[string]any{{"role": "user", "parts": []map[string]string{{"text": "contract"}}}},
		})
	default:
		check(fmt.Errorf("unknown type %q of the provider", kind))
	}
	return 0
}

// underscores is a run of "_" in the name of a tool.
var underscores = regexp.MustCompile("_+")

// offered gives a tool one "_" for each run of them.
func (kimi) offered(tool string) string { return underscores.ReplaceAllString(tool, "_") }

func (kimi) answer(text string, calls []toolCall) {
	lines := []string{kimiStart}
	if len(calls) > 0 {
		var listed, results []string
		for n, call := range calls {
			listed = append(listed, fmt.Sprintf(`{"type":"function","id":"call_%d","function":{"name":"mcp__%s__%s","arguments":"{}"}}`, n, call.server, (kimi{}).offered(call.tool)))
			results = append(results, fmt.Sprintf(`{"role":"tool","tool_call_id":"call_%d","content":"ok"}`, n))
		}
		lines = append(lines, `{"role":"assistant","tool_calls":[`+strings.Join(listed, ",")+`]}`)
		lines = append(lines, results...)
	}
	data, err := json.Marshal(text)
	check(err)
	lines = append(lines, `{"role":"assistant","content":`+string(data)+`}`,
		`{"role":"meta","type":"session.resume_hint","session_id":"session_1","command":"kimi -r session_1","content":"To resume this session: kimi -r session_1"}`)
	emit(0, lines...)
}

func (kimi) failed(status int) {
	fmt.Fprintf(os.Stderr, "error: failed to run prompt: model request failed: %d\n", status)
	emit(1, kimiStart)
}

// turns sends model turns until the relay refuses one: kimi gets no limit of
// its own.
func (kimi) turns() { relayTurns() }

// kimiStart is the first line of the stream.
const kimiStart = `{"role":"meta","type":"system.version","version":"2.11.0"}`

// kimiSettings returns the settings of the config.toml of KIMI_CODE_HOME, which
// Dagu writes as one dotted key and its value on each line.
func kimiSettings() map[string]string {
	data, err := fileutil.ReadFile(filepath.Join(os.Getenv("KIMI_CODE_HOME"), "config.toml"))
	check(err)
	settings := map[string]string{}
	for line := range strings.Lines(string(data)) {
		key, value, _ := strings.Cut(strings.TrimSuffix(line, "\n"), " = ")
		settings[key] = value
	}
	return settings
}
