package pg

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"reflect"
	"sync"

	"github.com/oldani/tj/internal/listen"
)

const subscriptionBuffer = 64

var (
	ErrMissed         = listen.ErrMissed
	ErrListenerClosed = listen.ErrClosed
)

type Subscription[T any] struct {
	C <-chan T

	hub *listen.Hub
	sub *listen.Sub

	mu    sync.Mutex
	err   error
	ended bool
	stop  func() bool
}

func Listen[T any](ctx context.Context, channel string) (*Subscription[T], error) {
	if channel == "" || len(channel) > 63 {
		return nil, fmt.Errorf("pg: channel name %q must be 1 to 63 bytes", channel)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	c := make(chan T, subscriptionBuffer)
	s := &Subscription[T]{C: c, hub: listen.From(ctx)}
	decode := decoder[T]()
	deliver := func(payload string) error {
		v, err := decode(payload)
		if err != nil {
			return fmt.Errorf("pg: decode notification on %q: %w", channel, err)
		}
		select {
		case c <- v:
			return nil
		default:
			return ErrMissed
		}
	}
	end := func(err error) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.err, s.ended = err, true
		if s.stop != nil {
			s.stop()
		}
		close(c)
	}
	sub, err := s.hub.Subscribe(channel, deliver, end)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.sub = sub
	if !s.ended {
		s.stop = context.AfterFunc(ctx, s.Close)
	}
	s.mu.Unlock()
	return s, nil
}

func (s *Subscription[T]) Err() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.err
}

func (s *Subscription[T]) Close() {
	s.hub.Unsubscribe(s.sub)
}

func decoder[T any]() func(string) (T, error) {
	if reflect.TypeFor[T]().Kind() == reflect.String {
		return func(payload string) (T, error) {
			var v T
			reflect.ValueOf(&v).Elem().SetString(payload)
			return v, nil
		}
	}
	return func(payload string) (T, error) {
		var v T
		err := json.Unmarshal([]byte(payload), &v)
		return v, err
	}
}
