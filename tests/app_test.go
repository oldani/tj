package tests

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/urfave/cli/v3"

	"github.com/oldani/tj"
	"github.com/oldani/tj/pg"
	"github.com/oldani/tj/queue"
)

func TestNoFrontendIs404(t *testing.T) {
	b := serveBare(t, nil)
	w := b.get("/dashboard", "Accept", "text/html")
	if w.Code != http.StatusNotFound || w.Body.String() != `{"message":"Not Found"}` {
		t.Fatalf("got %d %s", w.Code, w.Body)
	}
}

func TestBootValidatesFinalSettings(t *testing.T) {
	app := bareApp(t)
	for name, configure := range map[string]func(*tj.Settings){
		"short key": func(s *tj.Settings) { s.SecretKey = "short" },
		"empty key": func(s *tj.Settings) { s.SecretKey = "" },
		"no db":     func(s *tj.Settings) { s.DatabaseURL = "" },
		"bad cors":  func(s *tj.Settings) { s.CORSOrigins = []string{"example.com"} },
	} {
		_, err := app.Boot(t.Context(), tj.ModeTest, tj.Configure(configure))
		if _, ok := errors.AsType[*tj.EnvError](err); !ok {
			t.Errorf("%s: err = %v, want *tj.EnvError", name, err)
		}
	}
	inst, err := app.Boot(t.Context(), tj.ModeTest)
	if err != nil {
		t.Fatalf("valid settings: %v", err)
	}
	inst.Close()
}

