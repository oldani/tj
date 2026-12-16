package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime/debug"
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
                                 (migrate up|down|status|create, users:set-password, …)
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
		fmt.Print(usage)
		return nil
	}
	switch args[0] {
	case "-h", "--help", "help":
		fmt.Print(usage)
		return nil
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
