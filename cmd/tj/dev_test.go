package main_test

import (
	"bufio"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

const devApp = `package main

import (
	"fmt"
	"os"
	"os/signal"
)

func main() {
	if len(os.Args) < 2 || os.Args[1] != "serve" {
		return
	}
	fmt.Println("app ready")
	c := make(chan os.Signal, 1)
	signal.Notify(c, os.Interrupt)
	<-c
}
`

var (
	airModOnce sync.Once
	airGoMod   string
	airGoSum   string
	airModErr  error
)

func airModule(t *testing.T) (gomod, gosum string) {
	t.Helper()
	airModOnce.Do(func() {
		tmpl, err := os.ReadFile(filepath.Join("template", "go.mod.tmpl"))
		if err != nil {
			airModErr = err
			return
		}
		m := regexp.MustCompile(`github\.com/air-verse/air (v\S+)`).FindSubmatch(tmpl)
		if m == nil {
			airModErr = os.ErrNotExist
			return
		}
		dir, err := os.MkdirTemp("", "tj-air-*")
		if err != nil {
			airModErr = err
			return
		}
		defer os.RemoveAll(dir)
		gomod := "module example.com/shop\n\ngo 1.27.0\n\ntool github.com/air-verse/air\n\nrequire github.com/air-verse/air " + string(m[1]) + "\n"
		files := map[string]string{"go.mod": gomod, "main.go": devApp}
		for name, body := range files {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
				airModErr = err
				return
			}
		}
		tidy := exec.Command("go", "mod", "tidy")
		tidy.Dir = dir
		if out, err := tidy.CombinedOutput(); err != nil {
			airModErr = &tidyError{err, string(out)}
			return
		}
		mod, err := os.ReadFile(filepath.Join(dir, "go.mod"))
		if err != nil {
			airModErr = err
			return
		}
		sum, err := os.ReadFile(filepath.Join(dir, "go.sum"))
		if err != nil {
			airModErr = err
			return
		}
		airGoMod, airGoSum = string(mod), string(sum)
	})
	if airModErr != nil {
		t.Fatal(airModErr)
	}
	return airGoMod, airGoSum
}

type tidyError struct {
	err error
	out string
}

func (e *tidyError) Error() string { return "go mod tidy: " + e.err.Error() + "\n" + e.out }

func devProject(t *testing.T, files map[string]string) string {
	t.Helper()
	if testing.Short() {
		t.Skip("tj dev: skipped with -short")
	}
	gomod, gosum := airModule(t)
	files["go.mod"], files["go.sum"], files["main.go"] = gomod, gosum, devApp
	return project(t, files)
}

var ansi = regexp.MustCompile(`\x1b\[[0-9;]*m`)

type devRun struct {
	t     *testing.T
	cmd   *exec.Cmd
	lines chan string
	ended chan error
	mu    sync.Mutex
	seen  []string
}

func startDev(t *testing.T, dir string, env []string) *devRun {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(tjBin, "dev")
	cmd.Dir = dir
	cmd.Env = environ(env)
	cmd.Stdout, cmd.Stderr = w, w
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	_ = w.Close()
	d := &devRun{t: t, cmd: cmd, lines: make(chan string, 1024), ended: make(chan error, 1)}
	go func() { d.ended <- cmd.Wait() }()
	go func() {
		defer close(d.lines)
		defer r.Close()
		sc := bufio.NewScanner(r)
		for sc.Scan() {
			d.lines <- strings.TrimRight(ansi.ReplaceAllString(sc.Text(), ""), " ")
		}
	}()
	t.Cleanup(func() {
		_ = cmd.Process.Signal(syscall.SIGINT)
		_ = cmd.Process.Signal(syscall.SIGINT)
	})
	return d
}

func (d *devRun) output() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return strings.Join(d.seen, "\n")
}

func (d *devRun) saw(want string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, line := range d.seen {
		if line == want {
			return true
		}
	}
	return false
}

func (d *devRun) waitFor(want string, timeout time.Duration) {
	d.t.Helper()
	if d.saw(want) {
		return
	}
	deadline := time.After(timeout)
	for {
		select {
		case line, ok := <-d.lines:
			if !ok {
				d.t.Fatalf("tj dev ended before %q:\n%s", want, d.output())
			}
			d.mu.Lock()
			d.seen = append(d.seen, line)
			d.mu.Unlock()
			if line == want {
				return
			}
		case <-deadline:
			d.t.Fatalf("no %q after %s:\n%s", want, timeout, d.output())
		}
	}
}

