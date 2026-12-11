package api

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/oldani/tj/internal/core"
	"github.com/oldani/tj/pg"
)

var (
	errStreamEnded    = errors.New("api: the event stream has ended")
	errServerDraining = errors.New("api: the server is shutting down")
	heartbeat         = []byte(":\n\n")
)

type Event struct {
	ID    string
	Name  string
	Data  any
	Retry time.Duration
}

type EventStream struct {
	context.Context

	c         *gin.Context
	cancel    context.CancelCauseFunc
	stopDrain func() bool
	heartbeat time.Duration

	mu        sync.Mutex
	timer     *time.Timer
	lastWrite time.Time
	closed    bool
}

func Stream(fn func(s *EventStream) error) Response {
	at := location()
	return ResponseFunc(func(c *gin.Context) {
		s, err := openStream(c)
		defer s.close()
		if err != nil {
			return
		}
		err = fn(s)
		if err == nil || errors.Is(err, pg.ErrMissed) || errors.Is(err, pg.ErrListenerClosed) {
			return
		}
		_ = c.Error(err)
		if s.Err() == nil && reportable(err) {
			core.Logger(c).ErrorContext(c, "stream error", "err", err, "type", errorType(err), "location", at,
				"method", c.Request.Method, "path", c.Request.URL.Path)
		}
	})
}

func openStream(c *gin.Context) (*EventStream, error) {
	ctx, cancel := context.WithCancelCause(c.Request.Context())
	s := &EventStream{
		Context:   ctx,
		c:         c,
		cancel:    cancel,
		stopDrain: func() bool { return false },
		heartbeat: core.From(c).StreamHeartbeat,
	}
	if d := core.Draining(ctx); d != nil {
		s.stopDrain = context.AfterFunc(d, func() { cancel(errServerDraining) })
	}

	h := c.Writer.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("X-Accel-Buffering", "no")
	c.Status(http.StatusOK)

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.heartbeat > 0 {
		s.timer = time.AfterFunc(s.heartbeat, s.beat)
	}
	return s, s.writeLocked(nil)
}

func (s *EventStream) Send(e Event) error {
	data, err := e.encode()
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.writeLocked(data)
}

func (s *EventStream) beat() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	if idle := time.Since(s.lastWrite); idle < s.heartbeat {
		s.timer.Reset(s.heartbeat - idle)
		return
	}
	if s.writeLocked(heartbeat) == nil {
		s.timer.Reset(s.heartbeat)
	}
}

func (s *EventStream) writeLocked(data []byte) error {
	if s.closed {
		return errStreamEnded
	}
	if s.Err() != nil {
		return context.Cause(s)
	}
	_, err := s.c.Writer.Write(data)
	if err == nil {
		s.c.Writer.Flush()
		err = flushError(s.c.Writer)
	}
	if err != nil {
		s.cancel(err)
		return err
	}
	s.lastWrite = time.Now()
	return nil
}

func flushError(w http.ResponseWriter) error {
	for {
		if f, ok := w.(interface{ FlushError() error }); ok {
			return f.FlushError()
		}
		u, ok := w.(interface{ Unwrap() http.ResponseWriter })
		if !ok {
			return nil
		}
		w = u.Unwrap()
	}
}

func (s *EventStream) close() {
	s.mu.Lock()
	s.closed = true
	if s.timer != nil {
		s.timer.Stop()
	}
	s.mu.Unlock()
	s.stopDrain()
	s.cancel(errStreamEnded)
}

func (e Event) encode() ([]byte, error) {
	if strings.ContainsAny(e.ID, "\r\n\x00") {
		return nil, fmt.Errorf("api: event ID %q contains a line break or NUL", e.ID)
	}
	if strings.ContainsAny(e.Name, "\r\n") {
		return nil, fmt.Errorf("api: event name %q contains a line break", e.Name)
	}
	data, err := json.Marshal(e.Data, json.Deterministic(true))
	if err != nil {
		return nil, fmt.Errorf("api: encode event: %w", err)
	}
	if strings.ContainsAny(string(data), "\r\n") {
		v := jsontext.Value(data)
		if err := v.Compact(); err != nil {
			return nil, fmt.Errorf("api: encode event: %w", err)
		}
		data = v
	}
	var b []byte
	if e.ID != "" {
		b = append(append(append(b, "id: "...), e.ID...), '\n')
	}
	if e.Name != "" {
		b = append(append(append(b, "event: "...), e.Name...), '\n')
	}
	if e.Retry > 0 {
		b = append(strconv.AppendInt(append(b, "retry: "...), e.Retry.Milliseconds(), 10), '\n')
	}
	b = append(append(b, "data: "...), data...)
	return append(b, "\n\n"...), nil
}
