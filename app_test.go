package tj

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/urfave/cli/v3"

	"github.com/oldani/tj/internal/core"
	"github.com/oldani/tj/queue"
)

type testSettings struct{ Settings }

func newTestApp(t *testing.T) *App { return newCountingApp(t, new(int)) }

func newCountingApp(t *testing.T, boots *int) *App {
	t.Setenv("SECRET_KEY", "0123456789abcdef0123456789abcdef")
	t.Setenv("DATABASE_URL", "postgres://tj@127.0.0.1:1/tj")
	dir := t.TempDir()
	return New(func(Mode) testSettings {
		*boots++
		s := testSettings{Defaults()}
		s.StoragePath = dir
		return s
	})
}

func TestNoFrontendIs404(t *testing.T) {
	inst, err := newTestApp(t).Boot(t.Context(), ModeTest, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer inst.Close()
	h, err := inst.Handler()
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/dashboard", nil)
	req.Header.Set("Accept", "text/html")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusNotFound || w.Body.String() != `{"message":"Not Found"}` {
		t.Fatalf("got %d %s", w.Code, w.Body)
	}
}

func TestBootValidatesFinalSettings(t *testing.T) {
	app := newTestApp(t)
	for name, configure := range map[string]func(*Settings){
		"short key": func(s *Settings) { s.SecretKey = "short" },
		"empty key": func(s *Settings) { s.SecretKey = "" },
		"no db":     func(s *Settings) { s.DatabaseURL = "" },
		"bad cors":  func(s *Settings) { s.CORSOrigins = []string{"example.com"} },
	} {
		_, err := app.Boot(t.Context(), ModeTest, configure)
		var envErr *EnvError
		if !errors.As(err, &envErr) {
			t.Errorf("%s: err = %v, want *EnvError", name, err)
		}
	}
}

func TestCommandBuiltTwiceBootsOnce(t *testing.T) {
	runs, boots := 0, 0
	app := newCountingApp(t, &boots).Commands(&cli.Command{
		Name: "hello",
		Action: func(ctx context.Context, _ *cli.Command) error {
			runs++
			if SettingsOf[testSettings](ctx).SecretKey == "" {
				t.Error("no settings on the command context")
			}
			return nil
		},
	})
	_ = app.Command()
	if err := app.Command().Run(t.Context(), []string{"app", "hello"}); err != nil {
		t.Fatal(err)
	}
	if runs != 1 || boots != 1 {
		t.Fatalf("action ran %d times, app booted %d times", runs, boots)
	}
}

type testServices struct {
	builds          *int
	closed          bool
	poolOpenOnClose bool
	pool            *pgxpool.Pool
}

func (s *testServices) Close() error {
	s.closed = true
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_, err := s.pool.Acquire(ctx)
	s.poolOpenOnClose = err == nil || !strings.Contains(err.Error(), "closed pool")
	return nil
}

func newServicesApp(t *testing.T, builds *int) *App {
	return newTestApp(t).Services(func(ctx context.Context) (*testServices, error) {
		*builds++
		if SettingsOf[testSettings](ctx).SecretKey == "" {
			t.Error("no settings on the services context")
		}
		return &testServices{builds: builds, pool: core.Pool(ctx)}, nil
	})
}

func TestServicesBuiltOncePerBoot(t *testing.T) {
	builds := 0
	inst, err := newServicesApp(t, &builds).Boot(t.Context(), ModeTest, nil)
	if err != nil {
		t.Fatal(err)
	}
	s := ServicesOf[testServices](inst.Ctx)
	if builds != 1 || s != inst.Services {
		t.Fatalf("builds = %d, services on ctx = %p, instance = %p", builds, s, inst.Services)
	}
	inst.Close()
	if !s.closed || !s.poolOpenOnClose {
		t.Fatalf("closed = %v, pool open while closing = %v", s.closed, s.poolOpenOnClose)
	}
}

func TestServicesOnCommandsNotMigrations(t *testing.T) {
	builds, ran := 0, false
	app := newServicesApp(t, &builds).Commands(&cli.Command{
		Name: "hello",
		Action: func(ctx context.Context, _ *cli.Command) error {
			ran = ServicesOf[testServices](ctx) != nil
			return nil
		},
	})
	_ = app.Command().Run(t.Context(), []string{"app", "migrate", "status"})
	if builds != 0 {
		t.Fatalf("migrate status built services %d times", builds)
	}
	if err := app.Command().Run(t.Context(), []string{"app", "hello"}); err != nil {
		t.Fatal(err)
	}
	if !ran || builds != 1 {
		t.Fatalf("services on command = %v, builds = %d", ran, builds)
	}
}

func TestServicesConstructorErrors(t *testing.T) {
	for name, fn := range map[string]func(context.Context) (*testServices, error){
		"error": func(context.Context) (*testServices, error) { return nil, errors.New("no key") },
		"nil":   func(context.Context) (*testServices, error) { return nil, nil },
	} {
		_, err := newTestApp(t).Services(fn).Boot(t.Context(), ModeTest, nil)
		if err == nil || !strings.HasPrefix(err.Error(), "services: ") {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func TestServicesOfPanics(t *testing.T) {
	inst, err := newTestApp(t).Boot(t.Context(), ModeTest, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer inst.Close()
	builds := 0
	typed, err := newServicesApp(t, &builds).Boot(t.Context(), ModeTest, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer typed.Close()
	for name, ctx := range map[string]context.Context{"none": inst.Ctx, "wrong type": typed.Ctx} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("%s: ServicesOf did not panic", name)
				}
			}()
			ServicesOf[testSettings](ctx)
		}()
	}
}

func runApp(t *testing.T, app *App, ctx context.Context, args ...string) (code int, stdout, stderr, logs string) {
	t.Helper()
	inst, err := app.Boot(t.Context(), ModeTest, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer inst.Close()
	var out, errOut, log strings.Builder
	inst.Logger = slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
		if a.Key == slog.TimeKey || a.Key == slog.LevelKey {
			return slog.Attr{}
		}
		return a
	}}))
	code = inst.RunCommand(ctx, args, strings.NewReader(""), &out, &errOut)
	return code, out.String(), errOut.String(), log.String()
}

