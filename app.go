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

	"github.com/urfave/cli/v3"

	"github.com/oldani/tj/api"
	"github.com/oldani/tj/internal/core"
	"github.com/oldani/tj/internal/jobs"
	"github.com/oldani/tj/queue"
)

var version = "dev"

type App struct {
	name       string
	settings   func(Mode) core.Provider
	services   func(context.Context) (any, error)
	routes     []func(context.Context, *api.Router)
	commands   []*cli.Command
	migrations fs.FS
	frontend   fs.FS
	jobs       *jobs.Registry
}

func New[S any, P interface {
	*S
	core.Provider
}](newSettings func(Mode) S) *App {
	return &App{
		name: binaryName(),
		jobs: jobs.NewRegistry(),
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

func (a *App) Services[T any](fn func(ctx context.Context) (*T, error)) *App {
	a.services = func(ctx context.Context) (any, error) {
		s, err := fn(ctx)
		if err != nil {
			return nil, err
		}
		if s == nil {
			return nil, errors.New("constructor returned nil")
		}
		return s, nil
	}
	return a
}

func ServicesOf[T any](ctx context.Context) *T {
	v := core.Services(ctx)
	if v == nil {
		panic("tj: no services on the context; register them with app.Services(services.New) (migrations do not build services)")
	}
	s, ok := v.(*T)
	if !ok {
		panic(fmt.Sprintf("tj: services are %T, not *%T", v, *new(T)))
	}
	return s
}

// Log returns the logger on ctx: tagged with the request in a handler and with
// the job inside a job. It falls back to slog.Default.
func Log(ctx context.Context) *slog.Logger { return core.Logger(ctx) }

func (a *App) Routes(fn func(ctx context.Context, r *api.Router)) *App {
	a.routes = append(a.routes, fn)
	return a
}

func (a *App) Commands(cmds ...*cli.Command) *App {
	a.checkNames(cmds)
	a.commands = append(a.commands, cmds...)
	return a
}

func (a *App) Jobs(defs ...queue.Definition) *App {
	for _, d := range defs {
		if err := a.jobs.Add(d); err != nil {
			panic("tj: " + err.Error())
		}
	}
	return a
}

func (a *App) Schedule(entries ...*queue.Periodic) *App {
	for _, e := range entries {
		if err := a.jobs.AddSchedule(e); err != nil {
			panic("tj: " + err.Error())
		}
	}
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
	go func() { <-ctx.Done(); stop() }()
	if code := exitCode(ctx, a.Command().Run(ctx, os.Args), os.Stderr); code != 0 {
		stop()
		os.Exit(code)
	}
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
