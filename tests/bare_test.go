package tests

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/oldani/tj"
	"github.com/oldani/tj/api"
)

type bareSettings struct{ tj.Settings }

func bareApp(t *testing.T) *tj.App {
	t.Helper()
	t.Setenv("SECRET_KEY", "0123456789abcdef0123456789abcdef")
	t.Setenv("DATABASE_URL", "postgres://tj@127.0.0.1:1/tj")
	dir := t.TempDir()
	return tj.New(func(tj.Mode) bareSettings {
		s := bareSettings{tj.Defaults()}
		s.StoragePath = dir
		return s
	})
}

type bare struct {
	t    *testing.T
	h    http.Handler
	mu   sync.Mutex
	logs bytes.Buffer
}

func (b *bare) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.logs.Write(p)
}

func (b *bare) Logs() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.logs.String()
}

func serveBare(t *testing.T, routes func(ctx context.Context, r *api.Router)) *bare {
	t.Helper()
	inst, err := bareApp(t).Routes(routes).Boot(t.Context(), tj.ModeTest, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(inst.Close)
	b := &bare{t: t}
	inst.Logger = slog.New(slog.NewTextHandler(b, nil))
	if b.h, err = inst.Handler(); err != nil {
		t.Fatal(err)
	}
	return b
}

func serveHandler(t *testing.T, method, path string, h api.Handler) *bare {
	t.Helper()
	return serveBare(t, func(_ context.Context, r *api.Router) { r.Handle(method, path, h) })
}

func (b *bare) do(ctx context.Context, method, target, ctype string, body []byte, header ...string) *httptest.ResponseRecorder {
	b.t.Helper()
	req := httptest.NewRequestWithContext(ctx, method, target, bytes.NewReader(body))
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	w := httptest.NewRecorder()
	b.h.ServeHTTP(w, req)
	return w
}

func (b *bare) get(target string, header ...string) *httptest.ResponseRecorder {
	b.t.Helper()
	return b.do(b.t.Context(), http.MethodGet, target, "", nil, header...)
}

func respond(t *testing.T, ctx context.Context, res api.Response) (*httptest.ResponseRecorder, string) {
	t.Helper()
	b := serveHandler(t, http.MethodPost, "/orders", func(*gin.Context) api.Response { return res })
	w := b.do(ctx, http.MethodPost, "/orders", "", nil)
	return w, b.Logs()
}
