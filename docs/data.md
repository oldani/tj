# Data, auth and storage

## Data — `tj/pg`

`Get[T]`, `Select[T]`, `Rows[T]` (`iter.Seq2`), `Exec`, `Tx`, `Notify`, `Listen[T]`. The pool or the
current transaction travels on the context; structs match columns by name
(`CreatedAt` ↔ `created_at`), so models carry only `json` tags.

`Tx` inside a `Tx` is a savepoint. `TxWith(ctx, pg.TxOptions{IsoLevel:
pg.RepeatableRead}, fn)` sets the isolation level or `AccessMode: pg.ReadOnly`;
only the outermost transaction can carry options, so `TxWith` with options
inside a `Tx` returns an error without running `fn`. Under `RepeatableRead` and
`Serializable`, a concurrent write can fail the transaction; check
`pg.IsSerializationFailure(err)` (it also matches deadlocks) and retry the
whole `TxWith`.

### Notifications

`Notify(ctx, channel, payload)` sends a Postgres `NOTIFY`, and
`Listen[T](ctx, channel)` receives them in this process and every other one on
the same database, so a change made by any server or worker reaches every
open stream.

```go
err := pg.Tx(c, func(c context.Context) error {
	if err := db.ShipOrder(c, id); err != nil {
		return err
	}
	return pg.Notify(c, "order:"+id.String(), "")
})

changed, err := pg.Listen[string](ctx, "order:"+id.String())
if err != nil {
	return err
}
defer changed.Close()
for range changed.C {
	// read the order again
}
return changed.Err()
```

- Inside a `Tx`, the notification goes out when the transaction commits and
  never if it rolls back. Postgres merges identical notifications sent in one
  transaction.
- A `string` (or a string type) is sent and received as raw text, so it
  matches triggers that send `NEW.id::text`; any other payload is JSON. Payloads
  are limited to 8000 bytes, so send IDs and read the rows again rather than
  sending the rows.
- `Listen` returns once Postgres is listening. Subscribe first, then read the
  current state, then wait on `C`: a change between the read and the wait still
  arrives.
- Channel names are 1–63 bytes and case-sensitive.
- `C` closes when the subscription ends; `Err()` then says why. It is `nil`
  after `Close` or when `ctx` is done, `pg.ErrMissed` when notifications may
  have been lost (the connection dropped, or `C` fell 64 notifications behind),
  `pg.ErrListenerClosed` on shutdown, and the decode error for a payload that
  isn't valid JSON for `T`. After `ErrMissed`, listen again and re-read the
  state.
- Every subscription in a process shares one connection, outside the pool,
  named `tj_listen` in `pg_stat_activity`. `LISTEN` doesn't work through
  PgBouncer in transaction-pooling mode, so point `DATABASE_URL` at Postgres or
  at a session-mode pool.

## Auth — `tj/auth`

bcrypt `Hash`/`Check`, `Attempt`, cookie sessions (`Login`/`Logout`; opaque,
DB-backed, sliding 720h), tokens (`IssueTokens`, `Refresh` with rotation and reuse
detection, `Revoke`; HS256 access JWTs, 15m), middleware `Authenticate`, plus
`Identify` and `UserID`. `SetPassword` changes a password and ends all of the
user's sessions and refresh tokens in one transaction; access JWTs already
issued stay valid until they expire. `PruneSessions` deletes expired cookie
sessions and refresh tokens whose whole family is expired or revoked; it keeps
rotated tokens while their family is live, so replaying one still revokes the
family. It also deletes sessions whose user is gone; those stop authenticating as
soon as the user row is deleted. The scaffold runs it hourly (`jobs.PruneSessions`).
Sessions and refresh tokens live in tj's `tj_sessions`. tj has no auth routes or
user type: the `users` table and the scaffold's `handlers/auth.go` and
`db/users.go` are yours. `tj/auth` reads and writes only `users.id`, `email` and
`password_hash`; in an app that imports `tj/auth`, `serve` and `queue work`
refuse to start until those columns exist.

## Storage — `tj/storage`

`Put`, `Get`, `Delete`, `Exists`, `URL`. Store uploads with [`Upload.Store`](http.md#uploads).
`URL` signs a tj URL for local disk and presigns for S3;
`URL(c, key, ttl, storage.DownloadAs("Invoice.pdf"))` makes it download as an
attachment with that name (signed, so it can't be changed).

`storage.TypeFor(key)` gives a key's Content-Type by extension. tj pins it for
common media (`.ogg`, `.opus`, `.m4a`, `.aac`, `.amr`, `.3gp`, `.mov`, …) so it
doesn't depend on the machine's mime files; when the key's extension is unknown,
`Download` and `DownloadAs` fall back to the name's. S3 stores new objects with
that type, and presigned URLs set it on the response, so older objects stored as
binary get it too. `storage.ExtensionFor(ctype)` goes the other way
(`"audio/ogg; codecs=opus"` → `"ogg"`, `""` if unknown) for naming files you
download rather than receive as uploads.

Files tj serves get a sandboxing CSP, but files the bucket serves directly don't.
So S3 objects and presigned URLs are attachments unless they are images (not
SVG), audio, video, fonts or PDFs. To show other types inline, serve them
through tj or from a separate origin that you treat as untrusted.

`File`/`Download` answer Range requests on both disks. On S3, tj asks the bucket
for just the requested range and, if S3 fails, returns the error before sending
anything; requests for several ranges, or with `If-Range`, get the whole file.
To let the bucket serve a large file itself, return
`Redirect(http.StatusFound, url)` with a presigned `URL`.
