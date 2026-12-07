// Package tjtest runs black-box HTTP tests against a tj app and a real
// Postgres.
//
//	func TestMain(m *testing.M) { tjtest.Main(m, newApp) }
//
//	func newApp() *tj.App {
//		return tj.New(settings.New).Migrations(db.Migrations).Routes(routes.API)
//	}
//
//	func TestMe(t *testing.T) {
//		t.Parallel()
//		tt := tjtest.New(t)
//		id := tt.CreateUser("ada@example.com", "secret-password")
//		tt.Client.LoginAs(id)
//		res := tt.Client.Get("/api/auth/me")
//		res.AssertStatus(http.StatusOK)
//	}
//
// Main starts postgres:19 with testcontainers and migrates a template
// database once; New clones it for each test (CREATE DATABASE … TEMPLATE), so
// tests are isolated and can run in parallel.
package tjtest

import (
	"context"
	"crypto/rand"
	"flag"
	"fmt"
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

// Image is the Postgres image tests run against.
const Image = "postgres:19"

const templateDB = "tj_template"

var env struct {
	build func() *tj.App
	admin *pgxpool.Pool // connected to the "postgres" database
	dsn   *url.URL      // server DSN; Path is replaced per database
	clone sync.Mutex
}

// Main starts Postgres, migrates the template database with the app's
// migrations, runs the tests and stops Postgres. Call it from TestMain.
func Main(m *testing.M, build func() *tj.App) {
	os.Exit(run(m, build))
}

func run(m *testing.M, build func() *tj.App) int {
	if !flag.Parsed() {
		flag.Parse()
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

// StartPostgres starts a throwaway Postgres container and returns the DSN of
// its "postgres" database and a function that stops it.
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

	inst, err := build().Boot(ctx, tj.ModeTest, func(s *tj.Settings) { s.StoragePath = os.TempDir() })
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

// T is a test with its own database and a running app.
type T struct {
	*testing.T
	// Ctx carries the app's settings, pool and storage, like a request; use
	// it to call the app's db functions directly.
	Ctx context.Context
	// App is the booted app instance.
	App *tj.Instance
	// URL is the test server's base URL.
	URL string
	// Client talks to the test server and keeps cookies.
	Client *Client
}

// New clones the template database and starts the app against it. Optional
// configure functions adjust the settings (CORS origins, TTLs, …) for this test.
func New(t *testing.T, configure ...func(*tj.Settings)) *T {
	t.Helper()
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
	inst, err := env.build().Boot(context.WithoutCancel(ctx), tj.ModeTest, func(s *tj.Settings) {
		s.DatabaseURL = dbURL(name)
		s.Storage = "local"
		s.StoragePath = storageDir
		for _, fn := range configure {
			fn(s)
		}
	})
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

	// localhost, not 127.0.0.1: cookie jars treat it as secure, like browsers.
	base := strings.Replace(srv.URL, "127.0.0.1", "localhost", 1)
	tt := &T{T: t, Ctx: inst.Ctx, App: inst, URL: base}
	tt.Client = tt.NewClient()
	return tt
}

// CreateUser inserts a user with a hashed password and returns its ID.
// It only sets the schema-contract columns: id, email and password_hash.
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

// Exec runs SQL against the test database, failing the test on error.
func (t *T) Exec(sql string, args ...any) int64 {
	t.Helper()
	n, err := pg.Exec(t.Ctx, sql, args...)
	if err != nil {
		t.Fatalf("tjtest: exec: %v", err)
	}
	return n
}

// Get runs a query returning one row, failing the test on error.
func Get[R any](t *T, sql string, args ...any) R {
	t.Helper()
	v, err := pg.Get[R](t.Ctx, sql, args...)
	if err != nil {
		t.Fatalf("tjtest: get: %v", err)
	}
	return v
}
