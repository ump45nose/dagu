// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

package runtime

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/dagucloud/dagu/v3/internal/ir"
)

// MaxSandboxRefusals bounds the refused destinations that the log of a step
// names, and that its record keeps (Spec 117, "Network").
const MaxSandboxRefusals = 100

// ErrSandboxSetup is the error of a step whose sandbox setup failed, or did
// not end before the step did (Spec 117, "Setup"). A step that timed out
// keeps it in its error.
var ErrSandboxSetup = errors.New("the setup of the sandbox failed")

// SandboxRecord records what one attempt of a sandboxed step shows of its
// sandbox in the details of the step (Spec 117, "UI and REST API"), and what
// the commands of the attempt used (Spec 117, "Use of memory and CPU"). The
// methods of a nil record do nothing.
type SandboxRecord struct {
	mu     sync.Mutex
	record ir.NodeSandbox
	// asked is set once the attempt asked for its sandbox.
	asked bool
	// cpus and memory are the size of the sandbox, zero until it opened.
	cpus   int
	memory int64
	// used is what the commands that ended used together. A figure of one of
	// them that is not known makes that of the attempt unknown, as noMemory
	// and noTime tell.
	used             SandboxUse
	noMemory, noTime bool
}

// SandboxUse is what a command in a sandbox used.
type SandboxUse struct {
	// CPUTime is the CPU time that the command took, and RunTime is how long
	// it ran. Neither is known when RunTime is zero.
	CPUTime, RunTime time.Duration
	// MemoryPeak is the most memory that it used at once, in bytes, zero
	// when it is not known. With MemoryShared, it also counts other steps.
	MemoryPeak   int64
	MemoryShared bool
}

type sandboxRecordKey struct{}

// SandboxRecordFrom returns the record of the attempt that ctx runs, or nil.
func SandboxRecordFrom(ctx context.Context) *SandboxRecord {
	record, _ := ctx.Value(sandboxRecordKey{}).(*SandboxRecord)
	return record
}

// watchSandbox returns ctx, which carries the record of one attempt of step,
// and a func that returns what the attempt recorded: its sandbox, nil until
// the attempt asked for it, and what it used, nil until the sandbox opened. A
// step that runs in no sandbox gets no record.
func watchSandbox(ctx context.Context, step ir.Step) (context.Context, func() (*ir.NodeSandbox, *ir.StepUsage)) {
	if !step.Sandboxed() {
		return ctx, func() (*ir.NodeSandbox, *ir.StepUsage) { return nil, nil }
	}
	record := &SandboxRecord{}
	return context.WithValue(ctx, sandboxRecordKey{}, record), record.snapshot
}

// Asked records the sandbox that the attempt asks for: its name, empty for
// a sandbox of the run, and the image that the step names.
func (r *SandboxRecord) Asked(name, image string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.record.Name, r.record.Image = name, image
	r.asked = true
}

// Opened records the image that the sandbox of the attempt was made from, and
// the number of CPUs and the bytes of memory that the sandbox has.
func (r *SandboxRecord) Opened(image, digest string, cpus int, memory int64) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.record.Image, r.record.Digest = image, digest
	r.cpus, r.memory = cpus, memory
}

// Used adds what a command of the attempt used, once it ended.
func (r *SandboxRecord) Used(use SandboxUse) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.used.CPUTime += use.CPUTime
	r.used.RunTime += use.RunTime
	if use.MemoryPeak > r.used.MemoryPeak {
		r.used.MemoryPeak, r.used.MemoryShared = use.MemoryPeak, use.MemoryShared
	}
	r.noTime = r.noTime || use.RunTime == 0
	r.noMemory = r.noMemory || use.MemoryPeak == 0
}

// Refused records a destination, as host:port, that the sandbox refused to
// a command of the attempt, once, for up to MaxSandboxRefusals of them, with
// the entry of the key network that allows it, or an empty entry where none
// does.
func (r *SandboxRecord) Refused(destination, entry string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.record.Refused) == MaxSandboxRefusals || slices.Contains(r.record.Refused, destination) {
		return
	}
	r.record.Refused = append(r.record.Refused, destination)
	if entry != "" {
		if r.record.AllowedBy == nil {
			r.record.AllowedBy = map[string]string{}
		}
		r.record.AllowedBy[destination] = entry
	}
}

// Limited records a limit, memory or disk, that the sandbox reached while a
// command of the attempt ran, once.
func (r *SandboxRecord) Limited(limit string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !slices.Contains(r.record.Limits, limit) {
		r.record.Limits = append(r.record.Limits, limit)
	}
}

// NotSignedIn records an agent CLI that said that it has no sign-in and no
// key, once.
func (r *SandboxRecord) NotSignedIn(cli string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !slices.Contains(r.record.NotSignedIn, cli) {
		r.record.NotSignedIn = append(r.record.NotSignedIn, cli)
	}
}

func (r *SandboxRecord) snapshot() (*ir.NodeSandbox, *ir.StepUsage) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.asked {
		return nil, nil
	}
	return r.record.Clone(), r.usage()
}

func (r *SandboxRecord) usage() *ir.StepUsage {
	if r.cpus == 0 {
		return nil
	}
	usage := &ir.StepUsage{CPULimit: r.cpus, MemoryLimit: r.memory}
	if !r.noTime {
		usage.CPUTimeMs, usage.RunTimeMs = roundUpMs(r.used.CPUTime), roundUpMs(r.used.RunTime)
	}
	if !r.noMemory {
		usage.MemoryPeak, usage.MemoryShared = r.used.MemoryPeak, r.used.MemoryShared
	}
	return usage
}

// roundUpMs returns d in milliseconds, rounded up, since 0 means a time that
// is not known.
func roundUpMs(d time.Duration) int64 {
	return (d + time.Millisecond - 1).Milliseconds()
}
