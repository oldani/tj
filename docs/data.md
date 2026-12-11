# Data, auth and storage

## Data — `tj/pg`

`Get[T]`, `Select[T]`, `Rows[T]` (`iter.Seq2`), `Exec`, `Tx`. The pool or the
current transaction travels on the context; structs match columns by name
(`CreatedAt` ↔ `created_at`), so models carry only `json` tags.

`Tx` inside a `Tx` is a savepoint. `TxWith(ctx, pg.TxOptions{IsoLevel:
pg.RepeatableRead}, fn)` sets the isolation level or `AccessMode: pg.ReadOnly`;
only the outermost transaction can carry options, so `TxWith` with options
inside a `Tx` returns an error without running `fn`. Under `RepeatableRead` and
`Serializable`, a concurrent write can fail the transaction; check
`pg.IsSerializationFailure(err)` (it also matches deadlocks) and retry the
whole `TxWith`.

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
`URL` signs a tj URL for local disk and presigns for S3.
