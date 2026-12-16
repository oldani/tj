package main_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHelpOutsideATJAppOnlyShowsTJ(t *testing.T) {
	t.Parallel()
	ran := filepath.Join(t.TempDir(), "ran")
	dir := project(t, map[string]string{"main.go": `package main

import "os"

func main() { _ = os.WriteFile(os.Getenv("RAN"), nil, 0o644) }
`})
	for _, args := range [][]string{nil, {"--help"}, {"help"}} {
		out, err := tj(t, dir, []string{"RAN=" + ran}, args...)
		if err != nil {
			t.Fatalf("tj %v: %v\n%s", args, err, out)
		}
		if !strings.HasSuffix(out, "Show an app command's arguments and flags") {
			t.Errorf("tj %v printed more than its own help:\n%s", args, out)
		}
	}
	if _, err := os.Stat(ran); !os.IsNotExist(err) {
		t.Fatalf("tj --help ran a project that doesn't use tj: %v", err)
	}
}

func TestHelpSurvivesAnAppThatDoesNotBuild(t *testing.T) {
	t.Parallel()
	repo, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	dir := project(t, map[string]string{
		"go.mod":  "module example.com/shop\n\ngo 1.27\n\nrequire github.com/oldani/tj v0.0.0\n\nreplace github.com/oldani/tj => " + repo + "\n",
		"main.go": "package main\n\nfunc main() { undefined() }\n",
	})
	out, err := tj(t, dir, nil, "--help")
	if err != nil {
		t.Fatalf("tj --help: %v\n%s", err, out)
	}
	if !strings.Contains(out, "tj new <module>") || !strings.HasSuffix(out, "App commands unavailable: go run . --help failed (run it to see why)") {
		t.Fatalf("tj --help:\n%s", out)
	}
}
