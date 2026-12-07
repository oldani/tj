package tj

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
)

// MigrationsDir is where `migrate create` writes new migrations.
const MigrationsDir = "db/migrations"

func (i *Instance) migrator() (*goose.Provider, *sql.DB, error) {
	if i.app.migrations == nil {
		return nil, nil, errors.New("no migrations registered; call app.Migrations(db.Migrations)")
	}
	db := stdlib.OpenDBFromPool(i.Pool)
	p, err := goose.NewProvider(goose.DialectPostgres, db, i.app.migrations)
	if err != nil {
		db.Close()
		return nil, nil, err
	}
	return p, db, nil
}

// MigrateUp applies all pending migrations.
func (i *Instance) MigrateUp(ctx context.Context, out io.Writer) error {
	p, db, err := i.migrator()
	if err != nil {
		return err
	}
	defer db.Close()
	results, err := p.Up(ctx)
	for _, r := range results {
		fmt.Fprintf(out, "applied %s (%s)\n", r.Source.Path, r.Duration.Round(time.Millisecond))
	}
	if err == nil && len(results) == 0 {
		fmt.Fprintln(out, "no pending migrations")
	}
	return err
}

// MigrateDown rolls back the latest migration.
func (i *Instance) MigrateDown(ctx context.Context, out io.Writer) error {
	p, db, err := i.migrator()
	if err != nil {
		return err
	}
	defer db.Close()
	r, err := p.Down(ctx)
	if errors.Is(err, goose.ErrNoNextVersion) {
		fmt.Fprintln(out, "nothing to roll back")
		return nil
	}
	if r != nil {
		fmt.Fprintf(out, "rolled back %s (%s)\n", r.Source.Path, r.Duration.Round(time.Millisecond))
	}
	return err
}

// MigrateStatus prints every migration and whether it is applied.
func (i *Instance) MigrateStatus(ctx context.Context, out io.Writer) error {
	p, db, err := i.migrator()
	if err != nil {
		return err
	}
	defer db.Close()
	status, err := p.Status(ctx)
	if err != nil {
		return err
	}
	w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "MIGRATION\tSTATE\tAPPLIED AT")
	for _, s := range status {
		at := ""
		if !s.AppliedAt.IsZero() {
			at = s.AppliedAt.Local().Format(time.DateTime)
		}
		fmt.Fprintf(w, "%s\t%s\t%s\n", s.Source.Path, s.State, at)
	}
	return w.Flush()
}

var migrationName = regexp.MustCompile(`[^a-z0-9]+`)

// createMigration writes an empty SQL migration to db/migrations.
func createMigration(name string, out io.Writer) error {
	slug := strings.Trim(migrationName.ReplaceAllString(strings.ToLower(name), "_"), "_")
	if slug == "" {
		return errors.New("usage: migrate create <name>")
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
