package tj

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"golang.org/x/crypto/acme/autocert"

	"github.com/oldani/tj/internal/core"
	"github.com/oldani/tj/internal/jobs"
	"github.com/oldani/tj/pg"
)

func (i *Instance) serve(ctx context.Context) error {
	s := i.settings
	if s.Mode == ModeServe && len(s.AllowedHosts) == 0 && !s.TLS() {
		return &EnvError{Invalid: []string{"ALLOWED_HOSTS: required in serve mode (comma-separated hosts, or * for any)"}}
	}
	if err := i.checkSchema(ctx); err != nil {
		return err
	}
	h, err := i.Handler()
	if err != nil {
		return err
	}
	defer i.Close()
	draining, drain := context.WithCancel(context.Background())
	defer drain()
	log := i.Logger

	newServer := func(addr string, h http.Handler) *http.Server {
		srv := &http.Server{
			Addr:              addr,
			Handler:           h,
			ReadHeaderTimeout: s.ReadHeaderTimeout,
			IdleTimeout:       s.IdleTimeout,
			ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
			BaseContext:       func(net.Listener) context.Context { return core.WithDraining(context.Background(), draining) },
		}
		srv.RegisterOnShutdown(drain)
		return srv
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
	s := i.settings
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

type certCache struct{ inst *Instance }

func (c certCache) ctx(ctx context.Context) context.Context { return c.inst.Attach(ctx) }

func (c certCache) Get(ctx context.Context, key string) ([]byte, error) {
	data, err := pg.Get[[]byte](c.ctx(ctx), `SELECT data FROM tj_tls_certs WHERE key = $1`, key)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, autocert.ErrCacheMiss
	}
	return data, err
}

func (c certCache) Put(ctx context.Context, key string, data []byte) error {
	_, err := pg.Exec(c.ctx(ctx), `INSERT INTO tj_tls_certs (key, data, updated_at) VALUES ($1, $2, now())
		ON CONFLICT (key) DO UPDATE SET data = excluded.data, updated_at = now()`, key, data)
	return err
}

func (c certCache) Delete(ctx context.Context, key string) error {
	_, err := pg.Exec(c.ctx(ctx), `DELETE FROM tj_tls_certs WHERE key = $1`, key)
	return err
}
