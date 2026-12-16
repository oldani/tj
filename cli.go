package tj

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"

	"github.com/urfave/cli/v3"
	"golang.org/x/term"

	"github.com/oldani/tj/internal/migrate"
)

func (a *App) Command() *cli.Command { return a.command(a.open) }

func (i *Instance) RunCommand(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	a := i.app
	root := a.command(func(context.Context, bool) (*Instance, func(), error) { return i, func() {}, nil })
	root.Reader, root.Writer, root.ErrWriter = stdin, stdout, stderr
	return exitCode(ctx, root.Run(ctx, append([]string{a.name}, args...)), stderr)
}

func UsageError(format string, args ...any) error {
	return &usageError{err: fmt.Errorf(format, args...)}
}

type usageError struct {
	err     error
	command string
}

func (e *usageError) Error() string { return e.err.Error() }
func (e *usageError) Unwrap() error { return e.err }

func exitCode(ctx context.Context, err error, stderr io.Writer) int {
	var usage *usageError
	var exit cli.ExitCoder
	var envErr *EnvError
	var reported *reportedError
	switch {
	case err == nil:
		return 0
	case ctx.Err() != nil && errors.Is(err, context.Canceled):
		return 130
	case errors.As(err, &usage):
		fmt.Fprintf(stderr, "Incorrect usage: %s\nRun '%s --help' for usage.\n", usage.err, usage.command)
		return 2
	case errors.As(err, &exit):
		if msg := err.Error(); msg != "" {
			fmt.Fprintln(stderr, msg)
		}
		return exit.ExitCode()
	case errors.As(err, &reported):
		return 1
	case errors.As(err, &envErr):
		fmt.Fprintln(stderr, envErr.Error())
		return 1
	default:
		fmt.Fprintln(stderr, "error:", err)
		return 1
	}
}

var cliCommands = []string{"new", "dev", "build", "lint", "fmt"}

type opener func(ctx context.Context, full bool) (*Instance, func(), error)

func (a *App) open(ctx context.Context, full bool) (*Instance, func(), error) {
	boot := a.BootDB
	if full {
		boot = a.Boot
	}
	i, err := boot(ctx, Mode(mode), WithLogger(func(_ *slog.Logger, s *Settings) *slog.Logger {
		return textLogger(os.Stderr, s.LogLevel, term.IsTerminal(int(os.Stderr.Fd())))
	}))
	if err != nil {
		return nil, nil, err
	}
	return i, i.Close, nil
}

func (a *App) builtins(open opener) []*cli.Command {
	dbAction := func(fn func(context.Context, *Instance, *cli.Command) error) cli.ActionFunc {
		return withInstance(open, false, fn)
	}
	return append([]*cli.Command{
		{
			Name:   "serve",
			Usage:  "Run the HTTP server",
			Flags:  []cli.Flag{addrFlag()},
			Action: a.serveAction,
		},
		{
			Name:  "migrate",
			Usage: "Manage database migrations",
			Commands: []*cli.Command{
				{Name: "up", Usage: "Apply all pending migrations", Action: dbAction(func(ctx context.Context, i *Instance, cmd *cli.Command) error {
					return i.MigrateUp(ctx, cmd.Root().ErrWriter)
				})},
				{Name: "down", Usage: "Roll back the latest migration", Action: dbAction(func(ctx context.Context, i *Instance, cmd *cli.Command) error {
					return migrate.Down(ctx, i.pool, a.migrations, cmd.Root().ErrWriter)
				})},
				{Name: "status", Usage: "Show migration status", Action: dbAction(func(ctx context.Context, i *Instance, cmd *cli.Command) error {
					return migrate.Status(ctx, i.pool, a.migrations, cmd.Root().Writer)
				})},
				{Name: "create", Usage: "Create a SQL migration in " + migrate.Dir, ArgsUsage: "<name>", Action: func(_ context.Context, cmd *cli.Command) error {
					err := migrate.Create(cmd.Args().First(), cmd.Root().ErrWriter)
					if errors.Is(err, migrate.ErrNoName) {
						return UsageError("%s", err)
					}
					return err
				}},
			},
		},
		{
			Name:  "version",
			Usage: "Print the version",
			Action: func(_ context.Context, cmd *cli.Command) error {
				fmt.Fprintf(cmd.Root().Writer, "%s %s (tj %s, %s)\n", a.name, version, tjVersion(), runtime.Version())
				return nil
			},
		},
	}, a.queueCommands(open)...)
}

func (a *App) command(open opener) *cli.Command {
	cmds := a.builtins(open)
	for _, c := range a.commands {
		clone := bootActions(open, c)
		if prefix, _, ok := strings.Cut(c.Name, ":"); ok && clone.Category == "" {
			clone.Category = prefix
		}
		cmds = append(cmds, clone)
	}
	root := &cli.Command{
		Name:                          a.name,
		Usage:                         a.name + " server and commands",
		CustomRootCommandHelpTemplate: rootHelp,
		DefaultCommand:                "serve",
		Commands:                      cmds,
		Writer:                        os.Stdout,
		ErrWriter:                     os.Stderr,
		ExitErrHandler:                func(context.Context, *cli.Command, error) {},
	}
	wrapCommands(root)
	return root
}

