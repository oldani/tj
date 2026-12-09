package main

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestSuperviseStopsAllGroups(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "pid")
	stubborn := &proc{name: "a", cmd: exec.Command("sh", "-c", "sleep 60 & echo $! > "+pidFile+"; wait")}
	failing := &proc{name: "b", cmd: exec.Command("sh", "-c", "sleep 0.3; exit 3")}

	start := time.Now()
	err := supervise([]*proc{stubborn, failing})
	if exit, ok := errors.AsType[*exec.ExitError](err); !ok || exit.ExitCode() != 3 {
		t.Fatalf("err = %v, want b's exit status 3", err)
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

func TestSuperviseStartFailure(t *testing.T) {
	ok := &proc{name: "a", cmd: exec.Command("sleep", "60")}
	missing := &proc{name: "b", cmd: exec.Command(filepath.Join(t.TempDir(), "nope"))}
	start := time.Now()
	if err := supervise([]*proc{ok, missing}); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("err = %v, want the missing binary", err)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatalf("took %v", time.Since(start))
	}
}
