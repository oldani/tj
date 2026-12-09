package tj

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

	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
)

const MigrationsDir = "db/migrations"

//go:embed migrations/*.sql
var ownMigrations embed.FS

const ownVersionTable = "tj_db_version"

type migrationSet struct {
	prefix string
	*goose.Provider
}

func (i *Instance) migrators() (own migrationSet, app *migrationSet, db *sql.DB, err error) {
	fsys, err := fs.Sub(ownMigrations, "migrations")
	if err != nil {
		return own, nil, nil, err
	}
	db = stdlib.OpenDBFromPool(i.Pool)
	own = migrationSet{prefix: "tj/"}
	own.Provider, err = goose.NewProvider(goose.DialectPostgres, db, fsys,
		goose.WithTableName(ownVersionTable), goose.WithDisableGlobalRegistry(true))
	if err == nil && i.app.migrations != nil {
		app = &migrationSet{}
		app.Provider, err = goose.NewProvider(goose.DialectPostgres, db, i.app.migrations)
	}
	if err != nil {
		db.Close()
		return own, nil, nil, err
	}
	return own, app, db, nil
}

func (i *Instance) MigrateUp(ctx context.Context, out io.Writer) error {
	own, app, db, err := i.migrators()
	if err != nil {
		return err
	}
	defer db.Close()
	sets := []migrationSet{own}
	if app != nil {
		sets = append(sets, *app)
	}
	applied := 0
	for _, s := range sets {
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

func (i *Instance) MigrateDown(ctx context.Context, out io.Writer) error {
	_, app, db, err := i.migrators()
	if err != nil {
		return err
	}
	defer db.Close()
	if app == nil {
		fmt.Fprintln(out, "nothing to roll back")
		return nil
	}
	r, err := app.Down(ctx)
	if errors.Is(err, goose.ErrNoNextVersion) {
		fmt.Fprintln(out, "nothing to roll back")
		return nil
	}
	if r != nil {
		fmt.Fprintf(out, "rolled back %s (%s)\n", r.Source.Path, r.Duration.Round(time.Millisecond))
	}
	return err
}

func (i *Instance) MigrateStatus(ctx context.Context, out io.Writer) error {
	own, app, db, err := i.migrators()
	if err != nil {
		return err
	}
	defer db.Close()
	sets := []migrationSet{own}
	if app != nil {
		sets = append(sets, *app)
	}
	w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "MIGRATION\tSTATE\tAPPLIED AT")
	for _, s := range sets {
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

func (i *Instance) checkOwnTables(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	pending, err := i.ownPending(ctx)
	if err != nil {
		i.Logger.Warn("could not check tj's migrations", "err", err)
		return nil
	}
	if pending {
		return fmt.Errorf("the database is missing tj's latest tables; run `%s migrate up`", i.app.name)
	}
	return nil
}

func (i *Instance) ownPending(ctx context.Context) (bool, error) {
	var exists bool
	if err := i.Pool.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, ownVersionTable).Scan(&exists); err != nil {
		return false, err
	}
	if !exists {
		return true, nil
	}
	own, _, db, err := i.migrators()
	if err != nil {
		return false, err
	}
	defer db.Close()
	return own.HasPending(ctx)
}

var migrationName = regexp.MustCompile(`[^a-z0-9]+`)

func createMigration(name string, out io.Writer) error {
	slug := strings.Trim(migrationName.ReplaceAllString(strings.ToLower(name), "_"), "_")
	if slug == "" {
		return UsageError("a migration name is required")
	}
	if err := os.MkdirAll(MigrationsDir, 0o755); err != nil {
		return err
	}
	file := filepath.Join(MigrationsDir, time.Now().UTC().Format("20060102150405")+"_"+slug+".sql")
	body := "-- +goose Up\n\n\n-- +goose Down\n\n"
	if err := os.WriteFile(file, []byte(body), 0o644); err != nil {
		return err
	}
	fmt.Fprintln(out, "created", file)
	return nil
}
