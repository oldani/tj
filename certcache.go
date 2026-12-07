package tj

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"golang.org/x/crypto/acme/autocert"

	"github.com/oldani/tj/pg"
)

// certCache keeps Let's Encrypt state in the tls_certs table, so every
// instance of the app shares certificates.
type certCache struct{ inst *Instance }

// ctx adds the pool to autocert's context.
func (c certCache) ctx(ctx context.Context) context.Context { return c.inst.Attach(ctx) }

func (c certCache) Get(ctx context.Context, key string) ([]byte, error) {
	data, err := pg.Get[[]byte](c.ctx(ctx), `SELECT data FROM tls_certs WHERE key = $1`, key)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, autocert.ErrCacheMiss
	}
	return data, err
}

func (c certCache) Put(ctx context.Context, key string, data []byte) error {
	_, err := pg.Exec(c.ctx(ctx), `INSERT INTO tls_certs (key, data, updated_at) VALUES ($1, $2, now())
		ON CONFLICT (key) DO UPDATE SET data = excluded.data, updated_at = now()`, key, data)
	return err
}

func (c certCache) Delete(ctx context.Context, key string) error {
	_, err := pg.Exec(c.ctx(ctx), `DELETE FROM tls_certs WHERE key = $1`, key)
	return err
}
