package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"

	"github.com/oldani/tj/cmd/tj/internal/nocomments"
)

func cmdBuild() error {
	bins, err := mainPackages()
	if err != nil {
		return err
	}
	defer restoreGitkeep()
	if hasFrontend() {
		step("npm run build (web)")
		if err := cmdIn(webDir, "npm", "run", "build").Run(); err != nil {
			return err
		}
	}
	version := "dev"
	if out, err := exec.Command("git", "describe", "--tags", "--always", "--dirty").Output(); err == nil {
		version = strings.TrimSpace(string(out))
	}
	var outs []string
	for _, b := range bins {
		outs = append(outs, b.out)
	}
	step("go build → %s (%s)", strings.Join(outs, ", "), version)
	for _, b := range bins {
		if err := runCmd("go", "build", "-trimpath",
			"-ldflags", "-X github.com/oldani/tj.version="+version,
			"-o", b.out, b.pkg); err != nil {
			return err
		}
	}
	return nil
}

type binary struct{ pkg, out string }

func mainPackages() ([]binary, error) {
	if !fileExists("go.mod") {
		return nil, errors.New("no go.mod here; run tj in a project directory")
	}
	args := []string{"list", "-f", `{{if eq .Name "main"}}{{.ImportPath}}{{end}}`, "."}
	if fileExists("cmd") {
		args = append(args, "./cmd/...")
	}
	list := exec.Command("go", args...)
	list.Stderr = os.Stderr
	out, err := list.Output()
	if err != nil {
		return nil, err
	}
	var bins []binary
	byName := map[string]string{}
	for _, pkg := range strings.Fields(string(out)) {
		name := path.Base(pkg)
		if prev, ok := byName[name]; ok {
			return nil, fmt.Errorf("%s and %s would both build bin/%s; rename one", prev, pkg, name)
		}
		byName[name] = pkg
		bins = append(bins, binary{pkg: pkg, out: filepath.Join("bin", name)})
	}
	if len(bins) == 0 {
		return nil, errors.New("no main package in . or cmd/")
	}
	return bins, nil
}

func cmdLint() error {
	type check struct {
		dir  string
		args []string
	}
	checks := []check{{".", []string{"go", "tool", "golangci-lint", "run", "./..."}}}
	if hasFrontend() {
		checks = append(checks,
			check{webDir, []string{nodeBin("oxlint"), "--deny-warnings"}},
			check{webDir, []string{nodeBin("tsc"), "--noEmit", "-p", "."}},
		)
	}
	var failed []string
	for _, c := range checks {
		name := path.Base(c.args[0])
		where := ""
		if c.dir != "." {
			where = " (" + c.dir + ")"
		}
		step("%s %s%s", name, strings.Join(c.args[1:], " "), where)
		if err := cmdIn(c.dir, c.args[0], c.args[1:]...).Run(); err != nil {
			failed = append(failed, name)
		}
	}
	step("nocomments")
	if !lintComments() {
		failed = append(failed, "nocomments")
	}
	if len(failed) > 0 {
		return fmt.Errorf("lint failed: %s", strings.Join(failed, ", "))
	}
	return nil
}

func lintComments() bool {
	found, err := nocomments.Check(".")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return false
	}
	for _, v := range found {
		fmt.Fprintln(os.Stderr, v)
	}
	return len(found) == 0
}

func cmdFmt() error {
	step("golangci-lint fmt")
	if err := runCmd("go", "tool", "golangci-lint", "fmt"); err != nil {
		return err
	}
	if hasFrontend() {
		step("oxfmt (web)")
		return cmdIn(webDir, nodeBin("oxfmt")).Run()
	}
	return nil
}

func nodeBin(name string) string {
	return filepath.Join("node_modules", ".bin", name)
}

func cmdIn(dir, name string, args ...string) *exec.Cmd {
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return cmd
}
