package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A child that exits takes the others down, including descendants that
// ignore SIGINT and outlive their group leader.
func TestSuperviseStopsAllGroups(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "pid")
	// Background jobs of a non-interactive shell ignore SIGINT, so this
	// sleep survives the polite signal and must be killed with its group.
	stubborn := &proc{name: "a", cmd: exec.Command("sh", "-c", "sleep 60 & echo $! > "+pidFile+"; wait")}
	failing := &proc{name: "b", cmd: exec.Command("sh", "-c", "sleep 0.3; exit 3")}

	start := time.Now()
	err := supervise([]*proc{stubborn, failing})
	if err == nil || !strings.Contains(err.Error(), "b exited") {
		t.Fatalf("err = %v", err)
	}
	if time.Since(start) > shutdownGrace+5*time.Second {
		t.Fatalf("took %v", time.Since(start))
	}
	data, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(data)))
	time.Sleep(100 * time.Millisecond)
	if err := syscall.Kill(pid, 0); err == nil {
		_ = syscall.Kill(pid, syscall.SIGKILL)
		t.Fatalf("descendant %d still running", pid)
	}
}

// A failed start stops the processes already started.
func TestSuperviseStartFailure(t *testing.T) {
	ok := &proc{name: "a", cmd: exec.Command("sleep", "60")}
	missing := &proc{name: "b", cmd: exec.Command(filepath.Join(t.TempDir(), "nope"))}
	start := time.Now()
	if err := supervise([]*proc{ok, missing}); err == nil {
		t.Fatal("no error for a missing binary")
	}
	if time.Since(start) > 5*time.Second {
		t.Fatalf("took %v", time.Since(start))
	}
}
