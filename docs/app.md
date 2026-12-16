# The app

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
app's [commands](commands.md). Migrations run only with an
explicit `migrate up`, which holds a Postgres advisory lock, so two deploys
running it at once take turns (the second waits up to 15 minutes). With
PgBouncer in transaction mode, run `migrate up` against Postgres directly.
`serve` and `queue work` log a warning at start while any of your migrations
are pending; they still start, so code can deploy ahead of its migrations.

tj owns the tables its packages query: `tj_jobs`, `tj_failed_jobs`,
`tj_job_schedules` and `tj_sessions`. Their migrations ship inside tj, apply
before yours on `migrate up`, are recorded in `tj_db_version` and show as
`tj/…` in `migrate status`. They only go forward; `migrate down` rolls back
your migrations only. After upgrading tj, `serve` and `queue work` refuse to
start until `migrate up` has applied any new tj migrations. Don't edit these
tables or name your own with a `tj_` prefix.

## Settings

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

`tj.Env("X")` is required, `tj.EnvOr("X", def)` optional, and
`tj.EnvParse("X", def, parse)` optional and typed:
`tj.EnvParse("POOL_SIZE", 10, strconv.Atoi)`,
`tj.EnvParse("API_TIMEOUT", 5*time.Second, time.ParseDuration)`. Every missing or
unparsable variable is reported at once at boot. The environment holds what differs
per deployment; tuning values are fields set in code. From the environment: `SECRET_KEY` (≥ 32 chars; HKDF
subkeys for JWTs and signed URLs), `DATABASE_URL`, `PORT` (8080; `serve --addr` overrides it), `ALLOWED_HOSTS`
(required by `serve`; `.example.com` matches subdomains, `*` any), `TRUSTED_PROXIES`,
`CORS_ORIGINS`, `STORAGE` (`local`/`s3`), `S3_*`, `WORKERS` ([workers](jobs.md#workers)
`serve` runs; 0) and `QUEUES` (priority order; every queue). Everything else
(TTLs, limits, timeouts, CSP, log level) is a field set in code.

`New` gets the mode the app booted in. `tj dev` and every command run through
`tj` (`tj migrate up`, `tj queue work`, `tj serve`, your commands) boot in
`tj.ModeDev`. A binary from `go build` or `tj build`, and a plain `go run .`,
boot in `tj.ModeServe`. In production run the binary, not `tj`: `tj migrate up`
against a production `DATABASE_URL` still boots with dev settings.

## Services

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
- [Tests](testing.md): each `tjtest.New(t)` builds its own services, so a parallel test can
  swap a field before its first request:
  `services.From(tt.Ctx).Geocoder = fakeGeocoder{}`, or point a client at an
  `httptest.Server`.

## Development

`tj dev` loads `.env`, runs `docker compose up -d --wait` when there's a
`compose.yaml`, then runs the Go server under air, Vite when there's a `web/`,
and each process in `Procfile.dev`:

```
# Procfile.dev
ml:  cd ml && uv run uvicorn app:api --reload --port 8001
bot: cd bot && npm run dev
```

Each line is `name: command`; blank lines and `#` comments are skipped. Names
use letters, digits, `-` and `_`, and `go` and `web` are reserved for tj's own
processes. Commands run through `sh -c` from the project root with `.env` in
their environment, so `cd dir && …` works. Each process's output is prefixed
with its name; the process reloads itself (`--reload`, `node --watch`) if it
needs to. A process that exits or fails to start is reported
(`tj: ml exited: exit status 1`) and the others keep running; it isn't
restarted. Only Ctrl-C ends `tj dev`: it stops every process, and a second
Ctrl-C kills them.

Every service in `compose.yaml` starts with `tj dev`. Put the ones you only
want sometimes under a compose `profiles:` entry.

`Procfile.dev` is for development only. `tj build` and the Dockerfile build
the Go binaries; deploying anything else is up to the app.
