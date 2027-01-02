// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

//go:build linux

package main

import (
	"errors"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

// procs is the table of the commands that run. Each command leads a process
// group of its own, whose ID is the ID of the command's process.
//
// A command's group ends with the command: before init reaps a command, it
// kills what is left of the group. The group's ID cannot pass to another
// group until then, so a signal for one command never reaches another.
type procs struct {
	mu      sync.Mutex
	running map[int]*proc
}

// proc is a command that init started.
type proc struct {
	pid     int
	started time.Time
	// exited receives how the command ended once init reaped it.
	exited chan procExit
}

// procExit is how a command ended.
type procExit struct {
	status syscall.WaitStatus
	// cpu is the CPU time of the command and of its descendants that were
	// waited for, and ran how long the command ran.
	cpu, ran time.Duration
	// resident is the most memory that the largest of them had resident, in
	// bytes, with the pages of files that it mapped.
	resident int64
}

// newProcs returns the table of commands, and reaps the children of init
// from now on.
func newProcs() *procs {
	t := &procs{running: map[int]*proc{}}
	exits := make(chan os.Signal, 1)
	signal.Notify(exits, syscall.SIGCHLD)
	go func() {
		for range exits {
			for t.reapOne() {
			}
		}
	}()
	return t
}

// start runs fork, which starts a command and returns the ID of its process,
// while the reaper waits, so that the command is in the table before it can
// be reaped.
func (t *procs) start(fork func() (int, error)) (*proc, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	started := time.Now()
	pid, err := fork()
	if err != nil {
		return nil, err
	}
	p := &proc{pid: pid, started: started, exited: make(chan procExit, 1)}
	t.running[pid] = p
	return p, nil
}

// signal sends sig to the process group of p, unless p has ended.
func (t *procs) signal(p *proc, sig syscall.Signal) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.running[p.pid] == p {
		// The group exists while its leader is not reaped.
		_ = syscall.Kill(-p.pid, sig)
	}
}

// reapOne reaps a child that exited, and reports whether there was one.
func (t *procs) reapOne() bool {
	pid := exitedChild()
	if pid == 0 {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	p := t.running[pid]
	if p != nil {
		_ = syscall.Kill(-pid, syscall.SIGKILL)
		delete(t.running, pid)
	}
	var status syscall.WaitStatus
	var usage syscall.Rusage
	for {
		_, err := syscall.Wait4(pid, &status, 0, &usage)
		if !errors.Is(err, syscall.EINTR) {
			break
		}
	}
	if p != nil {
		p.exited <- procExit{
			status:   status,
			cpu:      time.Duration(usage.Utime.Nano() + usage.Stime.Nano()),
			ran:      time.Since(p.started),
			resident: usage.Maxrss << 10,
		}
	}
	return true
}

// exitedChild returns the ID of a child of init that exited, without
// reaping it, or 0 if there is none.
func exitedChild() int {
	// The start of siginfo_t of Linux on 64-bit systems, as waitid fills it.
	var info struct {
		signo, errno, code, _ int32
		pid                   int32
		_                     [108]byte
	}
	_, _, errno := unix.Syscall6(unix.SYS_WAITID, unix.P_ALL, 0, uintptr(unsafe.Pointer(&info)), //nolint:gosec // unix.Siginfo hides the pid.
		unix.WEXITED|unix.WNOHANG|unix.WNOWAIT, 0, 0)
	if errno != 0 {
		// ECHILD: init has no children.
		return 0
	}
	return int(info.pid)
}
