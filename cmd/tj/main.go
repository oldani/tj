package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime/debug"
	"slices"

	"golang.org/x/mod/modfile"
)

const usage = `tj — Go APIs with Gin, pgx and Postgres, plus an optional Solid frontend.

Usage:
  tj new <module> [--api-only]   Create a project in ./<name>
  tj dev                         Run compose services, the Go server (live reload), Vite
                                 and the processes in Procfile.dev
  tj build                       Build the frontend and bin/<name> for . and each main package in cmd/
  tj lint                        Run golangci-lint, nocomments, oxlint and tsc --noEmit
  tj fmt                         Format Go (gofumpt) and TypeScript (oxfmt)
  tj version                     Print tj's version
  tj <command> [args]            Run an app command in dev mode: go run . <command> [args]
  tj help <command>              Show an app command's arguments and flags
`

func main() {
	if err := run(os.Args[1:]); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			os.Exit(exit.ExitCode())
		}
		fmt.Fprintln(os.Stderr, "tj:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		printHelp()
		return nil
	}
	switch args[0] {
	case "-h", "--help":
		printHelp()
		return nil
	case "help":
		if len(args) == 1 {
			printHelp()
			return nil
		}
		return forward(append(args[1:], "--help"))
	case "new":
		return cmdNew(args[1:])
	case "dev":
		return cmdDev()
	case "build":
		return cmdBuild()
	case "lint":
		return cmdLint()
	case "fmt":
		return cmdFmt()
	case "-v", "--version":
		fmt.Println("tj", cliVersion())
		return nil
	case "version":

		if !fileExists("go.mod") {
			fmt.Println("tj", cliVersion())
			return nil
		}
	}
	return forward(args)
}

func printHelp() {
	fmt.Print(usage)
	if !isApp() {
		return
	}
	fmt.Println()
	out, err := exec.Command("go", "run", "-ldflags="+devLdflags, ".", "--help").Output()
	if err != nil {
		fmt.Println("App commands unavailable: go run . --help failed (run it to see why)")
		return
	}
	os.Stdout.Write(out)
}

func isApp() bool {
	data, err := os.ReadFile("go.mod")
	if err != nil {
		return false
	}
	f, err := modfile.ParseLax("go.mod", data, nil)
	if err != nil {
		return false
	}
	return slices.ContainsFunc(f.Require, func(r *modfile.Require) bool { return r.Mod.Path == "github.com/oldani/tj" })
}

func cliVersion() string {
	if bi, ok := debug.ReadBuildInfo(); ok && bi.Main.Version != "" {
		return bi.Main.Version
	}
	return "(devel)"
}

func forward(args []string) error {
	if !fileExists("go.mod") {
		return fmt.Errorf("unknown command %q (and no go.mod here to forward it to)", args[0])
	}
	if err := loadDotenv(".env"); err != nil {
		return err
	}
	return runCmd("go", append([]string{"run", "-ldflags=" + devLdflags, "."}, args...)...)
}

const devLdflags = "-X=github.com/oldani/tj.mode=dev"

func runCmd(name string, args ...string) error {
	cmd := exec.Command(name, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return cmd.Run()
}

func fileExists(name string) bool {
	_, err := os.Stat(name)
	return err == nil
}
