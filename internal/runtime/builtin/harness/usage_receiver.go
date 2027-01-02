// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

package harness

import (
	"cmp"
	"compress/gzip"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	collogs "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	logspb "go.opentelemetry.io/proto/otlp/logs/v1"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/dagucloud/dagu/v3/internal/agentcli"
	"github.com/dagucloud/dagu/v3/internal/ir"
	"github.com/dagucloud/dagu/v3/internal/runtime/modelusage"
)

const (
	// usageLogsPath is the path below the secret of the attempt where the
	// receiver takes OTLP log exports.
	usageLogsPath = "/v1/logs"
	// usageProtobuf is the media type of an export in the binary encoding of
	// OTLP. Any other export is in JSON.
	usageProtobuf = "application/x-protobuf"
	// maxUsageExport bounds the body of one export, and usageExportTimeout
	// the time to send it.
	maxUsageExport     = 8 << 20
	usageExportTimeout = 10 * time.Second
	// maxUsageModels and maxUsageModelName bound the models that one attempt
	// adds to the record of the step, and the name of each. The exports come
	// from the agent's side, which can send what it likes.
	maxUsageModels    = 64
	maxUsageModelName = 256
	// usageSettleTimeout bounds the wait for the exports in flight when the
	// CLI has exited.
	usageSettleTimeout = 5 * time.Second
)

// usageReceiver is the loopback OTLP receiver of an attempt of a CLI on its
// own sign-in (Spec 093 "Runs"). The CLI exports a log event for each model
// request, and the receiver records the usage of each in the step's meter,
// under the CLI's name.
type usageReceiver struct {
	cli       string
	telemetry *agentcli.Telemetry
	meter     *modelusage.Meter
	server    *http.Server
	// endpoint is the URL of the receiver's logs. It holds secret, which
	// keeps out other programs that reach the port.
	endpoint, secret string
	// port is the port of 127.0.0.1 at which the receiver listens.
	port int
	// exporting is held by the one export that the receiver reads at a time.
	exporting sync.Mutex
	// models are the names of the models that the attempt used.
	models map[string]bool
	// read counts the events whose usage the receiver recorded.
	read atomic.Int64
}

// startUsageReceiver starts the receiver of cfg, an attempt on the CLI's own
// sign-in, and returns nil when the CLI exports no usage that Dagu reads,
// the step keeps no usage, or the receiver cannot listen, which it writes
// to stepLog.
func startUsageReceiver(ctx context.Context, cfg providerConfig, stepLog io.Writer) *usageReceiver {
	meter := modelusage.FromContext(ctx)
	if cfg.cli == nil || cfg.cli.Telemetry == nil || meter == nil {
		return nil
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		_, _ = fmt.Fprintf(stepLog, "harness: the usage of %s goes unread: %v\n", cfg.name, err)
		return nil
	}
	secret := rand.Text()
	path := "/" + secret + usageLogsPath
	r := &usageReceiver{
		cli: cfg.cli.Name, telemetry: cfg.cli.Telemetry, meter: meter,
		endpoint: "http://" + listener.Addr().String() + path, secret: secret,
		port:   listener.Addr().(*net.TCPAddr).Port,
		models: map[string]bool{},
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST "+path, r.export)
	r.server = &http.Server{Handler: mux, ReadTimeout: usageExportTimeout}
	go func() { _ = r.server.Serve(listener) }()
	return r
}

// args returns the arguments that send the CLI's log events to r.
func (r *usageReceiver) args() []string {
	if r.telemetry.Args == nil {
		return nil
	}
	return r.telemetry.Args(r.endpoint)
}

// environ returns env with the variables that send the CLI's log events to
// r, which no proxy of the deployment gets.
func (r *usageReceiver) environ(env []string) []string {
	if r.telemetry.Environ != nil {
		env = append(env, r.telemetry.Environ(r.endpoint)...)
	}
	return agentcli.LoopbackNoProxy(env)
}

// settle stops the receiver of an attempt whose CLI has exited, after the
// exports in flight, and reports whether it read the usage of any request.
// A nil r read none.
func (r *usageReceiver) settle(ctx context.Context) bool {
	if r == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), usageSettleTimeout)
	defer cancel()
	_ = r.server.Shutdown(ctx)
	return r.read.Load() > 0
}

