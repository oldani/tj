package tests

import (
	"context"
	"net/http"
	"testing"

	"github.com/gin-gonic/gin"

	. "github.com/oldani/tj/api"
	"github.com/oldani/tj/middleware"
)

func TestTrustedHosts(t *testing.T) {
	b := serveBare(t, func(_ context.Context, r *Router) {
		r.Use(middleware.TrustedHosts([]string{"example.com", ".example.org", "::1"}))
		r.GET("/ping", func(*gin.Context) Response { return NoContent() })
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

	open := serveBare(t, func(_ context.Context, r *Router) {
		r.Use(middleware.TrustedHosts(nil))
		r.GET("/ping", func(*gin.Context) Response { return NoContent() })
	})
	if w := open.get("/ping", "Host", "evil.com"); w.Code != http.StatusNoContent {
		t.Errorf("nil allowlist rejected a host: %d", w.Code)
	}
}

func TestWrappedMiddlewareStopsTheChain(t *testing.T) {
	ran := false
	b := serveBare(t, func(_ context.Context, r *Router) {
		r.Use(Wrap(func(c *gin.Context) Response {
			if c.Query("deny") != "" {
				return Abort(http.StatusForbidden)
			}
			return nil
		}))
		r.GET("/ping", func(*gin.Context) Response {
			ran = true
			return NoContent()
		})
	})
	if w := b.get("/ping?deny=1"); w.Code != http.StatusForbidden || w.Body.String() != `{"message":"Forbidden"}` || ran {
		t.Fatalf("denied: %d %s, handler ran: %v", w.Code, w.Body, ran)
	}
	if w := b.get("/ping"); w.Code != http.StatusNoContent || !ran {
		t.Fatalf("allowed: %d %s, handler ran: %v", w.Code, w.Body, ran)
	}
}
