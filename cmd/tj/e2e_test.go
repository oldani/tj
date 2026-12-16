package main_test

import (
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestE2E(t *testing.T) {
	if testing.Short() {
		t.Skip("e2e: skipped with -short")
	}
	repo, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	bin := tjBin

	for _, tc := range []struct {
		name  string
		flags []string
	}{
		{"spa", nil},
		{"api-only", []string{"--api-only"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			work := t.TempDir()
			env := []string{"TJ_REPLACE=" + repo}
			runIn(t, work, env, bin, append([]string{"new", "example.com/e2e/" + tc.name}, tc.flags...)...)
			dir := filepath.Join(work, tc.name)

			for _, f := range []string{".env", ".env.example", ".gitignore", ".dockerignore", "Dockerfile", "main.go", "go.sum", "AGENTS.md", "web/AGENTS.md", "web/package.json", "web/package-lock.json", "web/vite.config.ts", "web/dist/.gitkeep", ".agents/skills/ui-sdk/SKILL.md", "skills-lock.json"} {
				_, err := os.Stat(filepath.Join(dir, f))
				if spaOnly := strings.HasPrefix(f, "web/") || strings.HasPrefix(f, ".agents/") || f == "skills-lock.json"; (err == nil) == (spaOnly && tc.flags != nil) {
					t.Errorf("%s: exists = %v", f, err == nil)
				}
			}
			for _, f := range []string{"package.json", "node_modules", "vite.config.ts", "tsconfig.json"} {
				if _, err := os.Stat(filepath.Join(dir, f)); err == nil {
					t.Errorf("%s: frontend file outside web/", f)
				}
			}

			git := []string{"-c", "user.name=tj", "-c", "user.email=tj@example.com"}
			runIn(t, dir, nil, "git", "add", "-A")
			for f := range strings.SplitSeq(runIn(t, dir, nil, "git", "ls-files"), "\n") {
				if base := filepath.Base(f); strings.HasSuffix(f, ".tmpl") || strings.HasPrefix(base, "_") {
					t.Errorf("template name left in the project: %s", f)
				}
			}
			runIn(t, dir, nil, "git", append(git, "commit", "-qm", "scaffold")...)

			runIn(t, dir, nil, bin, "lint")
			runIn(t, dir, nil, bin, "fmt")
			if out := runIn(t, dir, nil, "git", "status", "--porcelain"); out != "" {
				diff := runIn(t, dir, nil, "git", "diff")
				t.Fatalf("tj fmt changed the scaffold:\n%s\n%s", out, diff)
			}
			runIn(t, dir, nil, "go", "test", "-count=1", "./...")
			if err := os.MkdirAll(filepath.Join(dir, "cmd", "hello"), 0o755); err != nil {
				t.Fatal(err)
			}
			hello := "package main\n\nimport \"fmt\"\n\nfunc main() { fmt.Println(\"hello\") }\n"
			if err := os.WriteFile(filepath.Join(dir, "cmd", "hello", "main.go"), []byte(hello), 0o644); err != nil {
				t.Fatal(err)
			}
			addModeCommand(t, dir, "example.com/e2e/"+tc.name)
			runIn(t, dir, nil, "git", "add", "-A")
			runIn(t, dir, nil, "git", append(git, "commit", "-qm", "cmd/hello and mode")...)
			if got := lastLine(runIn(t, dir, nil, bin, "mode")); got != "dev" {
				t.Fatalf("tj mode = %q, want dev", got)
			}
			help := runIn(t, dir, nil, bin, "--help")
			for _, want := range []string{"tj new <module>", tc.name + " commands", "\n  migrate ", "\n  mode ", "users:set-password <email>"} {
				if !strings.Contains(help, want) {
					t.Errorf("tj --help is missing %q:\n%s", want, help)
				}
			}
			if help := runIn(t, dir, nil, bin, "help", "migrate"); !strings.Contains(help, "Apply all pending migrations") {
				t.Errorf("tj help migrate:\n%s", help)
			}
			runIn(t, dir, nil, bin, "build")
			if out := runIn(t, dir, nil, filepath.Join(dir, "bin", "hello")); out != "hello" {
				t.Fatalf("bin/hello = %q", out)
			}
			binEnv := []string{"SECRET_KEY=0123456789abcdef0123456789abcdef", "DATABASE_URL=postgres://tj@127.0.0.1:1/tj?connect_timeout=1"}
			if got := lastLine(runIn(t, dir, binEnv, filepath.Join(dir, "bin", tc.name), "mode")); got != "serve" {
				t.Fatalf("bin/%s mode = %q, want serve", tc.name, got)
			}

			out := runIn(t, dir, nil, filepath.Join(dir, "bin", tc.name), "version")
			if !strings.HasPrefix(out, tc.name+" ") {
				t.Fatalf("version = %q", out)
			}
			smokeServe(t, filepath.Join(dir, "bin", tc.name), tc.flags == nil)
			if _, err := os.Stat(filepath.Join(dir, "web", "dist", ".gitkeep")); tc.flags == nil && err != nil {
				t.Fatal("tj build did not restore web/dist/.gitkeep")
			}
			if out := runIn(t, dir, nil, "git", "status", "--porcelain"); out != "" {
				t.Fatalf("tj build left changes:\n%s", out)
			}
		})
	}
}

func addModeCommand(t *testing.T, dir, module string) {
	t.Helper()
	src := `package main

import (
	"context"
	"fmt"

	"github.com/urfave/cli/v3"

	"` + module + `/settings"
)

func modeCommand() *cli.Command {
	return &cli.Command{
		Name:  "mode",
		Usage: "Print the mode the app booted in",
		Action: func(ctx context.Context, cmd *cli.Command) error {
			_, err := fmt.Fprintln(cmd.Root().Writer, settings.Get(ctx).Mode)
			return err
		},
	}
}
`
	if err := os.WriteFile(filepath.Join(dir, "mode.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	mainGo := filepath.Join(dir, "main.go")
	data, err := os.ReadFile(mainGo)
	if err != nil {
		t.Fatal(err)
	}
	wired := strings.Replace(string(data), "Commands(commands.SetPassword())", "Commands(commands.SetPassword(), modeCommand())", 1)
	if wired == string(data) {
		t.Fatal("main.go: no Commands(commands.SetPassword()) to add the mode command to")
	}
	if err := os.WriteFile(mainGo, []byte(wired), 0o644); err != nil {
		t.Fatal(err)
	}
}

func lastLine(s string) string {
	return s[strings.LastIndex(s, "\n")+1:]
}

func runIn(t *testing.T, dir string, env []string, name string, args ...string) string {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s %s: %v\n%s", name, strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

func smokeServe(t *testing.T, bin string, spa bool) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)
	ln.Close()

	cmd := exec.Command(bin, "serve")
	cmd.Dir = t.TempDir()
	cmd.Env = append(os.Environ(),
		"PORT="+port,
		"ALLOWED_HOSTS=localhost",
		"SECRET_KEY=0123456789abcdef0123456789abcdef",
		"DATABASE_URL=postgres://tj@127.0.0.1:1/tj?connect_timeout=1",
	)
	var out strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill() }()

	deadline := time.Now().Add(10 * time.Second)
	for {
		res, err := http.Get("http://localhost:" + port + "/health")
		if err == nil {
			res.Body.Close()
			if res.StatusCode != http.StatusServiceUnavailable {
				t.Fatalf("/health = %d, want 503 without a database", res.StatusCode)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("server never answered: %v\n%s", err, out.String())
		}
		time.Sleep(100 * time.Millisecond)
	}

	if spa {
		req, _ := http.NewRequest(http.MethodGet, "http://localhost:"+port+"/login", nil)
		req.Header.Set("Accept", "text/html")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != http.StatusOK || strings.Contains(string(body), "Frontend not built") {
			t.Fatalf("/login = %d, want the built SPA:\n%s", res.StatusCode, body)
		}
	}

	_ = cmd.Process.Signal(os.Interrupt)
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("serve exited with %v\n%s", err, out.String())
		}
	case <-time.After(20 * time.Second):
		t.Fatalf("serve did not stop on SIGINT\n%s", out.String())
	}
	if !strings.Contains(out.String(), "shutting down") {
		t.Fatalf("no graceful shutdown logged:\n%s", out.String())
	}
}