// close stops the receiver at once.
func (r *usageReceiver) close() {
	_ = r.server.Close()
}

// export records the usage of the events of one export, and answers as a
// receiver that took them all.
func (r *usageReceiver) export(w http.ResponseWriter, req *http.Request) {
	r.exporting.Lock()
	defer r.exporting.Unlock()
	body, err := readExport(w, req)
	if err != nil {
		status := http.StatusBadRequest
		if _, tooLarge := errors.AsType[*http.MaxBytesError](err); tooLarge {
			status = http.StatusRequestEntityTooLarge
		}
		http.Error(w, err.Error(), status)
		return
	}
	var export collogs.ExportLogsServiceRequest
	contentType, answer := "application/json", "{}"
	if mediaType, _, _ := mime.ParseMediaType(req.Header.Get("Content-Type")); mediaType == usageProtobuf {
		// The answer without a field is empty in this encoding.
		contentType, answer = usageProtobuf, ""
		err = proto.Unmarshal(body, &export)
	} else {
		err = protojson.UnmarshalOptions{DiscardUnknown: true}.Unmarshal(body, &export)
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	for _, resource := range export.GetResourceLogs() {
		for _, scope := range resource.GetScopeLogs() {
			for _, record := range scope.GetLogRecords() {
				r.record(record)
			}
		}
	}
	w.Header().Set("Content-Type", contentType)
	_, _ = io.WriteString(w, answer)
}

// readExport returns the body of req, decompressed. Neither its compressed nor
// its decompressed form can be over maxUsageExport.
func readExport(w http.ResponseWriter, req *http.Request) ([]byte, error) {
	body := http.MaxBytesReader(w, req.Body, maxUsageExport)
	if !strings.EqualFold(req.Header.Get("Content-Encoding"), "gzip") {
		return io.ReadAll(body)
	}
	unzipped, err := gzip.NewReader(body)
	if err != nil {
		return nil, err
	}
	return io.ReadAll(http.MaxBytesReader(w, unzipped, maxUsageExport))
}

// record adds the usage of the model request that record holds, if any, but
// not that of a model past the bounds of an attempt. r.exporting is held.
func (r *usageReceiver) record(record *logspb.LogRecord) {
	event := agentcli.TelemetryEvent{Attrs: make(map[string]string, len(record.GetAttributes()))}
	for _, attr := range record.GetAttributes() {
		event.Attrs[attr.GetKey()] = attributeText(attr.GetValue())
	}
	event.Name = cmp.Or(event.Attrs["event.name"], record.GetEventName())
	usage, ok := r.telemetry.Usage(event)
	if !ok || len(usage.Model) > maxUsageModelName || !r.models[usage.Model] && len(r.models) == maxUsageModels {
		return
	}
	r.models[usage.Model] = true
	usage.Provider = r.cli
	r.meter.Add([]ir.ModelUsage{usage})
	r.read.Add(1)
}

// attributeText returns a string, a number, or a boolean of an event as
// text, and "" for a value of another kind.
func attributeText(value *commonpb.AnyValue) string {
	switch v := value.GetValue().(type) {
	case *commonpb.AnyValue_StringValue:
		return v.StringValue
	case *commonpb.AnyValue_IntValue:
		return strconv.FormatInt(v.IntValue, 10)
	case *commonpb.AnyValue_DoubleValue:
		return strconv.FormatFloat(v.DoubleValue, 'f', -1, 64)
	case *commonpb.AnyValue_BoolValue:
		return strconv.FormatBool(v.BoolValue)
	}
	return ""
}
