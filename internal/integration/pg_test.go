package integration_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/oldani/tj/pg"
	"github.com/oldani/tj/tjtest"
)

type user struct {
	ID           uuid.UUID
	Name         string
	Email        string
	PasswordHash string
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

func TestPgQueries(t *testing.T) {
	t.Parallel()
	tt := tjtest.New(t)
	c := ctx(tt)

	empty, err := pg.Select[user](c, `SELECT * FROM users`)
	if err != nil || empty == nil || len(empty) != 0 {
		t.Fatalf("empty select = %v, %v", empty, err)
	}

	id := tt.CreateUser("ada@example.com", "pw-pw-pw-pw")
	tt.CreateUser("grace@example.com", "pw-pw-pw-pw")
	if id.Version() != 7 {
		t.Fatalf("id %v is not a UUIDv7", id)
	}

	u, err := pg.Get[user](c, `SELECT * FROM users WHERE id = $1`, id)
	if err != nil || u.Email != "ada@example.com" || u.CreatedAt.IsZero() {
		t.Fatalf("get = %+v, %v", u, err)
	}
	if _, err := pg.Get[user](c, `SELECT * FROM users WHERE email = 'nobody'`); !errors.Is(err, pg.ErrNoRows) {
		t.Fatalf("missing row: %v", err)
	}

	emails, err := pg.Select[string](c, `SELECT email FROM users WHERE email = ANY($1) ORDER BY email`,
		[]string{"ada@example.com", "grace@example.com", "x"})
	if err != nil || len(emails) != 2 || emails[1] != "grace@example.com" {
		t.Fatalf("select any = %v, %v", emails, err)
	}

	n, err := pg.Exec(c, `UPDATE users SET name = @name WHERE email = @email`,
		pg.NamedArgs{"name": "Ada", "email": "ada@example.com"})
	if err != nil || n != 1 {
		t.Fatalf("exec = %d, %v", n, err)
	}

	var seen []string
	for u, err := range pg.Rows[user](c, `SELECT * FROM users ORDER BY email`) {
		if err != nil {
			t.Fatal(err)
		}
		seen = append(seen, u.Email)
		break // early exit must close the rows
	}
	if len(seen) != 1 {
		t.Fatalf("rows = %v", seen)
	}
	if count, err := pg.Get[int](c, `SELECT count(*) FROM users`); err != nil || count != 2 {
		t.Fatalf("pool still usable after break: %d, %v", count, err)
	}
}

func TestPgTx(t *testing.T) {
	t.Parallel()
	tt := tjtest.New(t)
	c := ctx(tt)
	count := func() int { return tjtest.Get[int](tt, `SELECT count(*) FROM users`) }
	insert := func(c context.Context, email string) error {
		_, err := pg.Exec(c, `INSERT INTO users (email, password_hash) VALUES ($1, 'x')`, email)
		return err
	}

	errBoom := errors.New("boom")
	err := pg.Tx(c, func(c context.Context) error {
		if err := insert(c, "a@example.com"); err != nil {
			return err
		}
		return errBoom
	})
	if !errors.Is(err, errBoom) || count() != 0 {
		t.Fatalf("rollback on error: %v, count %d", err, count())
	}

	func() {
		defer func() { _ = recover() }()
		_ = pg.Tx(c, func(c context.Context) error {
			_ = insert(c, "b@example.com")
			panic("boom")
		})
	}()
	if count() != 0 {
		t.Fatalf("rollback on panic: count %d", count())
	}

	err = pg.Tx(c, func(c context.Context) error {
		if err := insert(c, "c@example.com"); err != nil {
			return err
		}
		// A failed nested transaction rolls back to its savepoint only.
		_ = pg.Tx(c, func(c context.Context) error {
			_ = insert(c, "d@example.com")
			return errBoom
		})
		return nil
	})
	if err != nil || count() != 1 {
		t.Fatalf("commit with nested rollback: %v, count %d", err, count())
	}
}
