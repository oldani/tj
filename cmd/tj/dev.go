package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"
	"time"
)

// cmdDev starts the database, the Go server under air and Vite, with
// prefixed output. Ctrl-C stops everything; a second Ctrl-C kills it.
func cmdDev() error {
	if err := loadDotenv(".env"); err != nil {
		return err
	}
	defer restoreGitkeep()
	restoreGitkeep()

	step("docker compose up -d --wait db")
	if err := runCmd("docker", "compose", "up", "-d", "--wait", "db"); err != nil {
		return fmt.Errorf("start the database: %w", err)
	}

	procs := []*proc{{
		name:  "go",
		color: "\033[36m",
		cmd: exec.Command("go", "tool", "air",
			"-build.cmd", "go build -o ./tmp/app .",
			"-build.entrypoint", "./tmp/app",
			"-build.args_bin", "dev",
			"-build.include_ext", "go,sql",
			"-build.exclude_dir", "assets,tmp,vendor,testdata,node_modules,web,storage,bin,tests",
			"-build.send_interrupt", "true",
			"-build.kill_delay", "3s",
		),
	}}
	if hasFrontend() {
		procs = append(procs, &proc{name: "web", color: "\033[35m", cmd: exec.Command("npm", "run", "dev", "--", "--clearScreen=false")})
	}

	return supervise(procs)
}

// shutdownGrace is how long children get to exit after the first signal
// before their process groups are killed.
const shutdownGrace = 10 * time.Second

// supervise starts procs, each in its own process group, and runs until all
// have exited. The first signal, the first child to exit, or a failed start
// begins one shutdown path: signal every group, wait for the leaders, kill
// the groups after shutdownGrace (or a second signal), and finally kill the
// groups once more to reap descendants that outlived their leader.
func supervise(procs []*proc) error {
	sig := make(chan os.Signal, 2)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sig)

	var mu sync.Mutex // serializes output lines
	exited := make(chan *proc, len(procs))
	var started []*proc
	var first error
	for _, p := range procs {
		if err := p.start(&mu); err != nil {
			first = err
			break
		}
		started = append(started, p)
		go func() {
			err := p.cmd.Wait()
			p.done.Wait()
			p.err = err
			exited <- p
		}()
	}

	signalAll := func(s syscall.Signal) {
		for _, p := range started {
			_ = syscall.Kill(-p.pgid, s) // ESRCH once the whole group is gone
		}
	}
	var force <-chan time.Time
	stopping := false
	stop := func(s syscall.Signal) {
		stopping = true
		signalAll(s)
		force = time.After(shutdownGrace)
	}
	if first != nil {
		stop(syscall.SIGINT)
	}

	for running := len(started); running > 0; {
		select {
		case s := <-sig:
			if stopping {
				signalAll(syscall.SIGKILL)
			} else {
				stop(s.(syscall.Signal))
			}
		case p := <-exited:
			running--
			if !stopping {
				// One process died on its own: take the others down too.
				if p.err != nil {
					first = fmt.Errorf("%s exited: %w", p.name, p.err)
				}
				stop(syscall.SIGINT)
			}
		case <-force:
			signalAll(syscall.SIGKILL)
		}
	}
	signalAll(syscall.SIGKILL)
	return first
}

type proc struct {
	name, color string
	cmd         *exec.Cmd
	pgid        int            // set by start; read only by the supervisor
	err         error          // set before the proc is sent on exited
	done        sync.WaitGroup // output copied
}

func (p *proc) start(mu *sync.Mutex) error {
	// Own process group: we decide when children get signals.
	p.cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	p.cmd.Env = append(os.Environ(), "FORCE_COLOR=1")
	stdout, err := p.cmd.StdoutPipe()
	if err != nil {
		return err
	}
	stderr, err := p.cmd.StderrPipe()
	if err != nil {
		return err
	}
	if err := p.cmd.Start(); err != nil {
		return fmt.Errorf("start %s: %w", p.name, err)
	}
	p.pgid = p.cmd.Process.Pid // Setpgid: the group ID is the leader's PID
	prefix := fmt.Sprintf("%s%-4s│\033[0m ", p.color, p.name)
	for _, r := range []io.Reader{stdout, stderr} {
		p.done.Go(func() {
			sc := bufio.NewScanner(r)
			sc.Buffer(make([]byte, 64*1024), 1024*1024)
			for sc.Scan() {
				mu.Lock()
				fmt.Fprintln(os.Stdout, prefix+sc.Text())
				mu.Unlock()
			}
		})
	}
	return nil
}

func hasFrontend() bool {
	_, err := os.Stat("package.json")
	return err == nil
}

// restoreGitkeep puts back web/dist/.gitkeep, which Vite's emptyOutDir
// removes, so the embed directive keeps compiling on a fresh clone.
func restoreGitkeep() {
	if !hasFrontend() {
		return
	}
	keep := filepath.Join("web", "dist", ".gitkeep")
	if _, err := os.Stat(keep); errors.Is(err, os.ErrNotExist) {
		_ = os.MkdirAll(filepath.Dir(keep), 0o755)
		_ = os.WriteFile(keep, nil, 0o644)
	}
}
