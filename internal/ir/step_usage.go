// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

package ir

// StepUsage is what the processes of a step used in its latest attempt, and
// what they could use at most. A figure that is not known is zero.
type StepUsage struct {
	// MemoryPeak is the most memory that they used at once, in bytes.
	MemoryPeak int64 `json:"memoryPeak,omitempty"`
	// MemoryLimit is the memory of the sandbox of the step, in bytes.
	MemoryLimit int64 `json:"memoryLimit,omitempty"`
	// MemoryShared reports that MemoryPeak also counts other steps, which
	// ran in the same sandbox meanwhile.
	MemoryShared bool `json:"memoryShared,omitempty"`
	// CPUTimeMs is the CPU time that they took, in milliseconds.
	CPUTimeMs int64 `json:"cpuTimeMs,omitempty"`
	// CPULimit is the number of CPUs of the sandbox of the step.
	CPULimit int `json:"cpuLimit,omitempty"`
	// RunTimeMs is how long the commands of the step ran, in milliseconds,
	// without the wait for the sandbox. CPUTimeMs divided by it is the
	// number of CPUs in use on average.
	RunTimeMs int64 `json:"runTimeMs,omitempty"`
}
