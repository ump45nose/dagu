// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

//go:build !windows

package harness

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/dagucloud/dagu/v3/internal/ir"
	dockerexec "github.com/dagucloud/dagu/v3/internal/runtime/builtin/docker"
	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeKimi writes its events when it is asked for them, and otherwise the text
// format of Kimi Code, which is not the reply. It fails for the model fail.
const fakeKimi = `#!/bin/sh
cat > /dev/null
case " $* " in
*' --output-format stream-json '*) cat <<'EVENTS'
{"role":"meta","type":"system.version","version":"2.11.0"}
{"role":"assistant","content":"I look.","tool_calls":[{"type":"function","id":"c","function":{"name":"Bash","arguments":"{\"command\":\"ls\"}"}}]}
{"role":"tool","tool_call_id":"c","content":"a.go"}
{"role":"assistant","content":"Done:\n  OK"}
EVENTS
;;
*) printf '• I look.\n\n• Done:\n    OK\n' ;;
esac
case " $* " in *' fail '*) echo 'error: no model' >&2; exit 1 ;; esac
`

// Stdout holds the reply of kimi alone wherever the CLI runs, and what the CLI
// writes when the step chooses the format.
func TestKimiReply(t *testing.T) {
	bin := writeHarnessTestBinary(t, "kimi", fakeKimi)
	daemon := newExecDaemon(t, filepath.Dir(bin))
	t.Setenv(dockerexec.ContainerRuntimeEnv, string(ir.ContainerRuntimePodman))
	t.Setenv(dockerexec.PodmanDaemonHostEnv, daemon)
	shared, err := dockerexec.InitializeClient(t.Context(), &dockerexec.Config{DaemonHost: daemon, ContainerName: "ctr"})
	require.NoError(t, err)
	t.Cleanup(func() { shared.Close(context.Background()) })

	harnessStep := func(args []string) ir.Step {
		config := map[string]any{"provider": "kimi", ir.HarnessArgsKey: args}
		return ir.Step{Name: "review", ExecutorConfig: ir.ExecutorConfig{Type: "harness", Config: config}, Commands: []ir.CommandEntry{{Command: "Review."}}}
	}
	for place, tc := range map[string]struct {
		step func(args []string) ir.Step
		dag  ir.DAG
	}{
		"Host": {step: harnessStep},
		"StepContainer": {step: func(args []string) ir.Step {
			step := harnessStep(args)
			step.Container = &ir.Container{Exec: "ctr"}
			return step
		}},
		"DAGContainer": {step: harnessStep, dag: ir.DAG{Container: &ir.Container{Exec: "ctr"}}},
	} {
		t.Run(place, func(t *testing.T) {
			run := func(args ...string) (string, error) {
				step, dag := tc.step(args), tc.dag
				ctx := newHarnessTestContext(t, &dag, step, "PATH="+filepath.Dir(bin)+":/usr/bin:/bin")
				kimi, err := newHarness(dockerexec.WithContainerClient(ctx, shared), step)
				require.NoError(t, err)
				var stdout strings.Builder
				kimi.SetStdout(&stdout)
				kimi.SetStderr(io.Discard)
				err = kimi.Run(dockerexec.WithContainerClient(ctx, shared))
				return stdout.String(), err
			}
			stdout, err := run("-m", "k2")
			require.NoError(t, err)
			assert.Equal(t, "Done:\n  OK\n", stdout)

			stdout, err = run("--output-format", "text")
			require.NoError(t, err)
			assert.Equal(t, "• I look.\n\n• Done:\n    OK\n", stdout)

			_, err = run("-m", "fail")
			require.Error(t, err)
		})
	}
}

// newExecDaemon starts a container daemon whose one container, ctr, runs each
// command on the host with bin as its PATH, and returns its address.
func newExecDaemon(t *testing.T, bin string) string {
	t.Helper()
	var command atomic.Pointer[[]string]
	var exitCode atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch _, path, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/"); r.Method + " " + path {
		case "GET info":
			_, _ = io.WriteString(w, `{"OSType":"linux","Architecture":"x86_64"}`)
		case "GET containers/ctr/json":
			_, _ = io.WriteString(w, `{"Id":"ctr","State":{"Running":true},"Config":{}}`)
		case "POST containers/ctr/exec":
			var config struct{ Cmd []string }
			if err := json.NewDecoder(r.Body).Decode(&config); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			command.Store(&config.Cmd)
			_, _ = io.WriteString(w, `{"Id":"run"}`)
		case "POST exec/run/start":
			_, _ = io.Copy(io.Discard, r.Body)
			conn, stdin, err := http.NewResponseController(w).Hijack()
			if err != nil {
				t.Errorf("take over the connection: %v", err)
				return
			}
			defer func() { _ = conn.Close() }()
			_, _ = io.WriteString(conn, "HTTP/1.1 101 UPGRADED\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n\r\n")
			args := *command.Load()
			cmd := exec.Command(filepath.Join(bin, args[0]), args[1:]...)
			cmd.Stdin = stdin
			stdout, err := cmd.Output()
			if err != nil && cmd.ProcessState == nil {
				t.Errorf("run the command: %v", err)
				return
			}
			exitCode.Store(int64(cmd.ProcessState.ExitCode()))
			// The frame of stdout has its size in the last four bytes of the header.
			header := binary.BigEndian.AppendUint32([]byte{byte(stdcopy.Stdout), 0, 0, 0}, uint32(len(stdout)))
			_, _ = conn.Write(append(header, stdout...))
		case "GET exec/run/json":
			_, _ = fmt.Fprintf(w, `{"ID":"run","ContainerID":"ctr","Running":false,"ExitCode":%d}`, exitCode.Load())
		default:
			if !strings.HasSuffix(r.URL.Path, "/_ping") {
				http.Error(w, "unexpected request: "+r.Method+" "+r.URL.Path, http.StatusNotFound)
			}
		}
	}))
	t.Cleanup(server.Close)
	return "tcp://" + server.Listener.Addr().String()
}
