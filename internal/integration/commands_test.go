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
	tt.Command("migrate", "status").AssertSuccessful().AssertOutputContains("tj/00001_init.sql").AssertOutputContains("\n00001_init.sql")
}

func TestMigrateLeavesTJTables(t *testing.T) {
	tt := tjtest.New(t)
	tt.Command("migrate", "down").AssertSuccessful().AssertErrorOutputContains("rolled back 00001_init.sql")
	tt.Command("migrate", "down").AssertSuccessful().AssertErrorOutputContains("nothing to roll back")
	if !tjtest.Get[bool](tt, `SELECT to_regclass('tj_jobs') IS NOT NULL AND to_regclass('users') IS NULL`) {
		t.Fatal("migrate down should roll back the app's tables and keep tj's")
	}
	tt.Command("migrate", "up").AssertSuccessful().
		AssertErrorOutputContains("applied 00001_init.sql").
		AssertErrorOutputMissing("tj/")
}

func TestStaleTJTablesStopWorkers(t *testing.T) {
	tt := tjtest.New(t)
	tt.Command("queue", "work", "--once").AssertSuccessful()
	tt.Exec(`DROP TABLE tj_db_version`)
	tt.Command("queue", "work", "--once").AssertFailed()
	tt.AssertReportedWhere(func(err error) bool { return strings.Contains(err.Error(), "migrate up") })
}

func TestAuthNeedsUsersColumns(t *testing.T) {
	tt := tjtest.New(t)
	tt.Exec(`ALTER TABLE users RENAME COLUMN password_hash TO password`)
	tt.Command("queue", "work", "--once").AssertFailed()
	tt.AssertReportedWhere(func(err error) bool {
		return strings.Contains(err.Error(), "tj/auth needs a users table") && strings.Contains(err.Error(), "missing password_hash")
	})
}
