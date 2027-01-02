package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/dagucloud/dagu/v3/internal/cmn/fileutil"
)

// cli is the fake of agy. Its prompt is its stdin. It reads its model, its MCP
// servers, and its agent from the folder of --gemini_dir, as agy does, and the
// permission rules from the file of --settings. It gives its agent an MCP
// server only when the agent names the server and a rule allows its tools.
var cli dialect = antigravity{}

// antigravity is the dialect of agy: the relay is the Gemini API at
// GOOGLE_GEMINI_BASE_URL with the key of GEMINI_API_KEY, and the stream is that
// of --output-format stream-json.
type antigravity struct{}

func (antigravity) start(int) string {
	if argValue("--output-format") != "stream-json" {
		check(fmt.Errorf("no --output-format stream-json in %q", os.Args[1:]))
	}
	prompt, err := io.ReadAll(os.Stdin)
	check(err)
	return string(prompt)
}

func (antigravity) server(name string) (string, headers) {
	name = strings.ReplaceAll(name, "_", "-")
	var agent struct {
		MCPServers []struct {
			Name string `json:"name"`
		} `json:"mcpServers"`
		ExcludeDefaultComponents bool `json:"excludeDefaultComponents"`
	}
	data, err := fileutil.ReadFile(antigravityPath("config", "agents", argValue("--agent")+".md"))
	check(err)
	check(json.Unmarshal([]byte(strings.Split(string(data), "---\n")[1]), &agent))
	named := false
	for _, server := range agent.MCPServers {
		named = named || server.Name == name
	}
	if !named || !agent.ExcludeDefaultComponents {
		check(fmt.Errorf("the agent %s does not name the MCP server %q alone", data, name))
	}
	var rules struct {
		Permissions struct {
			Allow []string `json:"allow"`
		} `json:"permissions"`
	}
	readJSON(argValue("--settings"), &rules)
	if !slices.Contains(rules.Permissions.Allow, "mcp("+name+"/*)") {
		check(fmt.Errorf("the rules %q allow no tool of the MCP server %q", rules.Permissions.Allow, name))
	}
	var config struct {
		MCPServers map[string]struct {
			ServerURL string  `json:"serverUrl"`
			Headers   headers `json:"headers"`
		} `json:"mcpServers"`
	}
	readJSON(antigravityPath("config", "mcp_config.json"), &config)
	server, ok := config.MCPServers[name]
	if !ok {
		check(fmt.Errorf("no MCP server %q in the config", name))
	}
	return server.ServerURL, server.Headers
}

func (antigravity) send() int {
	var settings struct {
		ModelProvider      string `json:"modelProvider"`
		CustomModelsConfig struct {
			CustomModels map[string]struct {
				ModelName string `json:"modelName"`
			} `json:"customModels"`
		} `json:"customModelsConfig"`
	}
	readJSON(antigravityPath("antigravity-cli", "settings.json"), &settings)
	model, ok := strings.CutPrefix(settings.CustomModelsConfig.CustomModels[argValue("--model")].ModelName, "gemini-api://")
	if settings.ModelProvider != "gemini" || !ok {
		check(fmt.Errorf("the settings send no Gemini API key for the model %q", argValue("--model")))
	}
	header := http.Header{}
	header.Set("X-Goog-Api-Key", os.Getenv("GEMINI_API_KEY"))
	return post(os.Getenv("GOOGLE_GEMINI_BASE_URL")+"/v1beta/models/"+model+":streamGenerateContent?alt=sse", header, map[string]any{
		"contents": []map[string]any{{"role": "user", "parts": []map[string]string{{"text": "contract"}}}},
	})
}

func (antigravity) answer(text string, calls []toolCall) {
	lines := []string{initLine}
	for n, call := range calls {
		info := fmt.Sprintf(`"step_index":%d,"step_type":"tool","tool_info":{"name":%q,"parameters":{}}`,
			n+2, "mcp_"+strings.ReplaceAll(call.server, "_", "-")+"_"+call.tool)
		lines = append(lines, stepLine(`"state":"ACTIVE",`+info), stepLine(`"state":"DONE",`+info))
	}
	// The CLI writes the answer in parts, and a line end after the last one.
	runes := []rune(text)
	half := len(runes) / 2
	for _, part := range []struct{ state, text string }{{"ACTIVE", string(runes[:half])}, {"DONE", string(runes[half:]) + "\n"}} {
		data, err := json.Marshal(part.text)
		check(err)
		lines = append(lines, stepLine(fmt.Sprintf(`"state":%q,"step_index":%d,"step_type":"agent_response","text_delta":%s`, part.state, len(calls)+2, data)))
	}
	data, err := json.Marshal(text + "\n")
	check(err)
	emit(0, append(lines, `{"event":"result","result":{"conversation_id":"`+conversationID+`","status":"SUCCESS","response":`+string(data)+
		`,"duration_seconds":0.05,"num_turns":1,"usage":{"input_tokens":80,"output_tokens":13,"total_tokens":93}}}`)...)
}

// failed prints the result of a model request that got status, and exits with
// 1.
func (antigravity) failed(status int) {
	emit(1, initLine, fmt.Sprintf(`{"event":"result","result":{"conversation_id":%q,"status":"ERROR","response":"",`+
		`"error":"agent executor error: generating and executing: Error %d, Message: refused, Status: , Details: []","finished_reason":"error"}}`, conversationID, status))
}

// turns ends the attempt at the request that the relay refuses.
func (antigravity) turns() { relayTurns() }

// antigravityPath returns the path of a file in the folder of --gemini_dir,
// which the CLI takes in one argument with its value.
func antigravityPath(names ...string) string {
	for _, arg := range os.Args {
		if dir, ok := strings.CutPrefix(arg, "--gemini_dir="); ok {
			return filepath.Join(append([]string{dir}, names...)...)
		}
	}
	check(fmt.Errorf("no --gemini_dir in %q", os.Args[1:]))
	return ""
}

// readJSON reads the JSON file path into v.
func readJSON(path string, v any) {
	data, err := fileutil.ReadFile(path)
	check(err)
	check(json.Unmarshal(data, v))
}

// stepLine returns the event of a step with fields.
func stepLine(fields string) string {
	return `{"event":"step_update","step_update":{"conversation_id":"` + conversationID + `",` + fields + `}}`
}

const (
	conversationID = "ed1106d1-9f33-48c4-b342-e238f2dea63c"
	initLine       = `{"event":"init","conversation_id":"` + conversationID + `","init":{"model":"dagu","cwd":"/work","tools":["read_file"],"permission_mode":"request-review"}}`
)
