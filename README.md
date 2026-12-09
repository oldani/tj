# tj

A personal, opinionated framework for Go APIs — Gin, pgx and Postgres — with an
optional Solid frontend served by the same binary.

## Quick start

```sh
go install github.com/oldani/tj/cmd/tj@latest

tj new github.com/you/shop          # or --api-only: no web/, token auth
cd shop
tj dev                              # Postgres (Docker) + Go (air) + Vite
tj migrate up                       # in another terminal
open http://localhost:5173
```

## CLI

| Command | What it does |
|---|---|
| `tj new <module> [--api-only]` | Scaffold `./<name>`, `git init`, `go mod tidy`, `npm install`, random `SECRET_KEY` in `.env` |
| `tj dev` | `docker compose up -d --wait db` → `go tool air` (runs the app's `dev` command) → Vite; prefixed output; Ctrl-C stops all |
| `tj build` | `npm run build` → `go build -trimpath -ldflags "-X …version=<git describe>" -o bin/<name>` |
| `tj lint` | golangci-lint + nocomments (no Go comments except `//go:` and `//nolint:`) + oxlint + `tsc --noEmit` |
| `tj fmt` | `golangci-lint fmt` (gofumpt) + oxfmt |
| `tj <anything else>` | `go run . <anything else>` — `tj migrate up`, `tj users:set-password <email>`, your commands |

`tj` loads `.env` for `dev` and forwarded commands. The app binary never reads `.env`.

## The app

```go
// main.go
//go:embed all:web/dist
var dist embed.FS

func main() {
	tj.New(settings.New).
		Services(services.New).
		Migrations(db.Migrations).
		Routes(routes.Register).
		Commands(commands.SetPassword()).
		Jobs(jobs.All...).
		Schedule(jobs.Schedule...).
		Frontend(dist).
		Run()
}
```

The binary (urfave/cli v3) has `serve` (default), `migrate up|down|status|create`,
`queue work|failed|retry|forget|clear|schedule`, `version` and the
app's [commands](#commands). Migrations run only with an
explicit `migrate up`.

tj owns the tables its packages query: `tj_jobs`, `tj_failed_jobs`,
`tj_job_schedules`, `tj_sessions` and `tj_tls_certs`. Their migrations ship inside tj, apply
before yours on `migrate up`, are recorded in `tj_db_version` and show as
`tj/…` in `migrate status`. They only go forward; `migrate down` rolls back
your migrations only. After upgrading tj, `serve` and `queue work` refuse to
start until `migrate up` has applied any new tj migrations. Don't edit these
tables or name your own with a `tj_` prefix.

### Settings

```go
type Settings struct {
	tj.Settings
	AppName string
}

func New(mode tj.Mode) Settings {
	return Settings{Settings: tj.Defaults(), AppName: tj.EnvOr("APP_NAME", "shop")}
}

func Get(c context.Context) *Settings { return tj.SettingsOf[Settings](c) }
```

`tj.Env("X")` is required, `tj.EnvOr("X", def)` optional; every missing variable is
reported at once at boot. From the environment: `SECRET_KEY` (≥ 32 chars; HKDF
subkeys for JWTs and signed URLs), `DATABASE_URL`, `PORT` (8080), `ALLOWED_HOSTS`
(required by `serve`; `.example.com` matches subdomains, `*` any), `TRUSTED_PROXIES`,
`CORS_ORIGINS`, `TLS_DOMAINS`, `STORAGE` (`local`/`s3`), `S3_*`, `WORKERS` (workers
`serve` runs; 0) and `QUEUES` (priority order; every queue). Everything else
(TTLs, limits, timeouts, CSP, log level) is a field set in code.

### Services

Shared dependencies (API clients, SDKs, in-process state) are built once at boot
and read from any request or command context. The environment feeds settings,
and settings feed services: the constructor never reads the environment.

```go
// settings: StripeKey: tj.EnvOr("STRIPE_KEY", "")  — empty fallback, fail when called

type Services struct {
	Billing  *billing.Client
	Geocoder geo.Geocoder // an interface only with two implementations or a fake
}

func New(ctx context.Context) (*Services, error) {
	s := settings.Get(ctx) // the pool, disk and logger are on ctx too
	hc := &http.Client{Timeout: 10 * time.Second}
	return &Services{
		Billing:  billing.NewClient(hc, s.StripeKey),
		Geocoder: geo.NewMapbox(hc, s.MapboxToken),
	}, nil
}

func From(c context.Context) *Services { return tj.ServicesOf[Services](c) }

// in a handler: services.From(c).Billing.Charge(c, 2000)
```

- Keep `New` cheap (no network calls): it runs for every command and test.
- If `*Services` has `Close() error`, it runs on shutdown, after requests drain
  and before the pool closes.
- Imports go one way: handlers/commands → domain packages → `services` →
  `billing`, `geo`, …. Integration packages never import `services`; if they
  need each other, pass one into the other's constructor in `New`.
- One instance is shared by every goroutine: fields must be safe for concurrent
  use, and per-request values (user, locale) stay on the context.
- Stateless domain logic is plain functions taking `ctx`, not a field.
- Tests: each `tjtest.New(t)` builds its own services, so a parallel test can
  swap a field before its first request:
  `services.From(tt.Ctx).Geocoder = fakeGeocoder{}`, or point a client at an
  `httptest.Server`.

### HTTP

Middleware is yours: `routes.Register(ctx, r)` wires `tj/middleware` on the root
router — recover → access log → trusted hosts → security headers → CORS → CSRF;
add your own with `r.Use` or on a group. CSRF covers every route; exempt routes
that take cross-site form posts (webhooks) by pattern, e.g.
`middleware.CSRF(s.CORSOrigins, "/hooks/")`. Every unsafe request without a
bearer token, login and registration included, must send JSON or multipart from
the same origin (or a CORS origin).

Bodies are capped at `MaxBodySize` (1 MiB), or `MaxUploadSize` (32 MiB) and
`MaxUploadFiles` (20) for multipart. Change them for a group with
`api.Limit(api.Limits{Upload: 512 << 20})`; read bodies only in route or group
middleware, since root middleware runs under the defaults.

The API lives under `/api`; everything else is the SPA. `TLS_DOMAINS` turns on
Let's Encrypt (HTTPS on :443, redirects on :80).

### Handlers — `tj/api` (dot-imported)

```go
type CreatePost struct {
	Title string `json:"title" binding:"required,max=120"`
}

func Create(c *gin.Context) Response {
	var in CreatePost
	if res := Bind(c, &in); res != nil {
		return res // 400/413/422 with Laravel-style messages keyed by JSON path
	}
	post, err := db.CreatePost(c, auth.UserID(c), in.Title)
	if err != nil {
		return Error(err) // ErrNoRows → 404, unique violation → 409, else logged 500
	}
	return Created(post)
}
```

Responses: `OK`, `Created`, `NoContent`, `Fail(Errors)`, `Abort(status, msg...)`,
`Error(err)`, `File(key)`, `Download(key, name)`, or `nil` when the handler wrote
the response itself. Bodies are encoded with `encoding/json/v2` (nil slices → `[]`).
`ParamUUID(c, "id")` parses a route parameter and answers 404 when it isn't a
UUID. `tj.Log(c)` is the app's logger (tagged with the job inside a job); on a
context tj didn't build it falls back to `slog.Default()`.

#### Errors

Handlers turn errors into responses with `Error(err)`; code below them returns a
plain `error`. The status comes from the first error in the chain with a
`StatusCode() int` method, so wrapping context with `fmt.Errorf("…: %w", err)`
keeps it. Without one, `pgx.ErrNoRows`/`storage.ErrNotFound` are 404, unique
violations 409, oversized bodies 413, and anything else 500.

```go
type DeclinedError struct{ Reason string }

func (e *DeclinedError) Error() string   { return "The card was declined: " + e.Reason }
func (e *DeclinedError) StatusCode() int { return http.StatusPaymentRequired }

return api.Errorf(http.StatusConflict, "Ticket #%d is already resolved.", id)  // message shown as is
return &api.HTTPError{Status: 503, Err: err}                                   // library error, own status
return &api.HTTPError{Status: 429, Message: "Try again shortly.",
	Header: http.Header{"Retry-After": {"60"}}}
return api.Errors{"email": {"That email is already invited."}}               // 422 {message, errors}
```

- The body shows only the message of the error that chose the status, never
  the context wrapped around it. 5xx bodies say "Server error." unless an
  `HTTPError` has a `Message`. `StatusOf(err)` and `PublicMessage(err)` give
  the status and message `Error` will use.
- A 5xx is a failure and is logged at ERROR with `err`, `type` (beneath
  `fmt.Errorf` context), `location` (the file:line that called `Error`),
  `method` and `path`. A status you chose (`Abort`, `Errorf` without `%w`, an
  `HTTPError` without `Err`) isn't logged, even a 503; give it a cause and it is.
  4xx are never logged.
- An error from a request the client canceled answers 499 and isn't logged.
- Panics are recovered (`middleware.Recover`) and logged as failures with their
  stack. The access log line is INFO, or WARN for 5xx, so each failure has one
  ERROR line.

#### Input

`Bind` requires `application/json` (or a form media type) and answers 415
otherwise. Form and multipart bodies bind by the same `json` names as JSON
(`author[name]`, `items[0][qty]`, `tags[]`), read only the body (never the
query string), and convert text to the field's type (`on` → `true`). Every
field with the wrong type is reported at once ("The id field must be a valid
UUID."); JSON values otherwise decode exactly as `encoding/json/v2` decodes
them.

Before validation, `Bind` trims every string except fields whose name contains
`password`, and turns a blank `*string` into `nil`, so `required` rejects
`"   "`. Tag a string field (or a slice or map of strings) with
`transform:"lower"` or `transform:"upper"` to change its case, or
`transform:"raw"` to keep its whitespace.

Rules are `binding:"…"` tags (go-playground) with Laravel-style messages keyed
by JSON path. `label:"email address"` renames a field in its messages and in
messages of fields that compare with it (`eqfield`, `required_with`, …). Add
rules with `api.RegisterRule` and wording with `api.RegisterMessage`.

For checks tags can't express (conditional rules, limits that depend on the
user, lookups), give the input a `Validate` method. `Bind` and `BindQuery` call
it only after the tag rules pass, so it never sees malformed input. Errors it
adds, or an `Errors` it returns, give a 422 (400 from `BindQuery`); any other
returned error goes through `Error`:

```go
func (in *CreateOrder) Validate(c *gin.Context, errs Errors) error {
	stock, err := db.ProductStock(c, in.ProductID)
	if err != nil {
		return err // ErrNoRows → 404, else logged 500
	}
	if in.Quantity > stock {
		errs.Add("quantity", fmt.Sprintf("Only %d are left in stock.", stock))
	}
	return nil
}
```

For PATCH bodies that send only what changed, declare fields as
`Optional[T]`. A field the request leaves out has `Set == false` and skips all
of its rules, `required` included; a field it sends is `Set` and checked as
usual, so `required` means "not empty, if sent". `null` on a field whose `T`
can't hold it (`Optional[int]`) fails as required; use `Optional[*T]` when
`null` should clear the value:

```go
type EditProfile struct {
	Name Optional[string]  `json:"name" binding:"required,max=255"`
	Bio  Optional[*string] `json:"bio"  binding:"omitempty,max=1000"`
}

if name, ok := in.Name.Get(); ok {
	// the request sent a name
}
```

With `omitzero`, unset fields are left out when encoding; `Some(v)` builds a
set value.

`BindQuery(c, &in)` reads only the query string, with the same names, types
and trimming. It is lenient for list and search pages: a parameter that
doesn't convert or fails its rules is dropped and the field keeps the value
it had before (`f := Filters{Page: 1}`); rules, including cross-field ones,
see the final values. Only a field tagged `required` fails, with a 400 in the
usual `{message, errors}` shape:

```go
type Filters struct {
	Q      string `json:"q"`
	Page   int    `json:"page"   binding:"min=1"`
	Status string `json:"status" binding:"omitempty,oneof=active archived"`
}

f := Filters{Page: 1}
if res := BindQuery(c, &f); res != nil {
	return res
}
```

#### Uploads

Declare files on the input struct and bind a multipart body with `Bind`:

```go
type UpdateProfile struct {
	Avatar *Upload   `json:"avatar" binding:"required,image,maxsize=2MB"`
	Resume *Upload   `json:"resume" binding:"omitempty,mimes=pdf"`
	Photos []*Upload `json:"photos" binding:"max=5,dive,image,maxsize=5MB"`
}

key, err := in.Avatar.Store(c, "avatars") // "avatars/<uuidv7>.png"
```

- A `*Upload` is `nil` when no file was sent; `[]*Upload` takes `photos` or
  `photos[]`. A JSON body can't fill one ("must be a file").
- `ContentType()` and `Extension()` come from the file's bytes
  (`http.DetectContentType`), never from its name; unknown types are
  `application/octet-stream` and `""`. `Name` is the client's base name — never
  use it in a key. `Open()` reads the file.
- Rules: `image` (JPEG, PNG, GIF, WebP, BMP; never SVG), `mimes=pdf png video/*`
  (sniffed extension or type), `maxsize=2MB` / `minsize=10KB` (B, KB, MB, GB).
- `Store(c, dir)` writes under a random UUIDv7 name with the sniffed
  extension, so `File`/`Download` serve the right Content-Type; `StoreAs(c, key)`
  picks the key. Both refuse files over `MaxUploadSize` (413).

### Data — `tj/pg`

`Get[T]`, `Select[T]`, `Rows[T]` (`iter.Seq2`), `Exec`, `Tx`. The pool or the
current transaction travels on the context; structs match columns by name
(`CreatedAt` ↔ `created_at`), so models carry only `json` tags.

### Auth — `tj/auth`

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

### Storage — `tj/storage`

`Put`, `Get`, `Delete`, `Exists`, `URL`. Store uploads with `Upload.Store`.
`URL` signs a tj URL for local disk and presigns for S3.

### Jobs — `tj/queue`

Background jobs live in tj's `tj_jobs` table in your database and run on workers
that claim them with `FOR UPDATE SKIP LOCKED`. `queue.Define` names a job and
gives it a handler that receives the job's arguments. The arguments are stored
as JSON, so pass IDs, not open resources. Name the definition after the action
(`SendWelcome`) and its arguments type after the thing (`Welcome`). List every
definition in `app.Jobs`. The name is what's stored, so renaming the Go
variable or type is safe. Two definitions with the same name panic at startup.

```go
type Welcome struct {
	UserID uuid.UUID
}

var SendWelcome = queue.Define("send-welcome", func(ctx context.Context, a Welcome) error {
	user, err := db.FindUser(ctx, a.UserID)
	if err != nil {
		return err
	}
	return services.From(ctx).Mail.Welcome(ctx, user.Email)
}, queue.Options{Queue: "mail", Tries: 5, Backoff: []time.Duration{10 * time.Second, time.Minute}})

var PruneSessions = queue.Define("prune-sessions", func(ctx context.Context, _ struct{}) error {
	_, err := auth.PruneSessions(ctx)
	return err
})

var ChargeCard = queue.Define("charge-card", chargeCard, queue.Options{Tries: 3}).
	OnFail(func(ctx context.Context, a Charge, err error) error { // after the last try
		return db.MarkOrderUnpaid(ctx, a.OrderID, err.Error())
	})

id, err := jobs.SendWelcome.Dispatch(c, jobs.Welcome{UserID: user.ID})
jobs.SendWelcome.Dispatch(c, args, queue.Delay(10*time.Minute)) // or queue.At(t)
jobs.SendWelcome.Dispatch(c, args, queue.On("high"))            // overrides Options.Queue
jobs.PruneSessions.Dispatch(c, struct{}{})
```

- **Transactions:** inside `pg.Tx`, `Dispatch` inserts with the transaction, so the
  job exists only if the transaction commits and a worker never sees it before
  your rows. Workers wake on `NOTIFY` at commit and poll every 2s for delayed jobs.
- **Options:** `Queue` (`default`; 1–100 bytes), `Tries` (1), `Backoff` (the wait before each
  retry, the last repeating; none), `Timeout` (1m; the job's `ctx` ends, so pass
  it on). The queue is fixed when a job is dispatched. The worker uses the
  `Tries`, `Backoff` and `Timeout` of the definition it runs, so a deploy changes
  jobs already queued. A job name has 1–100 bytes and no spaces; `Define` panics
  on a bad name or options.
- **Outcomes:** `nil` deletes the job. An error retries it while tries remain, or
  fails it. `queue.Fail(err)` fails it now; `queue.Release(d)` runs it again after
  `d` without using a try. Panics are recovered and count as errors
  (`*queue.PanicError` has the stack); a timeout is `*queue.TimeoutError`.
- **Failures** move the job to `tj_failed_jobs`, call the `OnFail` hook if it has
  one, and log one ERROR line `job failed` with `job`, `job_id`, `queue`,
  `attempt` and `err`. A retry is a WARN line, a success INFO. `OnFail` returns a
  copy of the definition, so chain it where you declare the job.
- **Inside a job** (and its `OnFail`), `ctx` carries the settings, pool,
  storage and services. `tj.Log(ctx)` is a logger tagged with the job, and
  `queue.AttemptOf(ctx)` gives its `ID`, `Job` name, `Queue` and attempt
  `Number`. The job ID makes a good idempotency key.
- **Crashes:** a running job holds a one-minute lease that its worker renews; if
  the worker dies, another claims the job when the lease ends, and that lost run
  counts as a try (`queue.ErrAbandoned` when none remain). On SIGTERM a worker
  stops claiming, waits `ShutdownTimeout` for running jobs, then cancels them and
  gives the try back. Jobs can run twice, so make them idempotent.

#### Workers

`WORKERS=4` makes `serve` run four workers beside the HTTP server (the
scaffold's `.env` sets 2 for `tj dev`). Each worker runs one job at a time. To
scale them apart, run workers in their own process:

```sh
shop queue work                                     # WORKERS workers (or 1), QUEUES or every queue, and the schedule
shop queue work --queues high,default --workers 8   # drain high before default
shop queue work --once                              # run what's ready, then exit (CI, cron); no schedule; 1 on a database error
```

A worker logs JSON on stdout like `serve` when stderr isn't a terminal. Restart
workers on deploy like the server; SIGTERM drains them.

```sh
shop queue failed                    # failed jobs, newest first
shop queue retry <id>... | all       # queue them again with fresh tries
shop queue forget <id>...            # delete failed jobs; or --older-than 24h, or --all
shop queue clear <queue>             # delete a queue's waiting jobs; running ones finish
shop queue schedule                  # each schedule's next and last run
```

#### Schedule

Every process that runs workers also runs the schedule, and each run is queued
exactly once however many there are. A run that was due while no worker was up
is queued once when one starts.

```go
var Schedule = []*queue.Periodic{
	SyncFeeds.Every(5*time.Minute, Feeds{Source: "rss"}),                    // :00, :05, … (UTC)
	PruneSessions.Cron("0 3 * * *", struct{}{}),                             // 03:00 UTC
	SendDigest.Cron("30 9 * * mon-fri", Digest{Team: "sales"}).In(newYork), // 5 fields, names, @daily
}
```

A scheduled job is registered automatically. Its name, spec and a hash of its
arguments identify it in `tj_job_schedules`, so `Report.Every(time.Hour,
ReportArgs{Kind: "sales"})` and `ReportArgs{Kind: "ops"}` are separate
schedules; changing the arguments or spec starts a new schedule that first runs
at its next slot. `queue schedule` prints each one's next and last run.

### Commands

App commands are urfave/cli v3 commands registered with `Commands(...)`; flags,
arguments, aliases and `--help` are urfave's. Each action gets a context
carrying the settings, pool, storage, services and a text logger on stderr.

```go
func Prune() *cli.Command {
	return &cli.Command{
		Name:  "posts:prune",
		Usage: "Delete drafts nobody has edited in a while",
		Flags: []cli.Flag{&cli.IntFlag{Name: "days", Value: 30}},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			n, err := db.PruneDrafts(ctx, cmd.Int("days"))
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.Root().ErrWriter, "deleted %d drafts\n", n)
			return nil
		},
	}
}
```

- **Output:** results (tables, IDs, anything a script pipes) go to
  `cmd.Root().Writer` (stdout); progress and messages go to
  `cmd.Root().ErrWriter` (stderr). Read input from `cmd.Root().Reader`. Never
  use `os.Stdout`/`os.Stdin` directly, or `tt.Command` can't capture them.
- **Exit status:** `nil` → 0. An error → 1, logged at ERROR as
  `command failed` with `command` and `err` (panics too, with `stack`), so cron
  failures reach the same place as 5xx. `tj.UsageError("expected one <email>")`
  or a bad flag/missing required flag → 2 with a `--help` hint, not logged.
  `cli.Exit("3 broken links", 3)` → that status with its message (empty for
  none), not logged. An error wrapping `context.Canceled` after Ctrl-C or
  SIGTERM → 130, silently.
- **Names:** `posts:prune` is listed under `posts` in `--help` (set
  `Category` to override). A name or alias already taken (`serve`, `dev`,
  `migrate`, `version`, `help`, or another command) panics at startup.
  An unknown command is a usage error, not `serve`.
- **Signals:** Ctrl-C/SIGTERM cancel the action's context, so a query in
  flight fails; a second Ctrl-C kills the process. To finish the current
  batch before stopping, run each batch on `context.WithoutCancel(ctx)` and
  check `ctx` between batches:

  ```go
  for {
  	n, err := db.PruneBatch(context.WithoutCancel(ctx), 100)
  	if err != nil || n == 0 {
  		return err
  	}
  	if ctx.Err() != nil {
  		fmt.Fprintln(cmd.Root().ErrWriter, "stopped; run again to delete the rest")
  		return cli.Exit("", 130)
  	}
  }
  ```

### Tests — `tj/tjtest`

```go
func TestMain(m *testing.M) { tjtest.Main(m, app) } // postgres:19 via testcontainers

func TestMe(t *testing.T) {
	t.Parallel()
	tt := tjtest.New(t) // fresh database cloned from a migrated template; skipped with -short
	tt.Client.LoginAs(tt.CreateUser("ada@example.com", "correct horse"))
	tt.Client.Get("/api/auth/me").AssertStatus(http.StatusOK).AssertJSONPath("email", "ada@example.com")
	tt.Client.Post("/api/posts", map[string]any{"title": ""}).
		AssertStatus(http.StatusUnprocessableEntity).
		AssertInvalidMessage("title", "is required"). // a message contains the text
		AssertValid("body")                           // no errors for body
}
```

Jobs don't run on their own in tests. `tt.RunJobs()` runs every ready job,
including retries and jobs they dispatch, until none is left; failures are in
`tt.Reported()`. `tt.Queued(job)` decodes the arguments of a job's queued runs:

```go
tt.Client.Post("/api/invites", body).AssertStatus(http.StatusCreated)
tt.AssertQueued(jobs.SendInvite, func(a jobs.Invite) bool { return a.Email == "ada@example.com" })
tt.RunJobs().AssertNothingReported()
```

`AssertInvalid(fields...)` needs an `errors` body with every field;
`AssertValid()` with no fields means no validation errors at all.
`AssertJSONPath` reads a dot path (`items.0.id`) and compares by JSON value.

`tt.Command(args...)` runs an app command in the test's process, on its
database and services (register the commands in the `app` given to `Main`);
`tt.CommandWithInput(stdin, args...)` feeds standard input:

```go
tt.CommandWithInput("correct horse\n", "users:set-password", "ada@example.com").
	AssertSuccessful().
	AssertErrorOutputContains("created ada@example.com")
tt.Command("users:set-password").AssertExitCode(2)
```

`AssertOutputContains`/`AssertOutputMissing` check stdout,
`AssertErrorOutputContains`/`AssertErrorOutputMissing` stderr; also
`AssertFailed` and `AssertNoOutput`. A failed command's error is reported
(below), not written to stderr. Commands do their real work: `migrate create`
writes a file. Test routes with `tt.Client`, not `serve`.

Each `T` records the errors the app logged as failures (`Error` 5xx, panics,
failed commands, any ERROR log with an `err` attribute), from requests,
commands and `tt.Ctx`:

```go
tt.Client.Post("/api/checkout", body).AssertStatus(http.StatusPaymentRequired)
tt.AssertNothingReported()
tt.AssertReported(search.ErrUnavailable)         // errors.Is
tt.AssertNotReported(search.ErrUnavailable)
tt.AssertReportedWhere(func(err *net.OpError) bool { return err.Op == "dial" }) // errors.AsType
```

## Developing tj

```sh
go run ./cmd/tj lint                              # lint (same checks as apps)
go tool golangci-lint fmt ./...                   # gofumpt + goimports
go test -short ./...                              # everything that doesn't need Docker
go test ./tests/                                  # tj as apps use it, against postgres:19 (Docker)
go test -run TestE2E ./cmd/tj                     # tj new → lint → fmt → go test → build
TJ_REPLACE=$PWD go run ./cmd/tj new example.com/x # scaffold against this checkout
```

Tests live in `tests/` and use tj the way an app does: `tj.New`, routes,
commands and jobs, checked through responses, exit codes, logs and the
database. Tests that need Postgres use `tjtest.New` and are skipped with
`-short`; the rest boot an app without a database. Two kinds of tests stay
next to their code because they can't be reached that way: the job lease races
in `internal/jobs` and the `tj` CLI in `cmd/tj`.

The project template lives in `cmd/tj/template` (`*.tmpl` files use `[[ ]]`
delimiters).
