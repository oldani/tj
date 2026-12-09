package tj

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"golang.org/x/crypto/acme/autocert"

	"github.com/oldani/tj/api"
	"github.com/oldani/tj/internal/jobs"
	"github.com/oldani/tj/storage"
)

func init() { gin.SetMode(gin.ReleaseMode) }

func (i *Instance) Handler() (http.Handler, error) {
	s := i.Settings
	e := gin.New()
	e.ContextWithFallback = true
	e.RemoveExtraSlash = true
	e.MaxMultipartMemory = 8 << 20
	if err := e.SetTrustedProxies(s.TrustedProxies); err != nil {
		return nil, fmt.Errorf("TRUSTED_PROXIES: %w", err)
	}

	e.GET("/health", i.health)
	e.HEAD("/health", i.health)
	e.Use(api.Limit(api.Limits{}))

	r := api.NewRouter(&e.RouterGroup)
	for _, fn := range i.app.routes {
		fn(i.Ctx, r)
	}

	e.GET(storage.SignedPath+"*key", signedFile)
	if i.app.frontend != nil {
		spa, err := newSPA(i.app.frontend)
		if err != nil {
			return nil, err
		}
		e.NoRoute(spa.serve)
	} else {
		e.NoRoute(api.Wrap(func(*gin.Context) api.Response { return api.Abort(http.StatusNotFound) }))
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		e.ServeHTTP(w, r.WithContext(i.Attach(r.Context())))
	}), nil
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

func (i *Instance) serve(ctx context.Context) error {
	s := i.Settings
	if s.Mode == ModeServe && len(s.AllowedHosts) == 0 && !s.TLS() {
		return &EnvError{Invalid: []string{"ALLOWED_HOSTS: required in serve mode (comma-separated hosts, or * for any)"}}
	}
	if err := i.checkOwnTables(ctx); err != nil {
		return err
	}
	h, err := i.Handler()
	if err != nil {
		return err
	}
	defer i.Close()
	log := i.Logger

	newServer := func(addr string, h http.Handler) *http.Server {
		return &http.Server{
			Addr:              addr,
			Handler:           h,
			ReadHeaderTimeout: s.ReadHeaderTimeout,
			ReadTimeout:       s.ReadTimeout,
			WriteTimeout:      s.WriteTimeout,
			IdleTimeout:       s.IdleTimeout,
			ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
		}
	}
	var servers []*http.Server
	if s.TLS() {
		m := &autocert.Manager{
			Prompt:     autocert.AcceptTOS,
			HostPolicy: autocert.HostWhitelist(s.TLSDomains...),
			Cache:      certCache{i},
		}
		https := newServer(":443", h)
		https.TLSConfig = m.TLSConfig()

		servers = append(servers, https, newServer(":80", m.HTTPHandler(nil)))
		log.Info("listening", "https", ":443", "http", ":80", "domains", s.TLSDomains, "version", version)
	} else {
		servers = append(servers, newServer(":"+s.Port, h))
		log.Info("listening", "addr", "http://localhost:"+s.Port, "mode", string(s.Mode), "version", version)
	}
	stopWorkers := i.startWorkers(ctx)
	return errors.Join(runServers(ctx, servers, s.ShutdownTimeout, log), stopWorkers())
}

func (i *Instance) startWorkers(ctx context.Context) func() error {
	s := i.Settings
	if s.Workers == 0 {
		if i.app.jobs.Len() > 0 {
			i.Logger.Info("no workers in this process; set WORKERS or run `" + i.app.name + " queue work`")
		}
		return func() error { return nil }
	}
	ctx, cancel := context.WithCancel(i.Attach(ctx))
	done := make(chan error, 1)
	go func() {
		done <- jobs.Work(ctx, jobs.WorkOptions{Queues: s.Queues, Workers: s.Workers})
	}()
	i.Logger.Info("working", "workers", s.Workers, "queues", queuesLabel(s.Queues), "schedules", len(i.app.jobs.Schedule()))
	return func() error {
		cancel()
		return <-done
	}
}

func queuesLabel(queues []string) string {
	if len(queues) == 0 {
		return "all"
	}
	return strings.Join(queues, ",")
}

func runServers(ctx context.Context, servers []*http.Server, timeout time.Duration, log *slog.Logger) error {
	var lc net.ListenConfig
	listeners := make([]net.Listener, 0, len(servers))
	for _, srv := range servers {
		ln, err := lc.Listen(ctx, "tcp", srv.Addr)
		if err != nil {
			for _, l := range listeners {
				l.Close()
			}
			return err
		}
		listeners = append(listeners, ln)
	}
	errc := make(chan error, len(servers))
	for n, srv := range servers {
		go func() {
			var err error
			if srv.TLSConfig != nil {
				err = srv.ServeTLS(listeners[n], "", "")
			} else {
				err = srv.Serve(listeners[n])
			}
			if errors.Is(err, http.ErrServerClosed) {
				err = nil
			}
			errc <- err
		}()
	}

	var serveErr error
	select {
	case serveErr = <-errc:
	case <-ctx.Done():
	}
	log.Info("shutting down", "timeout", timeout.String())
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), timeout)
	defer cancel()
	errs := []error{serveErr}
	for _, srv := range servers {
		if err := srv.Shutdown(sctx); err != nil {
			errs = append(errs, err, srv.Close())
		}
	}
	return errors.Join(errs...)
}
