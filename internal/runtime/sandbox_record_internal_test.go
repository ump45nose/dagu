// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

package runtime

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/dagucloud/dagu/v3/internal/ir"
)

// An attempt records the sandbox that it asked for, the image that the
// sandbox was made from, each refused destination once with the entry that
// allows it, each limit once, and each CLI without a sign-in once. The node
// keeps what the attempt recorded (Spec 117, "UI and REST API").
func TestSandboxRecord(t *testing.T) {
	t.Parallel()

	step := ir.Step{Name: "fix", Sandbox: &ir.Sandbox{Name: "dev"}}
	ctx, recorded := watchSandbox(context.Background(), step)
	record := SandboxRecordFrom(ctx)
	require.NotNil(t, record)
	sb, usage := recorded()
	assert.Nil(t, sb, "nothing before the attempt asks for its sandbox")
	assert.Nil(t, usage)

	record.Asked("dev", "")
	_, usage = recorded()
	assert.Nil(t, usage, "nothing before the sandbox opened")
	record.Opened("node:26", "sha256:0123", 2, 4<<30)
	record.Refused("169.254.169.254:80", "")
	record.Refused("169.254.169.254:80", "")
	record.Refused("db.internal:5432", "host.internal:5432")
	record.Limited("memory")
	record.Limited("disk")
	record.Limited("memory")
	record.NotSignedIn("claude")
	record.NotSignedIn("claude")

	node := NewNode(step, NodeState{})
	sb, usage = recorded()
	node.SetSandbox(sb)
	assert.Equal(t, &ir.NodeSandbox{
		Name:        "dev",
		Image:       "node:26",
		Digest:      "sha256:0123",
		Refused:     []string{"169.254.169.254:80", "db.internal:5432"},
		AllowedBy:   map[string]string{"db.internal:5432": "host.internal:5432"},
		Limits:      []string{"memory", "disk"},
		NotSignedIn: []string{"claude"},
	}, node.State().Sandbox)
	assert.Equal(t, &ir.StepUsage{MemoryLimit: 4 << 30, CPULimit: 2}, usage, "the limits of a sandbox in which no command ran")
}

// What an attempt used is the highest peak of its commands and the sums of
// their times. A figure that is not known of one command, as when its sandbox
// ended, is not known of the attempt.
func TestSandboxRecordUsage(t *testing.T) {
	t.Parallel()

	ctx, recorded := watchSandbox(context.Background(), ir.Step{Name: "test", InheritsSandbox: true})
	record := SandboxRecordFrom(ctx)
	record.Asked("", "alpine")
	record.Opened("alpine", "sha256:0123", 2, 4<<30)
	record.Used(SandboxUse{CPUTime: 400 * time.Microsecond, RunTime: 20 * time.Millisecond, MemoryPeak: 1 << 20})
	record.Used(SandboxUse{CPUTime: 1500 * time.Millisecond, RunTime: time.Second, MemoryPeak: 1 << 30, MemoryShared: true})
	record.Used(SandboxUse{RunTime: 5 * time.Millisecond, MemoryPeak: 2 << 20})
	_, usage := recorded()
	assert.Equal(t, &ir.StepUsage{
		MemoryPeak: 1 << 30, MemoryLimit: 4 << 30, MemoryShared: true, CPUTimeMs: 1501, CPULimit: 2, RunTimeMs: 1025,
	}, usage)

	// Other steps count in a lower peak only.
	record.Used(SandboxUse{MemoryPeak: 3 << 30})
	record.Used(SandboxUse{MemoryPeak: 2 << 30, MemoryShared: true})
	_, usage = recorded()
	assert.Equal(t, &ir.StepUsage{MemoryPeak: 3 << 30, MemoryLimit: 4 << 30, CPULimit: 2}, usage)

	record.Used(SandboxUse{})
	_, usage = recorded()
	assert.Equal(t, &ir.StepUsage{MemoryLimit: 4 << 30, CPULimit: 2}, usage)
}

// The record keeps the first MaxSandboxRefusals destinations, as the log of
// the step names them.
func TestSandboxRecordBound(t *testing.T) {
	t.Parallel()

	ctx, recorded := watchSandbox(context.Background(), ir.Step{Name: "fix", InheritsSandbox: true})
	record := SandboxRecordFrom(ctx)
	record.Asked("", "alpine")
	for port := range MaxSandboxRefusals + 1 {
		destination := fmt.Sprintf("10.0.0.1:%d", port+1)
		record.Refused(destination, destination)
	}
	got, _ := recorded()
	require.Len(t, got.Refused, MaxSandboxRefusals)
	assert.Len(t, got.AllowedBy, MaxSandboxRefusals)
	assert.Equal(t, "10.0.0.1:1", got.Refused[0])
}

// A step on the host gets no record, and its node no sandbox.
func TestSandboxRecordHost(t *testing.T) {
	t.Parallel()

	ctx, recorded := watchSandbox(context.Background(), ir.Step{Name: "report"})
	assert.Nil(t, SandboxRecordFrom(ctx))
	sb, usage := recorded()
	assert.Nil(t, sb)
	assert.Nil(t, usage)
}
