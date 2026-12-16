# Commands

App commands are urfave/cli v3 commands registered with `Commands(...)`; flags,
arguments, aliases and `--help` are urfave's. Each action gets a context
carrying the settings, pool, storage, services and a text logger on stderr.

```go
func Prune() *cli.Command {
	return &cli.Command{
		Name:  "posts:prune",
		Usage: "Delete drafts nobody has edited in a while",
		Flags: []cli.Flag{&cli.IntFlag{Name: "days", Value: 30}},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			n, err := db.PruneDrafts(ctx, cmd.Int("days"))
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.Root().ErrWriter, "deleted %d drafts\n", n)
			return nil
		},
	}
}
```

- **Output:** results (tables, IDs, anything a script pipes) go to
  `cmd.Root().Writer` (stdout); progress and messages go to
  `cmd.Root().ErrWriter` (stderr). Read input from `cmd.Root().Reader`. Never
  use `os.Stdout`/`os.Stdin` directly, or `tt.Command` can't capture them.
- **Exit status:** `nil` → 0. An error → 1, logged at ERROR as
  `command failed` with `command` and `err` (panics too, with `stack`), so cron
  failures reach the same place as 5xx. `tj.UsageError("expected one <email>")`
  or a bad flag/missing required flag → 2 with a `--help` hint, not logged.
  `cli.Exit("3 broken links", 3)` → that status with its message (empty for
  none), not logged. An error wrapping `context.Canceled` after Ctrl-C or
  SIGTERM → 130, silently.
- **Names:** `posts:prune` is listed under `posts` in `--help` (set
  `Category` to override); `tj --help` lists the same commands below tj's
  own. A name or alias already taken (`serve`, `migrate`, `queue`,
  `version`, `help`, or another command) panics at startup, and so do
  `new`, `dev`, `build`, `lint` and `fmt`, which `tj` runs itself.
  An unknown command is a usage error, not `serve`.
- **Signals:** Ctrl-C/SIGTERM cancel the action's context, so a query in
  flight fails; a second Ctrl-C kills the process. To finish the current
  batch before stopping, run each batch on `context.WithoutCancel(ctx)` and
  check `ctx` between batches:

  ```go
  for {
  	n, err := db.PruneBatch(context.WithoutCancel(ctx), 100)
  	if err != nil || n == 0 {
  		return err
  	}
  	if ctx.Err() != nil {
  		fmt.Fprintln(cmd.Root().ErrWriter, "stopped; run again to delete the rest")
  		return cli.Exit("", 130)
  	}
  }
  ```