func TestCommandBuiltTwiceBootsOnce(t *testing.T) {
	runs, boots := 0, 0
	app := countingApp(t, &boots).Commands(&cli.Command{
		Name: "hello",
		Action: func(ctx context.Context, _ *cli.Command) error {
			runs++
			if tj.SettingsOf[bareSettings](ctx).SecretKey == "" {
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

type closingServices struct {
	ctx             context.Context
	closed          bool
	poolOpenOnClose bool
}

func (s *closingServices) Close() error {
	s.closed = true
	ctx, cancel := context.WithTimeout(s.ctx, time.Second)
	defer cancel()
	_, err := pg.Exec(ctx, `SELECT 1`)
	s.poolOpenOnClose = err == nil || !strings.Contains(err.Error(), "closed pool")
	return nil
}

func servicesApp(t *testing.T, builds *int) *tj.App {
	return bareApp(t).Services(func(ctx context.Context) (*closingServices, error) {
		*builds++
		if tj.SettingsOf[bareSettings](ctx).SecretKey == "" {
			t.Error("no settings on the services context")
		}
		return &closingServices{ctx: ctx}, nil
	})
}

func TestBootLoggerReachesServices(t *testing.T) {
	var log strings.Builder
	app := bareApp(t).Services(func(ctx context.Context) (*closingServices, error) {
		tj.Log(ctx).Info("building services")
		return &closingServices{ctx: ctx}, nil
	})
	inst, err := app.Boot(t.Context(), tj.ModeTest, logTo(&log))
	if err != nil {
		t.Fatal(err)
	}
	inst.Close()
	if !strings.Contains(log.String(), "msg=\"building services\"") {
		t.Fatalf("services logged elsewhere; got %q", log.String())
	}
}

func TestServicesBuiltOncePerBoot(t *testing.T) {
	builds := 0
	inst, err := servicesApp(t, &builds).Boot(t.Context(), tj.ModeTest)
	if err != nil {
		t.Fatal(err)
	}
	s := tj.ServicesOf[closingServices](inst.Ctx)
	if builds != 1 || s == nil || tj.ServicesOf[closingServices](inst.Ctx) != s {
		t.Fatalf("builds = %d, services = %p", builds, s)
	}
	if s.closed {
		t.Fatal("closed before Close")
	}
	inst.Close()
	if !s.closed || !s.poolOpenOnClose {
		t.Fatalf("closed = %v, pool open while closing = %v", s.closed, s.poolOpenOnClose)
	}
}

func TestServicesOnCommandsNotMigrations(t *testing.T) {
	builds, ran := 0, false
	app := servicesApp(t, &builds).Commands(&cli.Command{
		Name: "hello",
		Action: func(ctx context.Context, _ *cli.Command) error {
			ran = tj.ServicesOf[closingServices](ctx) != nil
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
	errNoKey := errors.New("no key")
	_, err := bareApp(t).Services(func(context.Context) (*closingServices, error) { return nil, errNoKey }).
		Boot(t.Context(), tj.ModeTest)
	if !errors.Is(err, errNoKey) {
		t.Errorf("constructor error: %v", err)
	}
	_, err = bareApp(t).Services(func(context.Context) (*closingServices, error) { return nil, nil }).
		Boot(t.Context(), tj.ModeTest)
	if err == nil || !strings.HasPrefix(err.Error(), "services: ") {
		t.Errorf("nil services: %v", err)
	}
}

func TestServicesOfPanics(t *testing.T) {
	inst, err := bareApp(t).Boot(t.Context(), tj.ModeTest)
	if err != nil {
		t.Fatal(err)
	}
	defer inst.Close()
	builds := 0
	typed, err := servicesApp(t, &builds).Boot(t.Context(), tj.ModeTest)
	if err != nil {
		t.Fatal(err)
	}
	defer typed.Close()
	mustPanic(t, "no services", func() { tj.ServicesOf[closingServices](inst.Ctx) })
	mustPanic(t, "wrong type", func() { tj.ServicesOf[bareSettings](typed.Ctx) })
}

func runApp(t *testing.T, app *tj.App, ctx context.Context, args ...string) (code int, stdout, stderr, logs string) {
	t.Helper()
	var out, errOut, log strings.Builder
	inst, err := app.Boot(t.Context(), tj.ModeTest, logTo(&log))
	if err != nil {
		t.Fatal(err)
	}
	defer inst.Close()
	code = inst.RunCommand(ctx, args, strings.NewReader(""), &out, &errOut)
	return code, out.String(), errOut.String(), log.String()
}

func logTo(w io.Writer) tj.BootOption {
	return tj.WithLogger(func(*slog.Logger, *tj.Settings) *slog.Logger {
		return slog.New(slog.NewTextHandler(w, &slog.HandlerOptions{ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
			if a.Key == slog.TimeKey || a.Key == slog.LevelKey {
				return slog.Attr{}
			}
			return a
		}}))
	})
}

func TestCommandExitCodes(t *testing.T) {
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	app := bareApp(t).Commands(
		&cli.Command{Name: "ok", Action: func(context.Context, *cli.Command) error { return nil }},
		&cli.Command{Name: "boom", Action: func(context.Context, *cli.Command) error { return errors.New("boom") }},
		&cli.Command{Name: "panic", Action: func(context.Context, *cli.Command) error { panic("kaboom") }},
		&cli.Command{Name: "check", Action: func(context.Context, *cli.Command) error { return cli.Exit("3 broken links", 3) }},
		&cli.Command{Name: "quiet", Action: func(context.Context, *cli.Command) error { return cli.Exit("", 4) }},
		&cli.Command{Name: "needs", Action: func(context.Context, *cli.Command) error { return tj.UsageError("an email is required") }},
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
		{args: []string{"boom"}, code: 1, log: "msg=\"command failed\" command=\"tests.test boom\" err=boom\n"},
		{args: []string{"panic"}, code: 1, log: "msg=\"command failed\" command=\"tests.test panic\" err=\"panic: kaboom\" stack="},
		{args: []string{"check"}, code: 3, stderr: "3 broken links\n"},
		{args: []string{"quiet"}, code: 4},
		{args: []string{"needs"}, code: 2, stderr: "Incorrect usage: an email is required\nRun 'tests.test needs --help' for usage.\n"},
		{args: []string{"wait"}, ctx: cancelled, code: 130},
		{args: []string{"boom"}, ctx: cancelled, code: 1, log: "msg=\"command failed\" command=\"tests.test boom\" err=boom\n"},
		{args: []string{"migrate", "down"}, code: 0, stderr: "nothing to roll back\n"},
		{args: []string{"flags", "--nope"}, code: 2, stderr: "Incorrect usage: flag provided but not defined: -nope\n"},
		{args: []string{"flags"}, code: 2, stderr: "Incorrect usage: Required flag \"days\" not set\n"},
		{args: []string{"migrate", "create"}, code: 2, stderr: "Incorrect usage: a migration name is required\nRun 'tests.test migrate create --help' for usage.\n"},
		{args: []string{"serve", "--addr", "8080"}, code: 2, stderr: "Incorrect usage: --addr \"8080\": want host:port, like 127.0.0.1:8080\nRun 'tests.test serve --help' for usage.\n"},
		{args: []string{"tpyo"}, code: 2, stderr: "Incorrect usage: unknown command \"tpyo\"\nRun 'tests.test --help' for usage.\n"},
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
	app := bareApp(t).Commands(&cli.Command{Name: "both", Action: func(_ context.Context, cmd *cli.Command) error {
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
		"tj CLI":        {{Name: "build"}},
		"tj CLI alias":  {{Name: "a:b", Aliases: []string{"dev"}}},
	} {
		mustPanic(t, name, func() { bareApp(t).Commands(cmds...) })
	}
	bareApp(t).Commands(&cli.Command{Name: "a:b"}).Commands(&cli.Command{Name: "a:c", Aliases: []string{"ac"}})
}

func TestJobNamesAreUnique(t *testing.T) {
	handler := func(context.Context, struct{}) error { return nil }
	welcome := queue.Define("welcome", handler)
	other := queue.Define("welcome", handler)
	failing := welcome.OnFail(func(context.Context, struct{}, error) error { return nil })
	report := queue.Define("report", func(context.Context, map[string]int) error { return nil })
	args := map[string]int{"a": 1, "b": 2, "c": 3, "d": 4, "e": 5}
	sameArgs := map[string]int{"e": 5, "d": 4, "c": 3, "b": 2, "a": 1}
	for name, register := range map[string]func(*tj.App){
		"same name":   func(a *tj.App) { a.Jobs(welcome, other) },
		"OnFail copy": func(a *tj.App) { a.Jobs(welcome, failing) },
		"scheduled twice": func(a *tj.App) {
			a.Schedule(welcome.Every(time.Hour, struct{}{}), welcome.Every(time.Hour, struct{}{}))
		},
		"same map args":    func(a *tj.App) { a.Schedule(report.Every(time.Hour, args), report.Every(time.Hour, sameArgs)) },
		"schedule clashes": func(a *tj.App) { a.Jobs(welcome).Schedule(other.Every(time.Hour, struct{}{})) },
		"scheduled clash":  func(a *tj.App) { a.Schedule(welcome.Every(time.Hour, struct{}{})).Jobs(other) },
	} {
		mustPanic(t, name, func() { register(bareApp(t)) })
	}
	bareApp(t).Jobs(welcome, welcome, *welcome).
		Schedule(welcome.Every(time.Hour, struct{}{}), welcome.Cron("@daily", struct{}{})).
		Schedule(report.Every(time.Hour, args), report.Every(time.Hour, map[string]int{"a": 2}))
}

func TestHelpListsCommands(t *testing.T) {
	app := bareApp(t).Commands(
		&cli.Command{Name: "users:set-password", Usage: "Set a user's password", ArgsUsage: "<email>"},
		&cli.Command{Name: "report", Usage: "Print a report"},
	)
	code, out, errOut, _ := runApp(t, app, t.Context(), "--help")
	if code != 0 || errOut != "" {
		t.Fatalf("exit %d, stderr %q", code, errOut)
	}
	for _, want := range []string{
		"commands (serve runs when none is given):\n  serve ",
		"\n  migrate ",
		"\n  queue ",
		"\n  report   Print a report\n",
		"\n\n  users:\n    users:set-password <email>  Set a user's password\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("help is missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "help") || strings.Contains(out, "GLOBAL OPTIONS") {
		t.Errorf("help lists urfave's own help:\n%s", out)
	}
}

func TestCommandsGroupedByPrefix(t *testing.T) {
	root := bareApp(t).Commands(&cli.Command{Name: "posts:prune"}, &cli.Command{Name: "plain"}, &cli.Command{Name: "x:y", Category: "mine"}).Command()
	for name, want := range map[string]string{"posts:prune": "posts", "plain": "", "x:y": "mine", "serve": ""} {
		if got := root.Command(name).Category; got != want {
			t.Errorf("%s: category %q, want %q", name, got, want)
		}
	}
}

func TestEnvParseReportsWithOtherErrors(t *testing.T) {
	t.Setenv("SECRET_KEY", "0123456789abcdef0123456789abcdef")
	t.Setenv("DATABASE_URL", "postgres://tj@127.0.0.1:1/tj")
	t.Setenv("WORKERS", "-1")
	t.Setenv("API_TIMEOUT", "soon")
	var timeout time.Duration
	app := tj.New(func(tj.Mode) bareSettings {
		timeout = tj.EnvParse("API_TIMEOUT", time.Second, time.ParseDuration)
		s := bareSettings{tj.Defaults()}
		s.StoragePath = t.TempDir()
		return s
	})
	_, err := app.Boot(t.Context(), tj.ModeTest)
	e, ok := errors.AsType[*tj.EnvError](err)
	if !ok || len(e.Invalid) != 2 || !strings.HasPrefix(e.Invalid[0], "API_TIMEOUT: ") || !strings.HasPrefix(e.Invalid[1], "WORKERS: ") {
		t.Fatalf("err = %v, want API_TIMEOUT and WORKERS invalid", err)
	}
	if timeout != time.Second {
		t.Errorf("timeout = %v, want the default", timeout)
	}
}
