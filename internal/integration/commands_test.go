package integration_test

import (
	"bufio"
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/urfave/cli/v3"

	"github.com/oldani/tj"
	"github.com/oldani/tj/pg"
	"github.com/oldani/tj/tjtest"
)

func commands() []*cli.Command {
	return []*cli.Command{
		{
			Name:      "users:add",
			ArgsUsage: "<email>",
			Action: func(ctx context.Context, cmd *cli.Command) error {
				if cmd.Args().Len() != 1 {
					return tj.UsageError("expected one <email>")
				}
				name, _ := bufio.NewReader(cmd.Root().Reader).ReadString('\n')
				if _, err := pg.Exec(ctx, `INSERT INTO users (email, password_hash) VALUES ($1, 'x')`, cmd.Args().First()); err != nil {
					return err
				}
				fmt.Fprintln(cmd.Root().ErrWriter, tj.ServicesOf[services](ctx).Greeter.Greet(strings.TrimSpace(name)))
				return nil
			},
		},
		{Name: "boom", Action: func(context.Context, *cli.Command) error { panic("kaboom") }},
		{
			Name: "users:count",
			Action: func(ctx context.Context, cmd *cli.Command) error {
				n, err := pg.Get[int](ctx, `SELECT count(*) FROM users`)
				fmt.Fprintln(cmd.Root().Writer, n)
				return err
			},
		},
	}
}

func TestCommandUsesTheTestDatabase(t *testing.T) {
	t.Parallel()
	tt := tjtest.New(t)
	tt.CreateUser("ada@example.com", "correct horse")

	tt.CommandWithInput("Grace\n", "users:add", "grace@example.com").
		AssertSuccessful().
		AssertErrorOutputContains("hello, Grace").
		AssertOutputMissing("hello")
	tt.Command("users:count").AssertSuccessful().AssertOutputContains("2")
	tt.Command("users:add", "a@example.com", "b@example.com").
		AssertExitCode(2).
		AssertErrorOutputContains("expected one <email>")
	tt.AssertNothingReported()
	tt.Command("users:add", "ada@example.com").AssertFailed().AssertNoOutput()
	tt.AssertReportedWhere(func(err *pgconn.PgError) bool { return err.Code == "23505" })
	tt.Command("boom").AssertExitCode(1)
	tt.AssertReportedWhere(func(err error) bool { return strings.HasPrefix(err.Error(), "panic: kaboom") })
	tt.Command("migrate", "status").AssertSuccessful().AssertOutputContains("00001_init.sql")
}
