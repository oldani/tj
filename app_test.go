package tj

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/urfave/cli/v3"
)

type testSettings struct{ Settings }

// newTestApp has no frontend and a database that is never dialed (pgx
// connects lazily).
func newTestApp(t *testing.T) *App { return newCountingApp(t, new(int)) }

// newCountingApp counts settings constructions, i.e. boots.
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
