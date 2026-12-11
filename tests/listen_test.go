package tests

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/oldani/tj"
	"github.com/oldani/tj/pg"
	"github.com/oldani/tj/tjtest"
)

type orderChanged struct {
	ID     int    `json:"id"`
	Status string `json:"status"`
}

func listen[T any](tt *tjtest.T, c context.Context, channel string) *pg.Subscription[T] {
	tt.Helper()
	s, err := pg.Listen[T](c, channel)
	if err != nil {
		tt.Fatalf("listen on %q: %v", channel, err)
	}
	tt.Cleanup(s.Close)
	return s
}

func notify(tt *tjtest.T, channel string, payload any) {
	tt.Helper()
	if err := pg.Notify(tt.Ctx, channel, payload); err != nil {
		tt.Fatalf("notify %q: %v", channel, err)
	}
}

func next[T any](tt *tjtest.T, s *pg.Subscription[T]) T {
	tt.Helper()
	select {
	case v, ok := <-s.C:
		if !ok {
			tt.Fatalf("the subscription ended: %v", s.Err())
		}
		return v
	case <-time.After(5 * time.Second):
		tt.Fatal("no notification within 5s")
	}
	panic("unreachable")
}

func ended[T any](tt *tjtest.T, s *pg.Subscription[T]) error {
	tt.Helper()
	timeout := time.After(5 * time.Second)
	for {
		select {
		case _, ok := <-s.C:
			if !ok {
				return s.Err()
			}
		case <-timeout:
			tt.Fatal("the subscription did not end within 5s")
		}
	}
}

func listenerPIDs(tt *tjtest.T) []int {
	tt.Helper()
	return tjtest.Get[[]int](tt, `SELECT coalesce(array_agg(pid), '{}') FROM pg_stat_activity
		WHERE application_name = 'tj_listen' AND datname = current_database()`)
}

func terminateListener(tt *tjtest.T) int {
	tt.Helper()
	pids := listenerPIDs(tt)
	if len(pids) != 1 {
		tt.Fatalf("found listener connections %v, want 1", pids)
	}
	tt.Exec(`SELECT pg_terminate_backend($1)`, pids[0])
	return pids[0]
}

func TestNotify(t *testing.T) {
	t.Parallel()
	tt := tjtest.New(t)
	raw := listen[string](tt, tt.Ctx, "Orders")

	type status string
	for _, payload := range []any{orderChanged{ID: 7, Status: "paid"}, "plain text", status("shipped"), nil} {
		notify(tt, "Orders", payload)
	}
	for _, want := range []string{`{"id":7,"status":"paid"}`, "plain text", "shipped", "null"} {
		if got := next(tt, raw); got != want {
			t.Fatalf("payload = %q, want %q", got, want)
		}
	}

	if err := pg.Notify(tt.Ctx, "Orders", strings.Repeat("x", 8000)); err == nil {
		t.Fatal("a payload over Postgres's limit was accepted")
	}
	if err := pg.Notify(tt.Ctx, "Orders", func() {}); err == nil {
		t.Fatal("a payload that can't be encoded was accepted")
	}
}

func TestNotifyInTx(t *testing.T) {
	t.Parallel()
	tt := tjtest.New(t)
	c := ctx(tt)
	s := listen[string](tt, c, "orders")

	errBoom := errors.New("boom")
	err := pg.Tx(c, func(tx context.Context) error {
		if err := pg.Notify(tx, "orders", "rolled back"); err != nil {
			return err
		}
		return errBoom
	})
	if !errors.Is(err, errBoom) {
		t.Fatal(err)
	}
	err = pg.Tx(c, func(tx context.Context) error {
		if err := pg.Notify(tx, "orders", "committed"); err != nil {
			return err
		}
		return pg.Notify(c, "orders", "outside")
	})
	if err != nil {
		t.Fatal(err)
	}
	if first, second := next(tt, s), next(tt, s); first != "outside" || second != "committed" {
		t.Fatalf("got %q then %q, want the rollback dropped and the commit delivered at commit", first, second)
	}
}

