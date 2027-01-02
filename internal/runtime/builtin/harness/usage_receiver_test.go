// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

package harness

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	collogs "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	logspb "go.opentelemetry.io/proto/otlp/logs/v1"
	"google.golang.org/protobuf/proto"

	"github.com/dagucloud/dagu/v3/internal/ir"
	"github.com/dagucloud/dagu/v3/internal/runtime"
	"github.com/dagucloud/dagu/v3/internal/runtime/modelusage"
)

// A CLI on its own sign-in exports a log event for each model request to the
// receiver of its attempt, and the step keeps the usage of each under the
// CLI's name. A CLI that exports none is not reported. The CLI exports
// uncompressed, whatever compression the operator set for OTLP. The export
// writes numbers as claude does, and as OTLP's JSON allows.
func TestOwnSignInUsage(t *testing.T) {
	t.Parallel()
	const export = `{"resourceLogs":[{"scopeLogs":[{"logRecords":[
		{"attributes":[{"key":"event.name","value":{"stringValue":"user_prompt"}}]},
		{"attributes":[
			{"key":"event.name","value":{"stringValue":"api_request"}},
			{"key":"model","value":{"stringValue":"claude-haiku-5-5"}},
			{"key":"input_tokens","value":{"intValue":"2"}},
			{"key":"cache_read_tokens","value":{"intValue":12023}},
			{"key":"output_tokens","value":{"doubleValue":4}}
		]}
	]}]}]}`
	tests := map[string]struct {
		export string
		want   *ir.StepModelUsage
	}{
		"exported": {export: export, want: &ir.StepModelUsage{Models: []ir.ModelUsage{{
			Provider: "claude", Model: "claude-haiku-5-5", Calls: 1, InputTokens: 12025, CachedInputTokens: 12023, OutputTokens: 4,
		}}}},
		"none": {want: &ir.StepModelUsage{NotReported: "claude"}},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			run, err := setUpCLI(t, "claude", map[string]any{"provider": "claude"}, nil,
				runtime.WithEnvVars("OTEL_EXPORTER_OTLP_COMPRESSION=gzip"))
			require.NoError(t, err)
			meter := modelusage.NewMeter(nil)
			env, done := run.start(t, modelusage.WithMeter(run.ctx, meter))
			assert.Equal(t, "none", env["OTEL_EXPORTER_OTLP_LOGS_COMPRESSION"])
			if tt.export != "" {
				resp, err := http.Post(env["OTEL_EXPORTER_OTLP_LOGS_ENDPOINT"], "application/json", strings.NewReader(tt.export))
				require.NoError(t, err)
				_ = resp.Body.Close()
				assert.Equal(t, http.StatusOK, resp.StatusCode)
			}
			run.exit(t, "0")
			require.NoError(t, <-done)
			assert.Equal(t, tt.want, meter.Snapshot())
		})
	}
}

// The receiver reads an export in protobuf and in gzip as it reads JSON. What a
// small compressed export unpacks to has the same bound as an uncompressed one.
func TestUsageReceiverEncodings(t *testing.T) {
	t.Parallel()
	text := func(key, value string) *commonpb.KeyValue {
		return &commonpb.KeyValue{Key: key, Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: value}}}
	}
	export, err := proto.Marshal(&collogs.ExportLogsServiceRequest{ResourceLogs: []*logspb.ResourceLogs{{
		ScopeLogs: []*logspb.ScopeLogs{{LogRecords: []*logspb.LogRecord{{
			EventName:  "api_request",
			Attributes: []*commonpb.KeyValue{text("model", "m"), text("output_tokens", "7")},
		}}}},
	}}})
	require.NoError(t, err)
	zipped := func(data []byte) []byte {
		var out bytes.Buffer
		w := gzip.NewWriter(&out)
		_, _ = w.Write(data)
		require.NoError(t, w.Close())
		return out.Bytes()
	}
	for name, tc := range map[string]struct {
		encoding string
		body     []byte
		status   int
	}{
		"plain":     {"", export, http.StatusOK},
		"gzip":      {"gzip", zipped(export), http.StatusOK},
		"case":      {"GZIP", zipped(export), http.StatusOK},
		"too large": {"gzip", zipped(make([]byte, maxUsageExport+1)), http.StatusRequestEntityTooLarge},
		"malformed": {"", []byte("{}"), http.StatusBadRequest},
		"no gzip":   {"gzip", export, http.StatusBadRequest},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			meter := modelusage.NewMeter(nil)
			r := startUsageReceiver(modelusage.WithMeter(t.Context(), meter), cliConfig(t, "claude"), io.Discard)
			t.Cleanup(r.close)
			req, err := http.NewRequest(http.MethodPost, r.endpoint, bytes.NewReader(tc.body))
			require.NoError(t, err)
			req.Header.Set("Content-Type", "Application/X-Protobuf; charset=utf-8")
			if tc.encoding != "" {
				req.Header.Set("Content-Encoding", tc.encoding)
			}
			resp, err := http.DefaultClient.Do(req)
			require.NoError(t, err)
			_ = resp.Body.Close()
			assert.Equal(t, tc.status, resp.StatusCode)
			if tc.status != http.StatusOK {
				assert.Nil(t, meter.Snapshot())
				return
			}
			assert.Equal(t, usageProtobuf, resp.Header.Get("Content-Type"))
			assert.Equal(t, []ir.ModelUsage{{Provider: "claude", Model: "m", Calls: 1, OutputTokens: 7}}, meter.Snapshot().Models)
		})
	}
}

// The receiver takes an export only with the secret of its attempt, and bounds
// what an agent that exports what it likes adds to the record of the step.
func TestUsageReceiverBounds(t *testing.T) {
	t.Parallel()
	meter := modelusage.NewMeter(nil)
	r := startUsageReceiver(modelusage.WithMeter(t.Context(), meter), cliConfig(t, "claude"), io.Discard)
	t.Cleanup(r.close)
	post := func(address string, models ...string) int {
		t.Helper()
		records := make([]string, len(models))
		for i, model := range models {
			records[i] = fmt.Sprintf(`{"eventName":"api_request","attributes":[{"key":"model","value":{"stringValue":%q}},
				{"key":"input_tokens","value":{"intValue":"-5"}},{"key":"output_tokens","value":{"intValue":"7"}}]}`, model)
		}
		body := `{"resourceLogs":[{"scopeLogs":[{"logRecords":[` + strings.Join(records, ",") + `]}]}]}`
		resp, err := http.Post(address, "application/json", strings.NewReader(body))
		require.NoError(t, err)
		_ = resp.Body.Close()
		return resp.StatusCode
	}

	address, err := url.Parse(r.endpoint)
	require.NoError(t, err)
	assert.Equal(t, http.StatusNotFound, post("http://"+address.Host+usageLogsPath, "no-secret"))
	assert.Nil(t, meter.Snapshot())

	models := []string{strings.Repeat("m", maxUsageModelName+1)}
	for i := range maxUsageModels + 1 {
		models = append(models, fmt.Sprintf("model-%02d", i))
	}
	assert.Equal(t, http.StatusOK, post(r.endpoint, models...))
	assert.Equal(t, http.StatusOK, post(r.endpoint, "model-00"))
	used := meter.Snapshot().Models
	require.Len(t, used, maxUsageModels)
	assert.Equal(t, ir.ModelUsage{Provider: "claude", Model: "model-00", Calls: 2, OutputTokens: 14}, used[0])
}