func (d *devRun) interrupt() {
	d.t.Helper()
	if err := d.cmd.Process.Signal(syscall.SIGINT); err != nil {
		d.t.Fatal(err)
	}
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		for line := range d.lines {
			d.mu.Lock()
			d.seen = append(d.seen, line)
			d.mu.Unlock()
		}
	}()
	timeout := time.After(8 * time.Second)
	select {
	case err := <-d.ended:
		if err != nil {
			d.t.Fatalf("tj dev after Ctrl-C: %v\n%s", err, d.output())
		}
	case <-timeout:
		d.t.Fatalf("tj dev still running 8s after Ctrl-C:\n%s", d.output())
	}
	select {
	case <-drained:
	case <-timeout:
		d.t.Fatalf("output still open 8s after Ctrl-C:\n%s", d.output())
	}
}

const firstBuild = 3 * time.Minute

func TestDevRunsProcfileProcessesNextToGo(t *testing.T) {
	t.Parallel()
	dir := devProject(t, map[string]string{
		"Procfile.dev": "# extra services\n\nml: echo hi; sleep 30\nlong-name_2:echo spaced out ; sleep 30\n",
	})
	d := startDev(t, dir, nil)
	d.waitFor("go          │ app ready", firstBuild)
	d.waitFor("ml          │ hi", 10*time.Second)
	d.waitFor("long-name_2 │ spaced out", 10*time.Second)
	d.interrupt()
}

func TestDevPassesDotenvAndRunsFromTheProjectRoot(t *testing.T) {
	t.Parallel()
	dir := devProject(t, map[string]string{
		".env":         "TJ_DEV_GREETING=from .env\n",
		"sub/.keep":    "",
		"Procfile.dev": "a: echo \"$TJ_DEV_GREETING\"; sleep 30\nb: cd sub && pwd -P; sleep 30\n",
	})
	root, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	d := startDev(t, dir, []string{"TJ_DEV_GREETING"})
	d.waitFor("go │ app ready", firstBuild)
	d.waitFor("a  │ from .env", 10*time.Second)
	d.waitFor("b  │ "+filepath.Join(root, "sub"), 10*time.Second)
	d.interrupt()
}

func TestDevCtrlCStopsEveryProcess(t *testing.T) {
	t.Parallel()
	dir := devProject(t, map[string]string{
		"Procfile.dev": "a: trap 'echo stopped; exit 0' INT; echo up; while :; do sleep 0.1; done\n",
	})
	d := startDev(t, dir, nil)
	d.waitFor("go │ app ready", firstBuild)
	d.waitFor("a  │ up", 10*time.Second)
	d.interrupt()
	if !d.saw("a  │ stopped") {
		t.Fatalf("a was not interrupted:\n%s", d.output())
	}
}

func TestDevKeepsRunningWhenAProcessExits(t *testing.T) {
	t.Parallel()
	dir := devProject(t, map[string]string{
		"Procfile.dev": "ml: echo up; exit 3\nbot: sleep 1; echo still-here; sleep 30\n",
	})
	d := startDev(t, dir, nil)
	d.waitFor("tj: ml exited: exit status 3", firstBuild)
	d.waitFor("bot │ still-here", 10*time.Second)
	d.waitFor("go  │ app ready", firstBuild)
	d.interrupt()
}

func TestDevRunsUntilCtrlCWhenProcfileProcessesHaveExited(t *testing.T) {
	t.Parallel()
	dir := devProject(t, map[string]string{
		"Procfile.dev": "a: exit 0\nb: no-such-command-tj\n",
	})
	d := startDev(t, dir, nil)
	d.waitFor("tj: a exited", firstBuild)
	d.waitFor("tj: b exited: exit status 127", 10*time.Second)
	d.waitFor("go │ app ready", firstBuild)
	select {
	case err := <-d.ended:
		t.Fatalf("tj dev ended before Ctrl-C: %v\n%s", err, d.output())
	case <-time.After(time.Second):
	}
	d.interrupt()
}

func TestDevRejectsABadProcfile(t *testing.T) {
	t.Parallel()
	cases := map[string]struct{ procfile, want string }{
		"go is reserved":  {"go: echo x\n", `Procfile.dev:1: "go" is reserved by tj dev`},
		"web is reserved": {"# web\n\nweb: npm start\n", `Procfile.dev:3: "web" is reserved by tj dev`},
		"no colon":        {"a: echo a\nno colon here\n", `Procfile.dev:2: want "name: command"`},
		"duplicate":       {"a: echo 1\na: echo 2\n", `Procfile.dev:2: "a" is defined twice`},
		"bad name":        {"my app: echo 1\n", `Procfile.dev:1: "my app" is not a valid name`},
		"no command":      {"a:\n", `Procfile.dev:1: "a" has no command`},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := project(t, map[string]string{"Procfile.dev": c.procfile, "compose.yaml": "services: {}\n"})
			out, err := tj(t, dir, nil, "dev")
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != 1 {
				t.Fatalf("want exit 1, got %v\n%s", err, out)
			}
			if !strings.Contains(out, c.want) {
				t.Fatalf("want %q in:\n%s", c.want, out)
			}
			if strings.Contains(out, "docker compose") {
				t.Fatalf("started compose before checking Procfile.dev:\n%s", out)
			}
		})
	}
}
