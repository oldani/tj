package middleware

import (
	"crypto/rand"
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

func Recover(c *gin.Context) {
	defer func() {
		p := recover()
		if p == nil {
			return
		}
		if err, ok := p.(error); ok && errors.Is(err, http.ErrAbortHandler) {
			panic(p)
		}
		err, ok := p.(error)
		if ok {
			err = fmt.Errorf("panic: %w", err)
		} else {
			err = fmt.Errorf("panic: %v", p)
		}
		core.Logger(c).ErrorContext(c, "panic", "err", err, "method", c.Request.Method, "path", c.Request.URL.Path,
			"stack", string(debug.Stack()))
		if !c.Writer.Written() {
			api.Abort(http.StatusInternalServerError, "Server error.").Render(c)
		}
		c.Abort()
	}()
	c.Next()
}

func RequestID(c *gin.Context) {
	id := cleanRequestID(c.GetHeader("X-Request-ID"))
	if id == "" {
		id = rand.Text()
	}
	c.Header("X-Request-ID", id)
	c.Request = c.Request.WithContext(core.WithLogger(c.Request.Context(), core.Logger(c).With("request_id", id)))
	c.Next()
}

func cleanRequestID(id string) string {
	id = strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("-_.@", r) {
			return r
		}
		return -1
	}, id)
	return id[:min(len(id), 128)]
}

func AccessLog(c *gin.Context) {
	start := time.Now()
	finished := false
	defer func() { accessLog(c, start, finished) }()
	c.Next()
	finished = true
}

func accessLog(c *gin.Context, start time.Time, finished bool) {
	status := c.Writer.Status()
	if !finished {
		status = http.StatusInternalServerError
	}
	attrs := []slog.Attr{
		slog.String("method", c.Request.Method),
		slog.String("path", c.Request.URL.Path),
	}
	if route := c.FullPath(); route != "" {
		attrs = append(attrs, slog.String("route", route))
	}
	attrs = append(attrs,
		slog.Int("status", status),
		slog.Duration("duration", time.Since(start)),
		slog.String("ip", c.ClientIP()),
	)
	if id, ok := core.UserID(c.Request.Context()); ok {
		attrs = append(attrs, slog.String("user_id", id.String()))
	}
	level := slog.LevelInfo
	if status >= 500 {
		level = slog.LevelWarn
	}
	core.Logger(c).LogAttrs(c, level, "request", attrs...)
}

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
