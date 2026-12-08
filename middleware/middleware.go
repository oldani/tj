// Package middleware holds tj's HTTP middleware. Apps wire it themselves in
// routes.Register; the scaffolded order is the recommended one.
package middleware

import (
	"errors"
	"fmt"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"runtime/debug"
	"slices"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/oldani/tj/api"
	"github.com/oldani/tj/internal/core"
)

// Recover turns a panic into a logged 500. Register it first so it covers
// every other middleware.
func Recover(c *gin.Context) {
	defer func() {
		p := recover()
		if p == nil {
			return
		}
		if err, ok := p.(error); ok && errors.Is(err, http.ErrAbortHandler) {
			panic(p)
		}
		api.Log(c).ErrorContext(c, "panic", "panic", fmt.Sprint(p), "stack", string(debug.Stack()))
		if !c.Writer.Written() {
			api.Abort(http.StatusInternalServerError, "Server error.").Render(c)
		}
		c.Abort()
	}()
	c.Next()
}

// AccessLog writes one line per request: method, path, status, duration and,
// once auth has run, the user ID.
func AccessLog(c *gin.Context) {
	start := time.Now()
	c.Next()

	status := c.Writer.Status()
	attrs := []slog.Attr{
		slog.String("method", c.Request.Method),
		slog.String("path", c.Request.URL.Path),
		slog.Int("status", status),
		slog.Duration("duration", time.Since(start)),
	}
	if id, ok := core.UserID(c.Request.Context()); ok {
		attrs = append(attrs, slog.String("user_id", id.String()))
	}
	level := slog.LevelInfo
	if status >= 500 {
		level = slog.LevelError
	}
	core.Logger(c).LogAttrs(c, level, "request", attrs...)
}

// TrustedHosts answers 400 unless the Host header is in allowed. A leading dot
// matches the domain and its subdomains. Nil allows any host; pass
// Settings.HostAllowlist(), which accounts for the mode and TLS domains.
func TrustedHosts(allowed []string) gin.HandlerFunc {
	return func(c *gin.Context) {
		if allowed == nil || hostAllowed(c.Request.Host, allowed) {
			c.Next()
			return
		}
		api.Abort(http.StatusBadRequest, "Invalid host header.").Render(c)
		c.Abort()
	}
}

func hostAllowed(host string, allowed []string) bool {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.ToLower(strings.Trim(host, "[]"))
	for _, a := range allowed {
		a = strings.ToLower(a)
		if host == a || (strings.HasPrefix(a, ".") && (host == a[1:] || strings.HasSuffix(host, a))) {
			return true
		}
	}
	return false
}

// SecurityHeaders sets nosniff, a strict referrer policy and frame denial, plus
// csp when non-empty and HSTS when hsts is true (serve it only over TLS).
func SecurityHeaders(csp string, hsts bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		h := c.Writer.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
		h.Set("X-Frame-Options", "DENY")
		if csp != "" {
			h.Set("Content-Security-Policy", csp)
		}
		if hsts {
			h.Set("Strict-Transport-Security", "max-age=63072000; includeSubDomains")
		}
		c.Next()
	}
}

// CORS allows credentialed requests from origins and answers their preflights.
// With no origins it does nothing. Register it before CSRF.
func CORS(origins []string) gin.HandlerFunc {
	return func(c *gin.Context) {
		origin := c.GetHeader("Origin")
		if len(origins) == 0 || origin == "" {
			c.Next()
			return
		}
		h := c.Writer.Header()
		h.Add("Vary", "Origin")
		if !slices.Contains(origins, origin) {
			c.Next()
			return
		}
		h.Set("Access-Control-Allow-Origin", origin)
		h.Set("Access-Control-Allow-Credentials", "true")
		if c.Request.Method == http.MethodOptions && c.GetHeader("Access-Control-Request-Method") != "" {
			h.Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE")
			if reqHeaders := c.GetHeader("Access-Control-Request-Headers"); reqHeaders != "" {
				h.Set("Access-Control-Allow-Headers", reqHeaders)
			}
			h.Set("Access-Control-Max-Age", "600")
			c.AbortWithStatus(http.StatusNoContent)
			return
		}
		c.Next()
	}
}

// CSRF rejects unsafe requests that are cross-origin (other than from trusted)
// or carry a body that is not JSON or multipart. It runs without a session
// cookie too, to block login CSRF. Bearer requests are exempt: browsers can't
// send that header cross-origin without a preflight.
//
// Register it on the root router so every route is covered by default, and
// list routes that take form posts from other sites, such as webhooks, in
// exempt. Each entry is a ServeMux pattern: "/hooks/" exempts the subtree,
// "POST /hooks/stripe" a single route.
//
// It panics on an invalid origin or pattern; Boot already validates
// CORS_ORIGINS.
func CSRF(trusted []string, exempt ...string) gin.HandlerFunc {
	cop := http.NewCrossOriginProtection()
	for _, o := range trusted {
		if err := cop.AddTrustedOrigin(o); err != nil {
			panic(fmt.Sprintf("middleware.CSRF: %v", err))
		}
	}
	bypass := http.NewServeMux()
	for _, p := range exempt {
		bypass.Handle(p, http.NotFoundHandler())
	}
	return func(c *gin.Context) {
		r := c.Request
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			c.Next()
			return
		}
		if len(exempt) > 0 {
			if _, pattern := bypass.Handler(r); pattern != "" {
				c.Next()
				return
			}
		}
		if strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
			c.Next()
			return
		}
		if r.ContentLength != 0 {
			ctype, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
			if ctype != "application/json" && ctype != "multipart/form-data" {
				api.Abort(http.StatusUnsupportedMediaType, "Content-Type must be application/json or multipart/form-data.").Render(c)
				c.Abort()
				return
			}
		}
		if err := cop.Check(r); err != nil {
			api.Abort(http.StatusForbidden, "Cross-origin request blocked.").Render(c)
			c.Abort()
			return
		}
		c.Next()
	}
}