func TestListen(t *testing.T) {
	t.Parallel()
	tt := tjtest.New(t)

	if _, err := pg.Listen[string](tt.Ctx, ""); err == nil {
		t.Fatal("an empty channel name was accepted")
	}
	if _, err := pg.Listen[string](tt.Ctx, strings.Repeat("c", 64)); err == nil {
		t.Fatal("a channel name over 63 bytes was accepted")
	}

	a := listen[orderChanged](tt, tt.Ctx, "orders")
	notify(tt, "orders", orderChanged{ID: 1, Status: "paid"})
	if got := next(tt, a); got != (orderChanged{ID: 1, Status: "paid"}) {
		t.Fatalf("got %+v", got)
	}

	b := listen[orderChanged](tt, tt.Ctx, "orders")
	other := listen[string](tt, tt.Ctx, "invoices")
	notify(tt, "orders", orderChanged{ID: 2})
	notify(tt, "invoices", "inv-1")
	if next(tt, a).ID != 2 || next(tt, b).ID != 2 || next(tt, other) != "inv-1" {
		t.Fatal("a notification did not reach every subscriber of its channel")
	}

	a.Close()
	if err := ended(tt, a); err != nil {
		t.Fatalf("Err after Close = %v, want nil", err)
	}
	notify(tt, "orders", orderChanged{ID: 3})
	if next(tt, b).ID != 3 {
		t.Fatal("closing one subscriber stopped another")
	}

	b.Close()
	c := listen[orderChanged](tt, tt.Ctx, "orders")
	notify(tt, "orders", orderChanged{ID: 4})
	if next(tt, c).ID != 4 {
		t.Fatal("listening again after the last subscriber left")
	}

	cctx, cancel := context.WithCancel(tt.Ctx)
	d := listen[orderChanged](tt, cctx, "orders")
	cancel()
	if err := ended(tt, d); err != nil {
		t.Fatalf("Err after the context ended = %v, want nil", err)
	}
	if _, err := pg.Listen[string](cctx, "orders"); !errors.Is(err, context.Canceled) {
		t.Fatalf("listen on a done context = %v", err)
	}

	notify(tt, "orders", "not json")
	if err := ended(tt, c); err == nil || errors.Is(err, pg.ErrMissed) {
		t.Fatalf("Err after a bad payload = %v, want the decode error", err)
	}
	notify(tt, "invoices", "inv-2")
	if next(tt, other) != "inv-2" {
		t.Fatal("a bad payload on one channel ended another")
	}
}

func TestListenEndsWhenTheConnectionDrops(t *testing.T) {
	t.Parallel()
	tt := tjtest.New(t)
	a := listen[string](tt, tt.Ctx, "orders")
	b := listen[string](tt, tt.Ctx, "invoices")

	terminateListener(tt)
	for _, s := range []*pg.Subscription[string]{a, b} {
		if err := ended(tt, s); !errors.Is(err, pg.ErrMissed) {
			t.Fatalf("Err = %v, want ErrMissed", err)
		}
	}

	again := listen[string](tt, tt.Ctx, "orders")
	notify(tt, "orders", "after")
	if got := next(tt, again); got != "after" {
		t.Fatalf("got %q after reconnecting", got)
	}
}

func TestListenEndsASlowSubscriber(t *testing.T) {
	t.Parallel()
	tt := tjtest.New(t)
	slow := listen[int](tt, tt.Ctx, "ticks")
	fast := listen[int](tt, tt.Ctx, "ticks")

	for i := range 100 {
		notify(tt, "ticks", i)
		if got := next(tt, fast); got != i {
			t.Fatalf("fast subscriber got %d, want %d", got, i)
		}
	}
	if err := ended(tt, slow); !errors.Is(err, pg.ErrMissed) {
		t.Fatalf("slow subscriber Err = %v, want ErrMissed", err)
	}
}

func TestListenEndsWhenTheAppCloses(t *testing.T) {
	t.Parallel()
	tt := tjtest.New(t)
	inst, err := newApp().BootDB(tt.Ctx, tj.ModeTest, tj.Configure(func(s *tj.Settings) {
		s.DatabaseURL = pg.Pool(tt.Ctx).Config().ConnString()
	}))
	if err != nil {
		t.Fatal(err)
	}
	s, err := pg.Listen[string](inst.Ctx, "orders")
	if err != nil {
		t.Fatal(err)
	}
	inst.Close()
	if err := ended(tt, s); !errors.Is(err, pg.ErrListenerClosed) {
		t.Fatalf("Err = %v, want ErrListenerClosed", err)
	}
	if _, err := pg.Listen[string](inst.Ctx, "orders"); !errors.Is(err, pg.ErrListenerClosed) {
		t.Fatalf("listen after close = %v", err)
	}
}

func TestStreamFromListen(t *testing.T) {
	t.Parallel()
	tt := tjtest.New(t)
	s := tt.Client.Stream("/api/feed/orders")
	if e := s.Next(); e.Name != "ready" {
		t.Fatalf("first event %q, want ready", e.Name)
	}
	notify(tt, "orders", orderChanged{ID: 9, Status: "shipped"})
	e := s.Next().AssertJSONPath("status", "shipped")
	if e.ID != "9" || e.Name != "order" {
		t.Fatalf("event id %q name %q", e.ID, e.Name)
	}
	s.Close()
}

func TestStreamEndsQuietlyWhenNotificationsAreMissed(t *testing.T) {
	t.Parallel()
	tt := tjtest.New(t)
	s := tt.Client.Stream("/api/feed/orders")
	if e := s.Next(); e.Name != "ready" {
		t.Fatalf("first event %q, want ready", e.Name)
	}
	terminateListener(tt)
	s.AssertEnded()
	tt.AssertNothingReported()
}