const rootHelp = `{{.Name}} commands (serve runs when none is given):{{range .VisibleCategories}}{{if .Name}}

  {{.Name}}:{{range .VisibleCommands}}
    {{join .Names ", "}}{{if .ArgsUsage}} {{.ArgsUsage}}{{end}}{{"\t"}}{{.Usage}}{{end}}{{else}}{{range .VisibleCommands}}{{if ne .Name "help"}}
  {{join .Names ", "}}{{if .ArgsUsage}} {{.ArgsUsage}}{{end}}{{"\t"}}{{.Usage}}{{end}}{{end}}{{end}}{{end}}
`

func wrapCommands(c *cli.Command) {
	c.OnUsageError = func(_ context.Context, cmd *cli.Command, err error, _ bool) error {
		return &usageError{err: err, command: cmd.FullName()}
	}
	if act := c.Action; act != nil {
		c.Action = func(ctx context.Context, cmd *cli.Command) error {
			err := act(ctx, cmd)
			var usage *usageError
			if errors.As(err, &usage) && usage.command == "" {
				usage.command = cmd.FullName()
			}
			return err
		}
	}
	for _, sub := range c.Commands {
		wrapCommands(sub)
	}
}

func (a *App) serveAction(ctx context.Context, cmd *cli.Command) error {
	if cmd.Args().Present() {
		return &usageError{err: fmt.Errorf("unknown command %q", cmd.Args().First()), command: cmd.Root().Name}
	}
	addr := cmd.String("addr")
	if addr != "" {
		if _, _, err := net.SplitHostPort(addr); err != nil {
			return &usageError{err: fmt.Errorf("--addr %q: want host:port, like 127.0.0.1:8080", addr), command: cmd.FullName()}
		}
	}
	i, err := a.Boot(ctx, Mode(mode))
	if err != nil {
		return err
	}
	return i.serve(ctx, addr)
}

func addrFlag() cli.Flag {
	return &cli.StringFlag{Name: "addr", Usage: "address to listen on, like 127.0.0.1:8080 (default: :PORT)"}
}

func withInstance(open opener, full bool, fn func(ctx context.Context, i *Instance, cmd *cli.Command) error) cli.ActionFunc {
	return func(ctx context.Context, cmd *cli.Command) error {
		i, done, err := open(ctx, full)
		if err != nil {
			return err
		}
		defer done()
		ctx = i.Attach(ctx)
		stack, err := runAction(ctx, i, cmd, fn)
		if !failed(ctx, err) {
			return err
		}
		attrs := []any{"command", cmd.FullName(), "err", err}
		if stack != "" {
			attrs = append(attrs, "stack", stack)
		}
		i.logger.ErrorContext(ctx, "command failed", attrs...)
		return &reportedError{err}
	}
}

func runAction(ctx context.Context, i *Instance, cmd *cli.Command, fn func(context.Context, *Instance, *cli.Command) error) (stack string, err error) {
	defer func() {
		p := recover()
		if p == nil {
			return
		}
		if perr, ok := p.(error); ok {
			err = fmt.Errorf("panic: %w", perr)
		} else {
			err = fmt.Errorf("panic: %v", p)
		}
		stack = string(debug.Stack())
	}()
	return "", fn(ctx, i, cmd)
}

func failed(ctx context.Context, err error) bool {
	var usage *usageError
	var exit cli.ExitCoder
	return err != nil && !errors.As(err, &usage) && !errors.As(err, &exit) &&
		(ctx.Err() == nil || !errors.Is(err, context.Canceled))
}

type reportedError struct{ err error }

func (e *reportedError) Error() string { return e.err.Error() }
func (e *reportedError) Unwrap() error { return e.err }

func bootActions(open opener, c *cli.Command) *cli.Command {
	clone := *c
	if act := c.Action; act != nil {
		clone.Action = withInstance(open, true, func(ctx context.Context, _ *Instance, cmd *cli.Command) error {
			return act(ctx, cmd)
		})
	}
	clone.Commands = make([]*cli.Command, len(c.Commands))
	for n, sub := range c.Commands {
		clone.Commands[n] = bootActions(open, sub)
	}
	return &clone
}

func (a *App) checkNames(cmds []*cli.Command) {
	taken := map[string]bool{"help": true, "h": true}
	for _, c := range a.builtins(nil) {
		taken[c.Name] = true
	}
	for _, c := range slices.Concat(a.commands, cmds) {
		for _, name := range append([]string{c.Name}, c.Aliases...) {
			if slices.Contains(cliCommands, name) {
				panic(fmt.Sprintf("tj: command %q is reserved by the tj CLI (tj %s runs its own command)", name, name))
			}
			if taken[name] {
				panic(fmt.Sprintf("tj: command %q is defined twice (by name or alias)", name))
			}
			taken[name] = true
		}
	}
}
