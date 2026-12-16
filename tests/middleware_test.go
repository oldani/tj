package tests

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/oldani/tj/api"
	"github.com/oldani/tj/middleware"
)

func TestTrustedHosts(t *testing.T) {
	b := serveBare(t, func(_ context.Context, r *api.Router) {
		r.Use(middleware.TrustedHosts([]string{"example.com", ".example.org", "::1"}))
		r.GET("/ping", func(*gin.Context) api.Response { return api.NoContent() })
	})
	for host, allowed := range map[string]bool{
		"example.com":      true,
		"EXAMPLE.com:8080": true,
		"www.example.com":  false,
		"example.org":      true,
		"api.example.org":  true,
		"badexample.org":   false,
		"[::1]:8080":       true,
		"evil.com":         false,
		"example.com.evil": false,
	} {
		w := b.get("/ping", "Host", host)
		if allowed && w.Code != http.StatusNoContent {
			t.Errorf("%s: %d %s, want allowed", host, w.Code, w.Body)
		}
		if !allowed && (w.Code != http.StatusBadRequest || w.Body.String() != `{"message":"Invalid host header."}`) {
			t.Errorf("%s: %d %s, want rejected", host, w.Code, w.Body)
		}
	}

	open := serveBare(t, func(_ context.Context, r *api.Router) {
		r.Use(middleware.TrustedHosts(nil))
		r.GET("/ping", func(*gin.Context) api.Response { return api.NoContent() })
	})
	if w := open.get("/ping", "Host", "evil.com"); w.Code != http.StatusNoContent {
		t.Errorf("nil allowlist rejected a host: %d", w.Code)
	}
}

func TestWrappedMiddlewareStopsTheChain(t *testing.T) {
	ran := false
	b := serveBare(t, func(_ context.Context, r *api.Router) {
		r.Use(api.Wrap(func(c *gin.Context) api.Response {
			if c.Query("deny") != "" {
				return api.Abort(http.StatusForbidden)
			}
			return nil
		}))
		r.GET("/ping", func(*gin.Context) api.Response {
			ran = true
			return api.NoContent()
		})
	})
	if w := b.get("/ping?deny=1"); w.Code != http.StatusForbidden || w.Body.String() != `{"message":"Forbidden"}` || ran {
		t.Fatalf("denied: %d %s, handler ran: %v", w.Code, w.Body, ran)
	}
	if w := b.get("/ping"); w.Code != http.StatusNoContent || !ran {
		t.Fatalf("allowed: %d %s, handler ran: %v", w.Code, w.Body, ran)
	}
}

func TestRequestIDJoinsLogs(t *testing.T) {
	b := serveBare(t, func(_ context.Context, r *api.Router) {
		r.Use(middleware.RequestID, middleware.AccessLog)
		r.GET("/items/:id", func(*gin.Context) api.Response { return api.Error(errors.New("db down")) })
	})

	w := b.get("/items/7", "X-Request-ID", "abc-123\n<script>")
	if got := w.Header().Get("X-Request-ID"); got != "abc-123script" {
		t.Fatalf("X-Request-ID = %q, want the sanitized client ID", got)
	}
	logs := b.Logs()
	if n := strings.Count(logs, "request_id=abc-123script"); n != 2 {
		t.Fatalf("request_id on %d lines, want the error and the access line:\n%s", n, logs)
	}
	if !strings.Contains(logs, "route=/items/:id") || !strings.Contains(logs, "ip=") {
		t.Fatalf("access line lacks route or ip:\n%s", logs)
	}

	id := b.get("/items/8").Header().Get("X-Request-ID")
	if len(id) != 26 || strings.Count(b.Logs(), "request_id="+id) != 2 {
		t.Fatalf("generated id %q not on both lines:\n%s", id, b.Logs())
	}
	if long := b.get("/items/9", "X-Request-ID", strings.Repeat("a", 300)).Header().Get("X-Request-ID"); len(long) != 128 {
		t.Fatalf("long id kept %d bytes, want 128", len(long))
	}
}

func TestSecurityHeadersHSTS(t *testing.T) {
	for hsts, want := range map[bool]string{true: "max-age=63072000; includeSubDomains", false: ""} {
		b := serveBare(t, func(_ context.Context, r *api.Router) {
			r.Use(middleware.SecurityHeaders("", hsts))
			r.GET("/ping", func(*gin.Context) api.Response { return api.NoContent() })
		})
		if got := b.get("/ping").Header().Get("Strict-Transport-Security"); got != want {
			t.Errorf("hsts=%v: Strict-Transport-Security = %q, want %q", hsts, got, want)
		}
	}
}
