package main

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strconv"
	"strings"
)

// cmdBuild builds the frontend, then bin/<name> with the version from git.
func cmdBuild() error {
	name, err := binaryName()
	if err != nil {
		return err
	}
	defer restoreGitkeep()
	if hasFrontend() {
		step("npm run build")
		if err := runCmd("npm", "run", "build"); err != nil {
			return err
		}
	}
	version := "dev"
	if out, err := exec.Command("git", "describe", "--tags", "--always", "--dirty").Output(); err == nil {
		version = strings.TrimSpace(string(out))
	}
	out := filepath.Join("bin", name)
	step("go build → %s (%s)", out, version)
	return runCmd("go", "build", "-trimpath",
		"-ldflags", "-X github.com/oldani/tj.version="+version,
		"-o", out, ".")
}

// cmdLint runs every linter, reporting all failures.
func cmdLint() error {
	checks := [][]string{{"go", "tool", "golangci-lint", "run", "./..."}}
	if hasFrontend() {
		checks = append(checks,
			[]string{nodeBin("oxlint"), "--deny-warnings"},
			[]string{nodeBin("tsc"), "--noEmit", "-p", "."},
		)
	}
	var failed []string
	for _, c := range checks {
		step("%s %s", path.Base(c[0]), strings.Join(c[1:], " "))
		if err := runCmd(c[0], c[1:]...); err != nil {
			failed = append(failed, path.Base(c[0]))
		}
	}
	if len(failed) > 0 {
		return fmt.Errorf("lint failed: %s", strings.Join(failed, ", "))
	}
	return nil
}

// cmdFmt formats Go (gofumpt via golangci-lint) and the frontend (oxfmt).
func cmdFmt() error {
	step("golangci-lint fmt")
	if err := runCmd("go", "tool", "golangci-lint", "fmt"); err != nil {
		return err
	}
	if hasFrontend() {
		step("oxfmt")
		return runCmd(nodeBin("oxfmt"))
	}
	return nil
}

func nodeBin(name string) string {
	return filepath.Join("node_modules", ".bin", name)
}

// binaryName is the last segment of the module path in go.mod.
func binaryName() (string, error) {
	f, err := os.Open("go.mod")
	if err != nil {
		return "", errors.New("no go.mod here; run tj in a project directory")
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if mod, ok := strings.CutPrefix(strings.TrimSpace(sc.Text()), "module "); ok {
			mod = strings.TrimSpace(mod)
			if unq, err := strconv.Unquote(mod); err == nil {
				mod = unq
			}
			return path.Base(mod), nil
		}
	}
	return "", errors.New("go.mod has no module line")
}

// cmdIn returns a command running in dir, attached to the terminal.
func cmdIn(dir, name string, args ...string) *exec.Cmd {
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return cmd
}
