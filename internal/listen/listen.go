package listen

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const (
	ApplicationName = "tj_listen"
	commandTimeout  = 10 * time.Second
)

var (
	ErrMissed = errors.New("pg: notifications may have been missed")
	ErrClosed = errors.New("pg: the listener shut down")
)

type Sub struct {
	channel string
	deliver func(payload string) error
	end     func(err error)
}

type op struct {
	sub         *Sub
	unsubscribe bool
	done        chan struct{}
	err         error
}

type Hub struct {
	config *pgx.ConnConfig
	log    *slog.Logger
	done   chan struct{}

	mu        sync.Mutex
	ops       []*op
	closing   bool
	interrupt context.CancelFunc

	conn     *pgx.Conn
	channels map[string]map[*Sub]struct{}
}

func New(config *pgx.ConnConfig, log *slog.Logger) *Hub {
	config = config.Copy()
	config.RuntimeParams["application_name"] = ApplicationName
	h := &Hub{config: config, log: log, done: make(chan struct{}), channels: map[string]map[*Sub]struct{}{}}
	go h.run()
	return h
}

func (h *Hub) Subscribe(channel string, deliver func(payload string) error, end func(err error)) (*Sub, error) {
	s := &Sub{channel: channel, deliver: deliver, end: end}
	o := &op{sub: s, done: make(chan struct{})}
	if !h.enqueue(o) {
		return nil, ErrClosed
	}
	<-o.done
	if o.err != nil {
		return nil, o.err
	}
	return s, nil
}

func (h *Hub) Unsubscribe(s *Sub) {
	o := &op{sub: s, unsubscribe: true, done: make(chan struct{})}
	if !h.enqueue(o) {
		<-h.done
		return
	}
	<-o.done
}

func (h *Hub) Close() {
	h.mu.Lock()
	h.closing = true
	if h.interrupt != nil {
		h.interrupt()
	}
	h.mu.Unlock()
	<-h.done
}

func (h *Hub) enqueue(o *op) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closing {
		return false
	}
	h.ops = append(h.ops, o)
	if h.interrupt != nil {
		h.interrupt()
	}
	return true
}

func (h *Hub) run() {
	defer close(h.done)
	for {
		h.mu.Lock()
		ops, closing := h.ops, h.closing
		h.ops = nil
		ctx, cancel := context.WithCancel(context.Background())
		if len(ops) == 0 && !closing {
			h.interrupt = cancel
		}
		h.mu.Unlock()

		if len(ops) > 0 || closing {
			cancel()
			for _, o := range ops {
				o.err = h.apply(o)
				close(o.done)
			}
			if closing {
				h.drop(ErrClosed)
				return
			}
			continue
		}
		h.receive(ctx)
		h.mu.Lock()
		h.interrupt = nil
		h.mu.Unlock()
		cancel()
	}
}

func (h *Hub) receive(ctx context.Context) {
	if h.conn == nil {
		<-ctx.Done()
		return
	}
	n, err := h.conn.WaitForNotification(ctx)
	if n != nil {
		h.dispatch(n)
	}
	if err != nil && (ctx.Err() == nil || h.conn.IsClosed()) {
		h.log.Warn("pg: lost the listener connection; ending subscriptions", "err", err)
		h.drop(ErrMissed)
	}
}

func (h *Hub) apply(o *op) error {
	subs := h.channels[o.sub.channel]
	if o.unsubscribe {
		if _, ok := subs[o.sub]; ok {
			h.remove(o.sub, nil)
		}
		return nil
	}
	if h.conn == nil {
		ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
		conn, err := pgx.ConnectConfig(ctx, h.config)
		cancel()
		if err != nil {
			return err
		}
		h.conn = conn
	}
	if subs == nil {
		if err := h.exec("LISTEN", o.sub.channel); err != nil {
			return err
		}
		subs = map[*Sub]struct{}{}
		h.channels[o.sub.channel] = subs
	}
	subs[o.sub] = struct{}{}
	return nil
}

func (h *Hub) dispatch(n *pgconn.Notification) {
	for s := range h.channels[n.Channel] {
		if err := s.deliver(n.Payload); err != nil {
			h.remove(s, err)
			if h.conn == nil {
				return
			}
		}
	}
}

func (h *Hub) remove(s *Sub, err error) {
	subs := h.channels[s.channel]
	delete(subs, s)
	s.end(err)
	if len(subs) == 0 {
		delete(h.channels, s.channel)
		if h.conn != nil {
			_ = h.exec("UNLISTEN", s.channel)
		}
	}
}

func (h *Hub) exec(command, channel string) error {
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()
	_, err := h.conn.Exec(ctx, command+" "+pgx.Identifier{channel}.Sanitize())
	if err != nil && h.conn.IsClosed() {
		h.log.Warn("pg: lost the listener connection; ending subscriptions", "err", err)
		h.drop(ErrMissed)
	}
	return err
}

func (h *Hub) drop(err error) {
	if h.conn != nil {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		_ = h.conn.Close(ctx)
		cancel()
		h.conn = nil
	}
	channels := h.channels
	h.channels = map[string]map[*Sub]struct{}{}
	for _, subs := range channels {
		for s := range subs {
			s.end(err)
		}
	}
}

type hubKey struct{}

func With(ctx context.Context, h *Hub) context.Context {
	return context.WithValue(ctx, hubKey{}, h)
}

func From(ctx context.Context) *Hub {
	h, _ := ctx.Value(hubKey{}).(*Hub)
	if h == nil {
		panic("tj: no listener on the context; is this context derived from a tj request or command?")
	}
	return h
}
