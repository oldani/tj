package tests

import (
	"bufio"
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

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
				name, _ := bufio.NewReader(cmd.Root().Reader).ReadString('\n')
				if _, err := pg.Exec(ctx, `INSERT INTO users (email, password_hash) VALUES ($1, 'x')`, cmd.Args().First()); err != nil {
					return err
				}
				fmt.Fprintln(cmd.Root().ErrWriter, tj.ServicesOf[services](ctx).Greeter.Greet(strings.TrimSpace(name)))
				return nil
			},
		},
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
	tt.AssertNothingReported()
	tt.Command("users:add", "ada@example.com").AssertFailed().AssertNoOutput()
	tt.AssertReportedWhere(func(err *pgconn.PgError) bool { return err.Code == "23505" })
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

var slowMigration = fstest.MapFS{"20990101000000_slow.sql": {Data: []byte(
	"-- +goose Up\nCREATE TABLE migrate_race (id int);\nSELECT pg_sleep(0.5);\n\n-- +goose Down\nDROP TABLE migrate_race;\n",
)}}

func bootSlowMigration(tt *tjtest.T, opts ...tj.BootOption) *tj.Instance {
	tt.Helper()
	dsn := tj.Configure(func(s *tj.Settings) { s.DatabaseURL = pg.Pool(tt.Ctx).Config().ConnString() })
	inst, err := tj.New(newSettings).Migrations(slowMigration).Boot(tt.Ctx, tj.ModeTest, append(opts, dsn)...)
	if err != nil {
		tt.Fatal(err)
	}
	tt.Cleanup(inst.Close)
	return inst
}

func TestConcurrentMigrateUpTakesTurns(t *testing.T) {
	t.Parallel()
	tt := tjtest.New(t)
	inst := bootSlowMigration(tt)
	var outs [2]strings.Builder
	var errs [2]error
	var wg sync.WaitGroup
	for i := range 2 {
		wg.Go(func() { errs[i] = inst.MigrateUp(tt.Ctx, &outs[i]) })
	}
	wg.Wait()
	got := outs[0].String() + outs[1].String()
	if errs[0] != nil || errs[1] != nil || strings.Count(got, "applied 20990101000000_slow.sql") != 1 || !strings.Contains(got, "no pending migrations") {
		t.Fatalf("errs = %v, output:\n%s", errs, got)
	}
}

func TestStartWarnsAboutPendingAppMigrations(t *testing.T) {
	t.Parallel()
	tt := tjtest.New(t)
	b := &bare{t: t}
	inst := bootSlowMigration(tt, logTo(b))
	const warning = "the database has pending migrations; run `tests.test migrate up`"
	work := func() {
		t.Helper()
		var out strings.Builder
		if code := inst.RunCommand(tt.Ctx, []string{"queue", "work", "--once"}, strings.NewReader(""), &out, &out); code != 0 {
			t.Fatalf("queue work: exit %d\n%s", code, out.String())
		}
	}
	work()
	if !strings.Contains(b.Logs(), warning) {
		t.Fatalf("no warning in logs:\n%s", b.Logs())
	}
	var out strings.Builder
	if err := inst.MigrateUp(tt.Ctx, &out); err != nil {
		t.Fatal(err)
	}
	b.mu.Lock()
	b.logs.Reset()
	b.mu.Unlock()
	work()
	if strings.Contains(b.Logs(), warning) {
		t.Fatalf("warned after migrate up:\n%s", b.Logs())
	}
}
