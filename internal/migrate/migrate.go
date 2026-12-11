package migrate

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/lock"
)

const Dir = "db/migrations"

//go:embed migrations/*.sql
var ownMigrations embed.FS

const ownVersionTable = "tj_db_version"

var ErrNoName = errors.New("a migration name is required")

type set struct {
	prefix string
	*goose.Provider
}

type migrator struct {
	own set
	app *set
	db  *sql.DB
}

func open(pool *pgxpool.Pool, app fs.FS) (*migrator, error) {
	fsys, err := fs.Sub(ownMigrations, "migrations")
	if err != nil {
		return nil, err
	}
	locker, err := lock.NewPostgresSessionLocker(lock.WithLockTimeout(1, 900))
	if err != nil {
		return nil, err
	}
	m := &migrator{own: set{prefix: "tj/"}, db: stdlib.OpenDBFromPool(pool)}
	m.own.Provider, err = goose.NewProvider(goose.DialectPostgres, m.db, fsys,
		goose.WithTableName(ownVersionTable), goose.WithDisableGlobalRegistry(true), goose.WithSessionLocker(locker))
	if err == nil && app != nil {
		m.app = &set{}
		m.app.Provider, err = goose.NewProvider(goose.DialectPostgres, m.db, app, goose.WithSessionLocker(locker))
	}
	if err != nil {
		m.db.Close()
		return nil, err
	}
	return m, nil
}

func (m *migrator) sets() []set {
	if m.app == nil {
		return []set{m.own}
	}
	return []set{m.own, *m.app}
}

func Up(ctx context.Context, pool *pgxpool.Pool, app fs.FS, out io.Writer) error {
	m, err := open(pool, app)
	if err != nil {
		return err
	}
	defer m.db.Close()
	applied := 0
	for _, s := range m.sets() {
		results, err := s.Up(ctx)
		for _, r := range results {
			fmt.Fprintf(out, "applied %s%s (%s)\n", s.prefix, r.Source.Path, r.Duration.Round(time.Millisecond))
		}
		applied += len(results)
		if err != nil {
			return err
		}
	}
	if applied == 0 {
		fmt.Fprintln(out, "no pending migrations")
	}
	return nil
}

func Down(ctx context.Context, pool *pgxpool.Pool, app fs.FS, out io.Writer) error {
	m, err := open(pool, app)
	if err != nil {
		return err
	}
	defer m.db.Close()
	if m.app == nil {
		fmt.Fprintln(out, "nothing to roll back")
		return nil
	}
	r, err := m.app.Down(ctx)
	if errors.Is(err, goose.ErrNoNextVersion) {
		fmt.Fprintln(out, "nothing to roll back")
		return nil
	}
	if r != nil {
		fmt.Fprintf(out, "rolled back %s (%s)\n", r.Source.Path, r.Duration.Round(time.Millisecond))
	}
	return err
}

func Status(ctx context.Context, pool *pgxpool.Pool, app fs.FS, out io.Writer) error {
	m, err := open(pool, app)
	if err != nil {
		return err
	}
	defer m.db.Close()
	w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "MIGRATION\tSTATE\tAPPLIED AT")
	for _, s := range m.sets() {
		status, err := s.Status(ctx)
		if err != nil {
			return err
		}
		for _, st := range status {
			at := ""
			if !st.AppliedAt.IsZero() {
				at = st.AppliedAt.Local().Format(time.DateTime)
			}
			fmt.Fprintf(w, "%s%s\t%s\t%s\n", s.prefix, st.Source.Path, st.State, at)
		}
	}
	return w.Flush()
}

func OwnPending(ctx context.Context, pool *pgxpool.Pool) (bool, error) {
	return pending(ctx, pool, nil, ownVersionTable)
}

func AppPending(ctx context.Context, pool *pgxpool.Pool, app fs.FS) (bool, error) {
	if app == nil {
		return false, nil
	}
	return pending(ctx, pool, app, goose.DefaultTablename)
}

func pending(ctx context.Context, pool *pgxpool.Pool, app fs.FS, table string) (bool, error) {
	m, err := open(pool, app)
	if errors.Is(err, goose.ErrNoMigrations) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer m.db.Close()
	var exists bool
	if err := pool.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, table).Scan(&exists); err != nil {
		return false, err
	}
	if !exists {
		return true, nil
	}
	if m.app != nil {
		return m.app.HasPending(ctx)
	}
	return m.own.HasPending(ctx)
}

var nonSlug = regexp.MustCompile(`[^a-z0-9]+`)

func Create(name string, out io.Writer) error {
	slug := strings.Trim(nonSlug.ReplaceAllString(strings.ToLower(name), "_"), "_")
	if slug == "" {
		return ErrNoName
	}
	if err := os.MkdirAll(Dir, 0o755); err != nil {
		return err
	}
	file := filepath.Join(Dir, time.Now().UTC().Format("20060102150405")+"_"+slug+".sql")
	body := "-- +goose Up\n\n\n-- +goose Down\n\n"
	if err := os.WriteFile(file, []byte(body), 0o644); err != nil {
		return err
	}
	fmt.Fprintln(out, "created", file)
	return nil
}
