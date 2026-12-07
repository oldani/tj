package tj

import (
	"context"
	"fmt"
	"os"
	"runtime"

	"github.com/urfave/cli/v3"
	"golang.org/x/term"
)

// Command returns the app's command line: serve (default), migrate, version
// and the app's own commands.
func (a *App) Command() *cli.Command {
	cmds := []*cli.Command{
		{
			Name:   "serve",
			Usage:  "Run the HTTP server",
			Action: a.serveAction(ModeServe),
		},
		{
			Name:   "dev",
			Usage:  "Run the HTTP server in dev mode (used by tj dev)",
			Hidden: true,
			Action: a.serveAction(ModeDev),
		},
		{
			Name:  "migrate",
			Usage: "Manage database migrations",
			Commands: []*cli.Command{
				{Name: "up", Usage: "Apply all pending migrations", Action: a.withInstance(func(ctx context.Context, i *Instance, cmd *cli.Command) error {
					return i.MigrateUp(ctx, cmd.Root().Writer)
				})},
				{Name: "down", Usage: "Roll back the latest migration", Action: a.withInstance(func(ctx context.Context, i *Instance, cmd *cli.Command) error {
					return i.MigrateDown(ctx, cmd.Root().Writer)
				})},
				{Name: "status", Usage: "Show migration status", Action: a.withInstance(func(ctx context.Context, i *Instance, cmd *cli.Command) error {
					return i.MigrateStatus(ctx, cmd.Root().Writer)
				})},
				{Name: "create", Usage: "Create a SQL migration in " + MigrationsDir, ArgsUsage: "<name>", Action: func(_ context.Context, cmd *cli.Command) error {
					return createMigration(cmd.Args().First(), cmd.Root().Writer)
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
	}
	for _, c := range a.commands {
		cmds = append(cmds, a.bootActions(c))
	}
	return &cli.Command{
		Name:           a.name,
		Usage:          a.name + " server and commands",
		DefaultCommand: "serve",
		Commands:       cmds,
		Writer:         os.Stdout,
		ErrWriter:      os.Stderr,
	}
}

func (a *App) serveAction(mode Mode) cli.ActionFunc {
	return func(ctx context.Context, _ *cli.Command) error {
		i, err := a.Boot(ctx, mode, nil)
		if err != nil {
			return err
		}
		return i.serve(ctx)
	}
}

// withInstance boots the app for a command, with text logs on stderr.
func (a *App) withInstance(fn func(ctx context.Context, i *Instance, cmd *cli.Command) error) cli.ActionFunc {
	return func(ctx context.Context, cmd *cli.Command) error {
		i, err := a.Boot(ctx, ModeServe, nil)
		if err != nil {
			return err
		}
		defer i.Close()
		i.Logger = textLogger(os.Stderr, i.Settings.LogLevel, term.IsTerminal(int(os.Stderr.Fd())))
		i.Ctx = i.Attach(ctx)
		return fn(i.Ctx, i, cmd)
	}
}

// bootActions returns a copy of c (and its subcommands) whose actions
// receive a booted context. The app's registered commands are left as they
// are, so building the command line twice doesn't wrap actions twice.
func (a *App) bootActions(c *cli.Command) *cli.Command {
	clone := *c
	if act := c.Action; act != nil {
		clone.Action = a.withInstance(func(ctx context.Context, _ *Instance, cmd *cli.Command) error {
			return act(ctx, cmd)
		})
	}
	clone.Commands = make([]*cli.Command, len(c.Commands))
	for n, sub := range c.Commands {
		clone.Commands[n] = a.bootActions(sub)
	}
	return &clone
}
