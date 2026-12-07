// Package tj is a small, opinionated framework for Go APIs: Gin, pgx and
// Postgres, with an optional Solid frontend served by the same binary.
//
//	func main() {
//		tj.New(settings.New).
//			Migrations(db.Migrations).
//			Routes(routes.API).
//			Commands(commands.All()...).
//			Frontend(dist).
//			Run()
//	}
package tj

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"os/signal"
	"path"
	"runtime/debug"
	"strings"
	"syscall"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/urfave/cli/v3"

	"github.com/oldani/tj/api"
	"github.com/oldani/tj/internal/core"
	"github.com/oldani/tj/pg"
	"github.com/oldani/tj/storage"
)

// version is the app's version, set at build time by `tj build`:
// -ldflags "-X github.com/oldani/tj.version=v1.2.3".
var version = "dev"

// App is a tj application: settings, routes, commands, migrations and frontend.
type App struct {
	name       string
	settings   func(Mode) core.Provider
	routes     []func(*api.Router)
	commands   []*cli.Command
	migrations fs.FS
	frontend   fs.FS
}

// New creates an app from its settings constructor:
//
//	func New(mode tj.Mode) Settings {
//		return Settings{Settings: tj.Defaults()}
//	}
func New[S any, P interface {
	*S
	core.Provider
}](newSettings func(Mode) S) *App {
	return &App{
		name: binaryName(),
		settings: func(m Mode) core.Provider {
			s := newSettings(m)
			return P(&s)
		},
	}
}

// SettingsOf returns the app's settings from a request or command context.
// Apps wrap it as settings.Get.
func SettingsOf[S any](ctx context.Context) *S {
	s, ok := any(core.AppSettings(ctx)).(*S)
	if !ok {
		panic(fmt.Sprintf("tj: settings are %T, not *%T", core.AppSettings(ctx), *new(S)))
	}
	return s
}

// Routes registers routes under /api.
func (a *App) Routes(fn func(r *api.Router)) *App {
	a.routes = append(a.routes, fn)
	return a
}

// Commands adds CLI commands. Their actions receive a context carrying the
// settings, database pool and storage, like a request.
func (a *App) Commands(cmds ...*cli.Command) *App {
	a.commands = append(a.commands, cmds...)
	return a
}

// Migrations sets the goose SQL migrations. A "migrations" directory inside
// fsys is used when present, so `//go:embed migrations/*.sql` works as is.
func (a *App) Migrations(fsys fs.FS) *App {
	a.migrations = subIfExists(fsys, "migrations")
	return a
}

// Frontend sets the built SPA. A "web/dist" directory inside fsys is used
// when present, so `//go:embed all:web/dist` works as is.
func (a *App) Frontend(fsys fs.FS) *App {
	a.frontend = subIfExists(fsys, "web/dist")
	return a
}

// Name is the binary name: the last segment of the module path.
func (a *App) Name() string { return a.name }

// Run parses the command line and runs the command (serve by default).
func (a *App) Run() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// After the first signal, restore default handling: a second Ctrl-C exits at once.
	go func() { <-ctx.Done(); stop() }()
	if err := a.Command().Run(ctx, os.Args); err != nil {
		var envErr *EnvError
		if errors.As(err, &envErr) {
			fmt.Fprintln(os.Stderr, envErr.Error())
		} else {
			fmt.Fprintln(os.Stderr, "error:", err)
		}
		os.Exit(1)
	}
}

// Instance is a booted app: resolved settings, an open pool, the storage
// disk and a logger, all carried by Ctx.
type Instance struct {
	app      *App
	Settings *Settings
	Pool     *pgxpool.Pool
	Disk     storage.Disk
	Logger   *slog.Logger
	// Ctx carries the settings, pool, disk and logger.
	Ctx  context.Context
	user core.Provider
}

// Boot resolves settings for mode, applies configure (may be nil) and opens
// the pool and storage. Missing or invalid environment variables are
// reported together as an *EnvError.
func (a *App) Boot(ctx context.Context, mode Mode, configure func(*Settings)) (*Instance, error) {
	var app core.Provider
	missing, invalid := core.CollectEnv(func() { app = a.settings(mode) })
	if len(missing) > 0 {
		return nil, &EnvError{Missing: missing, Invalid: invalid}
	}
	s := app.TJ()
	s.Mode = mode
	if configure != nil {
		configure(s)
	}
	// Validate the final settings, whatever set them.
	if len(s.SecretKey) < 32 {
		invalid = append(invalid, "SECRET_KEY: must be at least 32 characters")
	}
	if s.DatabaseURL == "" {
		invalid = append(invalid, "DATABASE_URL: must not be empty")
	}
	if len(invalid) > 0 {
		return nil, &EnvError{Invalid: invalid}
	}

	logger := newLogger(mode, s.LogLevel)
	pool, err := pg.Connect(ctx, s.DatabaseURL)
	if err != nil {
		return nil, err
	}
	disk, err := storage.Open(ctx, s)
	if err != nil {
		pool.Close()
		return nil, err
	}
	inst := &Instance{app: a, Settings: s, Pool: pool, Disk: disk, Logger: logger, user: app}
	inst.Ctx = inst.Attach(ctx)
	return inst, nil
}

// Attach adds the instance's settings, pool, disk and logger to ctx.
func (i *Instance) Attach(ctx context.Context) context.Context {
	ctx = core.WithSettings(ctx, i.user)
	ctx = core.WithPool(ctx, i.Pool)
	ctx = core.WithDisk(ctx, i.Disk)
	return core.WithLogger(ctx, i.Logger)
}

// Close releases the pool.
func (i *Instance) Close() { i.Pool.Close() }

// EnvError lists every missing or invalid environment variable.
type EnvError struct {
	Missing []string
	Invalid []string
}

func (e *EnvError) Error() string {
	var b strings.Builder
	b.WriteString("configuration error:\n")
	for _, m := range e.Missing {
		fmt.Fprintf(&b, "  %s is required but not set\n", m)
	}
	for _, m := range e.Invalid {
		fmt.Fprintf(&b, "  %s\n", m)
	}
	return strings.TrimRight(b.String(), "\n")
}

func binaryName() string {
	if bi, ok := debug.ReadBuildInfo(); ok && bi.Path != "" && !strings.HasSuffix(bi.Path, ".test") {
		return path.Base(bi.Path)
	}
	return path.Base(os.Args[0])
}

// tjVersion is the version of the tj module the app was built with.
func tjVersion() string {
	if bi, ok := debug.ReadBuildInfo(); ok {
		if bi.Main.Path == "github.com/oldani/tj" {
			return bi.Main.Version
		}
		for _, d := range bi.Deps {
			if d.Path == "github.com/oldani/tj" {
				if d.Replace != nil {
					return d.Version + " (replaced)"
				}
				return d.Version
			}
		}
	}
	return "unknown"
}

func subIfExists(fsys fs.FS, dir string) fs.FS {
	if fi, err := fs.Stat(fsys, dir); err == nil && fi.IsDir() {
		sub, err := fs.Sub(fsys, dir)
		if err == nil {
			return sub
		}
	}
	return fsys
}