func TestCommandExitCodes(t *testing.T) {
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	app := newTestApp(t).Commands(
		&cli.Command{Name: "ok", Action: func(context.Context, *cli.Command) error { return nil }},
		&cli.Command{Name: "boom", Action: func(context.Context, *cli.Command) error { return errors.New("boom") }},
		&cli.Command{Name: "panic", Action: func(context.Context, *cli.Command) error { panic("kaboom") }},
		&cli.Command{Name: "check", Action: func(context.Context, *cli.Command) error { return cli.Exit("3 broken links", 3) }},
		&cli.Command{Name: "quiet", Action: func(context.Context, *cli.Command) error { return cli.Exit("", 4) }},
		&cli.Command{Name: "needs", Action: func(context.Context, *cli.Command) error { return UsageError("an email is required") }},
		&cli.Command{Name: "wait", Action: func(ctx context.Context, _ *cli.Command) error { return fmt.Errorf("query: %w", ctx.Err()) }},
		&cli.Command{Name: "flags", Flags: []cli.Flag{&cli.IntFlag{Name: "days", Required: true}}, Action: func(context.Context, *cli.Command) error { return nil }},
	)
	for _, tc := range []struct {
		args   []string
		ctx    context.Context
		code   int
		stderr string
		log    string
	}{
		{args: []string{"ok"}, code: 0},
		{args: []string{"boom"}, code: 1, log: "msg=\"command failed\" command=\"tj.test boom\" err=boom\n"},
		{args: []string{"panic"}, code: 1, log: "msg=\"command failed\" command=\"tj.test panic\" err=\"panic: kaboom\" stack="},
		{args: []string{"check"}, code: 3, stderr: "3 broken links\n"},
		{args: []string{"quiet"}, code: 4},
		{args: []string{"needs"}, code: 2, stderr: "Incorrect usage: an email is required\nRun 'tj.test needs --help' for usage.\n"},
		{args: []string{"wait"}, ctx: cancelled, code: 130},
		{args: []string{"boom"}, ctx: cancelled, code: 1, log: "msg=\"command failed\" command=\"tj.test boom\" err=boom\n"},
		{args: []string{"migrate", "status"}, code: 1, log: "msg=\"command failed\" command=\"tj.test migrate status\" err=\"no migrations registered"},
		{args: []string{"flags", "--nope"}, code: 2, stderr: "Incorrect usage: flag provided but not defined: -nope\n"},
		{args: []string{"flags"}, code: 2, stderr: "Incorrect usage: Required flag \"days\" not set\n"},
		{args: []string{"migrate", "create"}, code: 2, stderr: "Incorrect usage: a migration name is required\nRun 'tj.test migrate create --help' for usage.\n"},
		{args: []string{"tpyo"}, code: 2, stderr: "Incorrect usage: unknown command \"tpyo\"\nRun 'tj.test --help' for usage.\n"},
	} {
		ctx := tc.ctx
		if ctx == nil {
			ctx = t.Context()
		}
		code, _, stderr, log := runApp(t, app, ctx, tc.args...)
		if code != tc.code || !strings.HasPrefix(stderr, tc.stderr) || (tc.stderr == "" && stderr != "") ||
			!strings.HasPrefix(log, tc.log) || (tc.log == "" && log != "") {
			t.Errorf("%v: exit %d, want %d; stderr %q, want %q; log %q, want %q", tc.args, code, tc.code, stderr, tc.stderr, log, tc.log)
		}
	}
}

