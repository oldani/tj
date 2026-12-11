package tjtest

import (
	"context"
	"crypto/rand"
	"flag"
	"fmt"
	"log/slog"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/testcontainers/testcontainers-go"
	tclog "github.com/testcontainers/testcontainers-go/log"
	"github.com/testcontainers/testcontainers-go/modules/postgres"

	"github.com/oldani/tj"
	"github.com/oldani/tj/auth"
	"github.com/oldani/tj/pg"
)

const Image = "postgres:19"

const templateDB = "tj_template"

var env struct {
	build func() *tj.App
	admin *pgxpool.Pool
	dsn   *url.URL
	clone sync.Mutex
}

func Main(m *testing.M, build func() *tj.App) {
	os.Exit(run(m, build))
}

func run(m *testing.M, build func() *tj.App) int {
	if !flag.Parsed() {
		flag.Parse()
	}
	if testing.Short() {
		return m.Run()
	}
	ctx := context.Background()
	dsn, stop, err := StartPostgres(ctx)
	if err != nil {
		fmt.Fprintln(os.Stderr, "tjtest:", err)
		return 1
	}
	defer stop()
	if err := setup(ctx, dsn, build); err != nil {
		fmt.Fprintln(os.Stderr, "tjtest:", err)
		return 1
	}
	defer env.admin.Close()
	return m.Run()
}

func StartPostgres(ctx context.Context) (string, func(), error) {
	if !testing.Verbose() {
		tclog.SetDefault(tclog.NewNoopLogger())
	}
	c, err := postgres.Run(ctx, Image,
		postgres.WithDatabase("postgres"),
		postgres.WithUsername("postgres"),
		postgres.WithPassword("postgres"),
		postgres.BasicWaitStrategies(),
		testcontainers.WithCmdArgs("-c", "fsync=off", "-c", "synchronous_commit=off", "-c", "full_page_writes=off"),
	)
	if err != nil {
		return "", nil, fmt.Errorf("start %s (is Docker running?): %w", Image, err)
	}
	stop := func() { _ = testcontainers.TerminateContainer(c) }
	dsn, err := c.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		stop()
		return "", nil, err
	}
	return dsn, stop, nil
}

func setup(ctx context.Context, dsn string, build func() *tj.App) error {
	u, err := url.Parse(dsn)
	if err != nil {
		return err
	}
	env.build, env.dsn = build, u
	if env.admin, err = pgxpool.New(ctx, dbURL("postgres")); err != nil {
		return err
	}
	if _, err := env.admin.Exec(ctx, "CREATE DATABASE "+templateDB); err != nil {
		return err
	}
	if os.Getenv("SECRET_KEY") == "" {
		os.Setenv("SECRET_KEY", rand.Text()+rand.Text())
	}
	os.Setenv("DATABASE_URL", dbURL(templateDB))

	inst, err := build().BootDB(ctx, tj.ModeTest)
	if err != nil {
		return err
	}
	defer inst.Close()
	var out strings.Builder
	if err := inst.MigrateUp(ctx, &out); err != nil {
		return fmt.Errorf("migrate template: %w\n%s", err, out.String())
	}
	return nil
}

func dbURL(name string) string {
	u := *env.dsn
	u.Path = "/" + name
	return u.String()
}

type T struct {
	*testing.T

	Ctx context.Context

	app *tj.Instance

	URL string

	Client *Client

	reports *reports
}

func New(t *testing.T, configure ...func(*tj.Settings)) *T {
	t.Helper()
	if testing.Short() {
		t.Skip("tjtest: needs Postgres; skipped with -short")
	}
	if env.build == nil {
		t.Fatal("tjtest: call tjtest.Main from TestMain")
	}
	ctx := t.Context()
	name := "t_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	env.clone.Lock()
	_, err := env.admin.Exec(ctx, "CREATE DATABASE "+name+" TEMPLATE "+templateDB)
	env.clone.Unlock()
	if err != nil {
		t.Fatalf("tjtest: clone database: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, _ = env.admin.Exec(ctx, "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)")
	})

	storageDir := t.TempDir()
	rep := &reports{}
	inst, err := env.build().Boot(context.WithoutCancel(ctx), tj.ModeTest,
		tj.Configure(func(s *tj.Settings) {
			s.DatabaseURL = dbURL(name)
			s.Storage = "local"
			s.StoragePath = storageDir
			for _, fn := range configure {
				fn(s)
			}
		}),
		tj.WithLogger(func(def *slog.Logger, _ *tj.Settings) *slog.Logger {
			return slog.New(recorder{def.Handler(), rep})
		}),
	)
	if err != nil {
		t.Fatalf("tjtest: boot: %v", err)
	}
	h, err := inst.Handler()
	if err != nil {
		inst.Close()
		t.Fatalf("tjtest: handler: %v", err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(func() {
		srv.Close()
		inst.Close()
	})

	base := strings.Replace(srv.URL, "127.0.0.1", "localhost", 1)
	tt := &T{T: t, Ctx: inst.Ctx, app: inst, URL: base, reports: rep}
	tt.Client = tt.NewClient()
	return tt
}

func (t *T) CreateUser(email, password string) uuid.UUID {
	t.Helper()
	hash, err := auth.Hash(password)
	if err != nil {
		t.Fatalf("tjtest: hash: %v", err)
	}
	id, err := pg.Get[uuid.UUID](t.Ctx, `INSERT INTO users (email, password_hash) VALUES ($1, $2) RETURNING id`,
		auth.NormalizeEmail(email), hash)
	if err != nil {
		t.Fatalf("tjtest: create user: %v", err)
	}
	return id
}

func (t *T) Exec(sql string, args ...any) int64 {
	t.Helper()
	n, err := pg.Exec(t.Ctx, sql, args...)
	if err != nil {
		t.Fatalf("tjtest: exec: %v", err)
	}
	return n
}

func Get[R any](t *T, sql string, args ...any) R {
	t.Helper()
	v, err := pg.Get[R](t.Ctx, sql, args...)
	if err != nil {
		t.Fatalf("tjtest: get: %v", err)
	}
	return v
}
