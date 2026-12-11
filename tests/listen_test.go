package tests

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/oldani/tj/pg"
	"github.com/oldani/tj/tjtest"
)

type orderChanged struct {
	ID     int    `json:"id"`
	Status string `json:"status"`
}

type rawListener struct {
	tt   *tjtest.T
	conn *pgx.Conn
}

func listenRaw(tt *tjtest.T, channel string) rawListener {
	tt.Helper()
	conn, err := pgx.ConnectConfig(tt.Ctx, pg.Pool(tt.Ctx).Config().ConnConfig.Copy())
	if err != nil {
		tt.Fatal(err)
	}
	tt.Cleanup(func() { conn.Close(context.Background()) })
	if _, err := conn.Exec(tt.Ctx, "LISTEN "+pgx.Identifier{channel}.Sanitize()); err != nil {
		tt.Fatal(err)
	}
	return rawListener{tt, conn}
}

func (l rawListener) next() string {
	l.tt.Helper()
	ctx, cancel := context.WithTimeout(l.tt.Ctx, 5*time.Second)
	defer cancel()
	n, err := l.conn.WaitForNotification(ctx)
	if err != nil {
		l.tt.Fatalf("no notification: %v", err)
	}
	return n.Payload
}

func TestNotify(t *testing.T) {
	t.Parallel()
	tt := tjtest.New(t)
	c := ctx(tt)
	l := listenRaw(tt, "Orders")

	type status string
	for _, payload := range []any{orderChanged{ID: 7, Status: "paid"}, "plain text", status("shipped"), nil} {
		if err := pg.Notify(c, "Orders", payload); err != nil {
			t.Fatal(err)
		}
	}
	for _, want := range []string{`{"id":7,"status":"paid"}`, "plain text", "shipped", "null"} {
		if got := l.next(); got != want {
			t.Fatalf("payload = %q, want %q", got, want)
		}
	}

	if err := pg.Notify(c, "Orders", strings.Repeat("x", 8000)); err == nil {
		t.Fatal("a payload over Postgres's limit was accepted")
	}
	if err := pg.Notify(c, "Orders", func() {}); err == nil {
		t.Fatal("a payload that can't be encoded was accepted")
	}
}

func TestNotifyInTx(t *testing.T) {
	t.Parallel()
	tt := tjtest.New(t)
	c := ctx(tt)
	l := listenRaw(tt, "orders")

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
	if first, second := l.next(), l.next(); first != "outside" || second != "committed" {
		t.Fatalf("got %q then %q, want the rollback dropped and the commit delivered at commit", first, second)
	}
}