func TestCommandStreams(t *testing.T) {
	app := newTestApp(t).Commands(&cli.Command{Name: "both", Action: func(_ context.Context, cmd *cli.Command) error {
		fmt.Fprintln(cmd.Root().Writer, "result")
		fmt.Fprintln(cmd.Root().ErrWriter, "message")
		return nil
	}})
	if code, out, errOut, _ := runApp(t, app, t.Context(), "both"); code != 0 || out != "result\n" || errOut != "message\n" {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, out, errOut)
	}
}

func TestCommandNamesAreUnique(t *testing.T) {
	for name, cmds := range map[string][]*cli.Command{
		"builtin":       {{Name: "migrate"}},
		"help":          {{Name: "help"}},
		"twice":         {{Name: "a:b"}, {Name: "a:b"}},
		"alias":         {{Name: "a:b", Aliases: []string{"ab"}}, {Name: "ab"}},
		"builtin alias": {{Name: "a:b", Aliases: []string{"serve"}}},
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("%s: no panic", name)
				}
			}()
			newTestApp(t).Commands(cmds...)
		}()
	}
	newTestApp(t).Commands(&cli.Command{Name: "a:b"}).Commands(&cli.Command{Name: "a:c", Aliases: []string{"ac"}})
}

func TestJobNamesAreUnique(t *testing.T) {
	handler := func(context.Context, struct{}) error { return nil }
	welcome := queue.Define("welcome", handler)
	other := queue.Define("welcome", handler)
	failing := welcome.OnFail(func(context.Context, struct{}, error) error { return nil })
	for name, register := range map[string]func(*App){
		"same name":        func(a *App) { a.Jobs(welcome, other) },
		"OnFail copy":      func(a *App) { a.Jobs(welcome, failing) },
		"scheduled twice":  func(a *App) { a.Schedule(welcome.Every(time.Hour, struct{}{}), welcome.Every(time.Hour, struct{}{})) },
		"schedule clashes": func(a *App) { a.Jobs(welcome).Schedule(other.Every(time.Hour, struct{}{})) },
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("%s: no panic", name)
				}
			}()
			register(newTestApp(t))
		}()
	}
	newTestApp(t).Jobs(welcome, welcome).Schedule(welcome.Every(time.Hour, struct{}{}), welcome.Cron("@daily", struct{}{}))
}

func TestCommandsGroupedByPrefix(t *testing.T) {
	root := newTestApp(t).Commands(&cli.Command{Name: "posts:prune"}, &cli.Command{Name: "plain"}, &cli.Command{Name: "x:y", Category: "mine"}).Command()
	for name, want := range map[string]string{"posts:prune": "posts", "plain": "", "x:y": "mine", "serve": ""} {
		if got := root.Command(name).Category; got != want {
			t.Errorf("%s: category %q, want %q", name, got, want)
		}
	}
}
