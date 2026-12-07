package tj

import (
	"context"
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

	"github.com/gin-gonic/autotls"
	"github.com/gin-gonic/gin"
	"golang.org/x/crypto/acme/autocert"

	"github.com/oldani/tj/api"
	"github.com/oldani/tj/auth"
	"github.com/oldani/tj/storage"
)

func init() { gin.SetMode(gin.ReleaseMode) }

// Handler builds the HTTP handler: middleware, /health, /api routes and the
// SPA. Every request context carries the instance's settings, pool and disk.
func (i *Instance) Handler() (http.Handler, error) {
	s := i.Settings
	e := gin.New()
	e.ContextWithFallback = true
	e.RemoveExtraSlash = true
	if err := e.SetTrustedProxies(s.TrustedProxies); err != nil {
		return nil, fmt.Errorf("TRUSTED_PROXIES: %w", err)
	}
	csrf, err := csrfCheck(s.CORSOrigins)
	if err != nil {
		return nil, err
	}
	e.Use(recoverer, accessLog, trustedHosts(i.allowedHosts()), securityHeaders(s), cors(s.CORSOrigins), csrf)

	e.GET("/health", i.health)
	e.HEAD("/health", i.health)
	e.GET(storage.SignedPath+"*key", signedFile)

	r := api.NewRouter(e.Group("/api"))
	for _, fn := range i.app.routes {
		fn(r)
	}

	spa, err := newSPA(i.app.frontend)
	if err != nil {
		return nil, err
	}
	e.NoRoute(spa.serve)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		e.ServeHTTP(w, r.WithContext(i.Attach(r.Context())))
	}), nil
}

// allowedHosts returns the Host patterns to accept, or nil to accept any.
func (i *Instance) allowedHosts() []string {
	s := i.Settings
	if s.Mode == ModeTest || slices.Contains(s.AllowedHosts, "*") {
		return nil
	}
	hosts := slices.Concat(s.AllowedHosts, s.TLSDomains)
	if s.Mode == ModeDev {
		hosts = append(hosts, "localhost", "127.0.0.1", "::1")
	}
	return hosts
}

func (i *Instance) health(c *gin.Context) {
	ctx, cancel := context.WithTimeout(c, time.Second)
	defer cancel()
	if err := i.Pool.Ping(ctx); err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"status": "unavailable"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

func signedFile(c *gin.Context) {
	key := strings.TrimPrefix(c.Param("key"), "/")
	if !storage.VerifyURL(c, key, c.Query("expires"), c.Query("signature")) {
		api.Abort(http.StatusForbidden, "Invalid or expired signature.").Render(c)
		return
	}
	api.File(key).Render(c)
}

// Middleware, in order: recover → access log → trusted hosts → security
// headers → CORS → CSRF.

func recoverer(c *gin.Context) {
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

// trustedHosts rejects requests whose Host is not allowed. A pattern starting
// with a dot matches the domain and its subdomains. nil allows any host.
func trustedHosts(allowed []string) gin.HandlerFunc {
	return func(c *gin.Context) {
		if allowed == nil || c.Request.URL.Path == "/health" || hostAllowed(c.Request.Host, allowed) {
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

func securityHeaders(s *Settings) gin.HandlerFunc {
	csp := s.CSP
	hsts := s.TLS()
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

// cors allows listed origins, with credentials. Off when the list is empty.
func cors(origins []string) gin.HandlerFunc {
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

// csrfCheck guards cookie-authenticated unsafe requests: the body must be
// JSON or multipart, and the request must come from the same origin (or a
// CORS origin). Bearer-token requests are not affected.
func csrfCheck(trusted []string) (gin.HandlerFunc, error) {
	cop := http.NewCrossOriginProtection()
	for _, o := range trusted {
		if err := cop.AddTrustedOrigin(o); err != nil {
			return nil, fmt.Errorf("CORS_ORIGINS: %w", err)
		}
	}
	return func(c *gin.Context) {
		r := c.Request
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			c.Next()
			return
		}
		if _, err := r.Cookie(auth.CookieName); err != nil || strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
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
	}, nil
}

// serve runs the HTTP server until ctx is canceled, then drains in-flight
// requests and closes the pool.
func (i *Instance) serve(ctx context.Context) error {
	s := i.Settings
	if s.Mode == ModeServe && len(s.AllowedHosts) == 0 && !s.TLS() {
		return &EnvError{Invalid: []string{"ALLOWED_HOSTS: required in serve mode (comma-separated hosts, or * for any)"}}
	}
	h, err := i.Handler()
	if err != nil {
		return err
	}
	defer i.Close()
	log := i.Logger

	if s.TLS() {
		m := &autocert.Manager{
			Prompt:     autocert.AcceptTOS,
			HostPolicy: autocert.HostWhitelist(s.TLSDomains...),
			Cache:      certCache{i},
		}
		log.Info("listening", "https", ":443", "http", ":80", "domains", s.TLSDomains, "version", version)
		return autotls.RunWithOptions(ctx, h, autotls.WithManager(m))
	}

	srv := &http.Server{
		Addr:              ":" + s.Port,
		Handler:           h,
		ReadHeaderTimeout: s.ReadHeaderTimeout,
		ReadTimeout:       s.ReadTimeout,
		WriteTimeout:      s.WriteTimeout,
		IdleTimeout:       s.IdleTimeout,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
	}
	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()
	log.Info("listening", "addr", "http://localhost:"+s.Port, "mode", string(s.Mode), "version", version)

	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	log.Info("shutting down", "timeout", s.ShutdownTimeout.String())
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.ShutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(sctx); err != nil && !errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return nil
}
