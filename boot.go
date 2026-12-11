package tj

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/lmittmann/tint"

	"github.com/oldani/tj/internal/core"
	"github.com/oldani/tj/internal/jobs"
	"github.com/oldani/tj/internal/listen"
	"github.com/oldani/tj/internal/migrate"
	"github.com/oldani/tj/pg"
	"github.com/oldani/tj/storage"
)

type Instance struct {
	app      *App
	settings *Settings
	pool     *pgxpool.Pool
	hub      *listen.Hub
	disk     storage.Disk
	services any
	user     core.Provider

	logger *slog.Logger
	Ctx    context.Context
}

type BootOption func(*bootOptions)

type bootOptions struct {
	configure []func(*Settings)
	logger    func(def *slog.Logger, s *Settings) *slog.Logger
}

func Configure(fn func(*Settings)) BootOption {
	return func(o *bootOptions) { o.configure = append(o.configure, fn) }
}

func WithLogger(fn func(def *slog.Logger, s *Settings) *slog.Logger) BootOption {
	return func(o *bootOptions) { o.logger = fn }
}

func (a *App) Boot(ctx context.Context, mode Mode, opts ...BootOption) (*Instance, error) {
	inst, err := a.BootDB(ctx, mode, opts...)
	if err != nil {
		return nil, err
	}
	if inst.disk, err = storage.Open(ctx, inst.settings); err != nil {
		inst.Close()
		return nil, err
	}
	inst.Ctx = inst.Attach(ctx)
	if a.services != nil {
		if inst.services, err = a.services(inst.Ctx); err != nil {
			inst.Close()
			return nil, fmt.Errorf("services: %w", err)
		}
		inst.Ctx = inst.Attach(ctx)
	}
	return inst, nil
}

func (a *App) BootDB(ctx context.Context, mode Mode, opts ...BootOption) (*Instance, error) {
	var o bootOptions
	for _, opt := range opts {
		opt(&o)
	}
	var app core.Provider
	missing, invalid := core.CollectEnv(func() { app = a.settings(mode) })
	if len(missing) > 0 {
		return nil, &EnvError{Missing: missing, Invalid: invalid}
	}
	s := app.TJ()
	s.Mode = mode
	for _, fn := range o.configure {
		if fn != nil {
			fn(s)
		}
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
	if o.logger != nil {
		logger = o.logger(logger, s)
	}
	pool, err := pg.Connect(ctx, s.DatabaseURL)
	if err != nil {
		return nil, err
	}
	inst := &Instance{
		app: a, settings: s, pool: pool, logger: logger, user: app,
		hub: listen.New(pool.Config().ConnConfig, logger),
	}
	inst.Ctx = inst.Attach(ctx)
	return inst, nil
}

func (i *Instance) Attach(ctx context.Context) context.Context {
	ctx = core.WithSettings(ctx, i.user)
	ctx = core.WithPool(ctx, i.pool)
	ctx = listen.With(ctx, i.hub)
	ctx = core.WithDisk(ctx, i.disk)
	ctx = core.WithServices(ctx, i.services)
	ctx = jobs.WithRegistry(ctx, i.app.jobs)
	return core.WithLogger(ctx, i.logger)
}

func (i *Instance) Close() {
	if c, ok := i.services.(io.Closer); ok {
		if err := c.Close(); err != nil {
			i.logger.Error("services: close", "err", err)
		}
	}
	i.hub.Close()
	i.pool.Close()
}

func (i *Instance) MigrateUp(ctx context.Context, out io.Writer) error {
	return migrate.Up(ctx, i.pool, i.app.migrations, out)
}

func (i *Instance) checkSchema(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(i.Attach(ctx), 5*time.Second)
	defer cancel()
	pending, err := migrate.OwnPending(ctx, i.pool)
	if err != nil {
		i.logger.Warn("could not check tj's migrations", "err", err)
	} else if pending {
		return fmt.Errorf("the database is missing tj's latest tables; run `%s migrate up`", i.app.name)
	}
	for _, check := range core.SchemaChecks() {
		problem, err := check(ctx)
		if err != nil {
			i.logger.Warn("could not check the database schema", "err", err)
			continue
		}
		if problem != "" {
			return fmt.Errorf("%s; run `%s migrate up` if a pending migration adds it", problem, i.app.name)
		}
	}
	if pending, err := migrate.AppPending(ctx, i.pool, i.app.migrations); err != nil {
		i.logger.Warn("could not check the app's migrations", "err", err)
	} else if pending {
		i.logger.Warn(fmt.Sprintf("the database has pending migrations; run `%s migrate up`", i.app.name))
	}
	return nil
}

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

func newLogger(mode Mode, level slog.Level) *slog.Logger {
	switch mode {
	case ModeDev:
		return textLogger(os.Stderr, level, true)
	case ModeTest:
		return slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: max(level, slog.LevelWarn)}))
	default:
		return slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: level}))
	}
}

func textLogger(w io.Writer, level slog.Level, color bool) *slog.Logger {
	return slog.New(tint.NewTextHandler(w, &tint.Options{Level: level, TimeFormat: time.TimeOnly, NoColor: !color}))
}
