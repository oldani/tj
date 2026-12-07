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

	var mu sync.Mutex // serializes output lines
	exited := make(chan *proc, len(procs))
	for _, p := range procs {
		if err := p.start(&mu); err != nil {
			stopAll(procs, syscall.SIGINT)
			return err
		}
		go func() { p.err = p.cmd.Wait(); p.done.Wait(); exited <- p }()
	}

	sig := make(chan os.Signal, 2)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sig)

	var first error
	remaining, interrupted := len(procs), false
	for remaining > 0 {
		select {
		case s := <-sig:
			if interrupted {
				stopAll(procs, syscall.SIGKILL)
				continue
			}
			interrupted = true
			stopAll(procs, s.(syscall.Signal))
		case p := <-exited:
			remaining--
			if !interrupted {
				// One process died on its own: take the others down too.
				interrupted = true
				if p.err != nil {
					first = fmt.Errorf("%s exited: %w", p.name, p.err)
				}
				stopAll(procs, syscall.SIGINT)
			}
		}
	}
	return first
}

type proc struct {
	name, color string
	cmd         *exec.Cmd
	err         error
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

func stopAll(procs []*proc, sig syscall.Signal) {
	for _, p := range procs {
		if p.cmd.Process != nil && p.cmd.ProcessState == nil {
			_ = syscall.Kill(-p.cmd.Process.Pid, sig)
		}
	}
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
