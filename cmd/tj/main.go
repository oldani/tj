// Command tj creates and runs tj projects.
//
//	tj new <module> [--api-only]   scaffold a project
//	tj dev                         Postgres + Go (live reload) + Vite
//	tj build                       frontend + bin/<name>
//	tj lint                        golangci-lint, oxlint, tsc --noEmit
//	tj fmt                         gofumpt (golangci-lint fmt), oxfmt
//	tj <anything else>             go run . <anything else>, with .env loaded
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
  tj dev                         Run Postgres, the Go server (live reload) and Vite
  tj build                       Build the frontend and bin/<name>
  tj lint                        Run golangci-lint, oxlint and tsc --noEmit
  tj fmt                         Format Go (gofumpt) and TypeScript (oxfmt)
  tj version                     Print tj's version
  tj <command> [args]            Run an app command: go run . <command> [args]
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
		// `tj version` inside a project is the app's version command.
		if !fileExists("go.mod") {
			fmt.Println("tj", cliVersion())
			return nil
		}
	}
	return forward(args)
}

// cliVersion is the module version tj was installed at, e.g. v0.3.1.
func cliVersion() string {
	if bi, ok := debug.ReadBuildInfo(); ok && bi.Main.Version != "" {
		return bi.Main.Version
	}
	return "(devel)"
}

// forward runs `go run . <args>` with .env loaded.
func forward(args []string) error {
	if !fileExists("go.mod") {
		return fmt.Errorf("unknown command %q (and no go.mod here to forward it to)", args[0])
	}
	if err := loadDotenv(".env"); err != nil {
		return err
	}
	return runCmd("go", append([]string{"run", "."}, args...)...)
}

// runCmd runs a command attached to the terminal.
func runCmd(name string, args ...string) error {
	cmd := exec.Command(name, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return cmd.Run()
}

func fileExists(name string) bool {
	_, err := os.Stat(name)
	return err == nil
}
