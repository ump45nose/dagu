package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/dagucloud/dagu/v3/internal/cmn/fileutil"
)

// cli is the fake of Grok Build. It plays the contract scenarios only. Its
// prompt is the file of --prompt-file.
var cli dialect = &grok{}

// grok is the dialect of Grok Build: the config.toml of GROK_HOME holds the MCP
// servers and the model, whose address is the relay, with the key in the
// variable that env_key names. The stream is that of --output-format
// streaming-messages-json.
type grok struct {
	config string
}

func (g *grok) start(int) string {
	config, err := fileutil.ReadFile(filepath.Join(os.Getenv("GROK_HOME"), "config.toml"))
	check(err)
	g.config = string(config)
	prompt, err := fileutil.ReadFile(argValue("--prompt-file"))
	check(err)
	return string(prompt)
}

// setting returns the first text in the config that the group of pattern
// matches.
func (g *grok) setting(pattern string) string {
	match := regexp.MustCompile(pattern).FindStringSubmatch(g.config)
	if match == nil {
		check(fmt.Errorf("no %s in the config", pattern))
	}
	return match[1]
}

func (g *grok) server(name string) (string, headers) {
	table := `mcp_servers\.` + name + `=\{`
	return g.setting(table + `url="([^"]*)"`), headers{"Authorization": g.setting(table + `[^{}]*headers=\{Authorization="([^"]*)"`)}
}

// offered returns the name of tool that the CLI accepts, where "__" separates
// the server from its tool.
func (*grok) offered(tool string) string {
	return strings.ReplaceAll(tool, "__", "-")
}

func (g *grok) send() int {
	if model := argValue("--model"); model != "dagu" {
		check(fmt.Errorf("the model is %q and not that of the config", model))
	}
	header := http.Header{}
	header.Set("Authorization", "Bearer "+os.Getenv(g.setting(`env_key="([^"]*)"`)))
	header.Set("Anthropic-Version", "2023-06-01")
	return post(g.setting(`base_url="([^"]*)"`)+"/messages", header, map[string]any{
		"model": g.setting(`model="([^"]*)"`), "max_tokens": 16,
		"messages": []map[string]string{{"role": "user", "content": "contract"}},
	})
}

// answer prints calls, each made through the tool that calls those of an MCP
// server, and text.
func (g *grok) answer(text string, calls []toolCall) {
	fmt.Println(grokInit)
	for n, call := range calls {
		name := call.server + "__" + g.offered(call.tool)
		fmt.Printf(`{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":"call_%d","name":"use_tool","input":{"tool_name":%q,"tool_input":{}}}]}}`+"\n", n, name)
		fmt.Printf(`{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"call_%d","content":"{}","is_error":false}]}}`+"\n", n)
	}
	result, err := json.Marshal(text)
	check(err)
	emit(0, `{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":`+string(result)+`}]}}`,
		`{"type":"result","subtype":"success","is_error":false,"num_turns":1,"result":`+string(result)+`}`)
}

func (*grok) failed(status int) {
	cause, err := json.Marshal(fmt.Sprintf("Internal error: {\n  \"message\": \"API Error\",\n  \"http_status\": %d\n}", status))
	check(err)
	emit(1, grokInit, `{"type":"result","subtype":"error_during_execution","is_error":true,"num_turns":1,"errors":[`+string(cause)+`]}`)
}

// turns ends the attempt as the CLI does at the limit of --max-turns.
func (*grok) turns() {
	if argValue("--max-turns") == "" {
		check(fmt.Errorf("no --max-turns in %q", os.Args[1:]))
	}
	emit(1, grokInit, `{"type":"result","subtype":"error_max_turns","is_error":true,"num_turns":1}`)
}

// grokInit is the event system/init of a session.
const grokInit = `{"type":"system","subtype":"init","session_id":"session-1","model":"dagu","tools":["search_tool","use_tool"]}`
