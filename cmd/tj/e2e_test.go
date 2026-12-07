package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestE2E scaffolds a project with the local checkout and runs it through
// tj lint, tj fmt (must be a no-op), go test and tj build. It needs Docker,
// npm and network access, and is skipped with -short.
func TestE2E(t *testing.T) {
	if testing.Short() {
		t.Skip("e2e: skipped with -short")
	}
	repo, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(t.TempDir(), "tj")
	runIn(t, ".", nil, "go", "build", "-o", bin, ".")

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

			for _, f := range []string{".env", ".gitignore", "go.sum", "web/dist/.gitkeep"} {
				_, err := os.Stat(filepath.Join(dir, f))
				if spaOnly := strings.HasPrefix(f, "web/"); (err == nil) == (spaOnly && tc.flags != nil) {
					t.Errorf("%s: exists = %v", f, err == nil)
				}
			}

			git := []string{"-c", "user.name=tj", "-c", "user.email=tj@example.com"}
			runIn(t, dir, nil, "git", "add", "-A")
			runIn(t, dir, nil, "git", append(git, "commit", "-qm", "scaffold")...)

			runIn(t, dir, nil, bin, "lint")
			runIn(t, dir, nil, bin, "fmt")
			if out := runIn(t, dir, nil, "git", "status", "--porcelain"); out != "" {
				diff := runIn(t, dir, nil, "git", "diff")
				t.Fatalf("tj fmt changed the scaffold:\n%s\n%s", out, diff)
			}
			runIn(t, dir, nil, "go", "test", "-count=1", "./...")
			runIn(t, dir, nil, bin, "build")

			out := runIn(t, dir, nil, filepath.Join(dir, "bin", tc.name), "version")
			if !strings.HasPrefix(out, tc.name+" ") {
				t.Fatalf("version = %q", out)
			}
			if _, err := os.Stat(filepath.Join(dir, "web", "dist", ".gitkeep")); tc.flags == nil && err != nil {
				t.Fatal("tj build did not restore web/dist/.gitkeep")
			}
			if out := runIn(t, dir, nil, "git", "status", "--porcelain"); out != "" {
				t.Fatalf("tj build left changes:\n%s", out)
			}
		})
	}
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
