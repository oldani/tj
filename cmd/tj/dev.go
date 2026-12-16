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
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"
)

func cmdDev() error {
	if err := loadDotenv(".env"); err != nil {
		return err
	}
	extras, err := readProcfile(procfile)
	if err != nil {
		return err
	}
	defer restoreGitkeep()
	restoreGitkeep()

	if fileExists("compose.yaml") {
		step("docker compose up -d --wait")
		if err := runCmd("docker", "compose", "up", "-d", "--wait"); err != nil {
			return fmt.Errorf("start compose services: %w", err)
		}
	}

	procs := []*proc{{
		name: "go",
		cmd: exec.Command("go", "tool", "air",
			"-build.cmd", "go build -ldflags="+devLdflags+" -o ./tmp/app .",
			"-build.entrypoint", "./tmp/app",
			"-build.args_bin", "serve",
			"-build.include_ext", "go,sql",
			"-build.exclude_dir", "assets,tmp,vendor,testdata,node_modules,web,storage,bin,tests",
			"-build.send_interrupt", "true",
			"-build.kill_delay", "3s",
		),
	}}
	if hasFrontend() {
		procs = append(procs, &proc{name: "web", cmd: webCmd("npm", "run", "dev", "--", "--clearScreen=false")})
	}
	procs = append(procs, extras...)
	for i, p := range procs {
		p.color = colors[i%len(colors)]
	}

	supervise(procs)
	return nil
}

const procfile = "Procfile.dev"

var (
	colors   = []string{"\033[36m", "\033[35m", "\033[33m", "\033[32m", "\033[34m", "\033[31m"}
	reserved = map[string]bool{"go": true, "web": true}
	procName = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
)

func readProcfile(name string) ([]*proc, error) {
	f, err := os.Open(name)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var procs []*proc
	seen := map[string]bool{}
	sc := bufio.NewScanner(f)
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		pname, command, ok := strings.Cut(line, ":")
		pname, command = strings.TrimSpace(pname), strings.TrimSpace(command)
		switch {
		case !ok:
			return nil, fmt.Errorf("%s:%d: want \"name: command\"", name, n)
		case !procName.MatchString(pname):
			return nil, fmt.Errorf("%s:%d: %q is not a valid name (letters, digits, - and _)", name, n, pname)
		case reserved[pname]:
			return nil, fmt.Errorf("%s:%d: %q is reserved by tj dev", name, n, pname)
		case seen[pname]:
			return nil, fmt.Errorf("%s:%d: %q is defined twice", name, n, pname)
		case command == "":
			return nil, fmt.Errorf("%s:%d: %q has no command", name, n, pname)
		}
		seen[pname] = true
		procs = append(procs, &proc{name: pname, cmd: exec.Command("sh", "-c", command)})
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return procs, nil
}

const shutdownGrace = 10 * time.Second

func supervise(procs []*proc) {
	sig := make(chan os.Signal, 2)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sig)

	width := 0
	for _, p := range procs {
		width = max(width, len(p.name))
	}
	var mu sync.Mutex
	report := func(format string, args ...any) {
		mu.Lock()
		defer mu.Unlock()
		fmt.Fprintf(os.Stdout, "tj: "+format+"\n", args...)
	}
	exited := make(chan *proc, len(procs))
	var started []*proc
	for _, p := range procs {
		if err := p.start(&mu, width); err != nil {
			report("%v", err)
			continue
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
			_ = syscall.Kill(-p.pgid, s)
		}
	}
	var force <-chan time.Time
	stopping := false
	for running := len(started); !stopping || running > 0; {
		select {
		case s := <-sig:
			if stopping {
				signalAll(syscall.SIGKILL)
				continue
			}
			stopping = true
			signalAll(s.(syscall.Signal))
			force = time.After(shutdownGrace)
		case p := <-exited:
			running--
			switch {
			case stopping:
			case p.err != nil:
				report("%s exited: %v", p.name, p.err)
			default:
				report("%s exited", p.name)
			}
		case <-force:
			signalAll(syscall.SIGKILL)
		}
	}
	signalAll(syscall.SIGKILL)
}

type proc struct {
	name, color string
	cmd         *exec.Cmd
	pgid        int
	err         error
	done        sync.WaitGroup
}

func (p *proc) start(mu *sync.Mutex, width int) error {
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
	p.pgid = p.cmd.Process.Pid
	prefix := fmt.Sprintf("%s%-*s │\033[0m ", p.color, width, p.name)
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

const webDir = "web"

func hasFrontend() bool {
	return fileExists(filepath.Join(webDir, "package.json"))
}

func webCmd(name string, args ...string) *exec.Cmd {
	cmd := exec.Command(name, args...)
	cmd.Dir = webDir
	return cmd
}

func restoreGitkeep() {
	if !hasFrontend() {
		return
	}
	keep := filepath.Join(webDir, "dist", ".gitkeep")
	if _, err := os.Stat(keep); errors.Is(err, os.ErrNotExist) {
		_ = os.MkdirAll(filepath.Dir(keep), 0o755)
		_ = os.WriteFile(keep, nil, 0o644)
	}
}
