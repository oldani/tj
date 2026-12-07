package tj

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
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

// Set by `tj build` with -ldflags "-X github.com/oldani/tj.version=...".
var version = "dev"

type App struct {
	name       string
	settings   func(Mode) core.Provider
	routes     []func(context.Context, *api.Router)
	commands   []*cli.Command
	migrations fs.FS
	frontend   fs.FS
}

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

func SettingsOf[S any](ctx context.Context) *S {
	s, ok := any(core.AppSettings(ctx)).(*S)
	if !ok {
		panic(fmt.Sprintf("tj: settings are %T, not *%T", core.AppSettings(ctx), *new(S)))
	}
	return s
}

// Routes registers fn to build the app's routes and middleware on the root
// router. ctx carries the booted settings, pool and storage.
func (a *App) Routes(fn func(ctx context.Context, r *api.Router)) *App {
	a.routes = append(a.routes, fn)
	return a
}

func (a *App) Commands(cmds ...*cli.Command) *App {
	a.commands = append(a.commands, cmds...)
	return a
}

func (a *App) Migrations(fsys fs.FS) *App {
	a.migrations = subIfExists(fsys, "migrations")
	return a
}

func (a *App) Frontend(fsys fs.FS) *App {
	a.frontend = subIfExists(fsys, "web/dist/client")
	return a
}

func (a *App) Name() string { return a.name }

func (a *App) Run() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// Restoring default signal handling makes a second Ctrl-C exit at once.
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

type Instance struct {
	app      *App
	Settings *Settings
	Pool     *pgxpool.Pool
	Disk     storage.Disk
	Logger   *slog.Logger

	Ctx  context.Context
	user core.Provider
}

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

	if len(s.SecretKey) < 32 {
		invalid = append(invalid, "SECRET_KEY: must be at least 32 characters")
	}
	if s.DatabaseURL == "" {
		invalid = append(invalid, "DATABASE_URL: must not be empty")
	}
	cop := http.NewCrossOriginProtection()
	for _, o := range s.CORSOrigins {
		if err := cop.AddTrustedOrigin(o); err != nil {
			invalid = append(invalid, "CORS_ORIGINS: "+err.Error())
		}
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

func (i *Instance) Attach(ctx context.Context) context.Context {
	ctx = core.WithSettings(ctx, i.user)
	ctx = core.WithPool(ctx, i.Pool)
	ctx = core.WithDisk(ctx, i.Disk)
	return core.WithLogger(ctx, i.Logger)
}

func (i *Instance) Close() { i.Pool.Close() }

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
