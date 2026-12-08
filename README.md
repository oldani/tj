# tj

A personal, opinionated framework for Go APIs — Gin, pgx and Postgres — with an
optional Solid frontend served by the same binary.

One module, `github.com/oldani/tj`, holds a thin library and the `tj` CLI.
Opinions are hard-coded, there are no plugins, and breaking changes are allowed.
One tag (`v0.x.y`) versions both; `tj new` pins new apps to the CLI's own version.
The design lives in [docs/DESIGN.md](docs/DESIGN.md).

**Stack:** Go 1.27 · Gin · pgx v5 (no sqlc) · goose · Postgres 19 · Solid 2 (from
`npm create solid`) + `@solidjs/router` 2 · Tailwind 4 · Vite 8 · TypeScript 7 · oxlint/oxfmt ·
golangci-lint v2 (gofumpt, tagliatelle `json: camel`).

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
| `tj lint` | golangci-lint + oxlint + `tsc --noEmit` |
| `tj fmt` | `golangci-lint fmt` (gofumpt) + oxfmt |
| `tj <anything else>` | `go run . <anything else>` — `tj migrate up`, `tj users:set-password <email>`, your commands |

`tj` loads `.env` for `dev` and forwarded commands. The app binary never reads `.env`.
The binary name is the last segment of the module path. `web/dist/.gitkeep` is
committed (and restored after builds) so a fresh clone compiles; without a
frontend build the binary serves a "frontend not built" page. Vite builds into
`web/dist/client`, which `Frontend` serves.

## The app

```go
// main.go
//go:embed all:web/dist
var dist embed.FS

func main() {
	tj.New(settings.New).
		Migrations(db.Migrations).
		Routes(routes.Register).
		Commands(commands.SetPassword()).
		Frontend(dist).
		Run()
}
```

The binary (urfave/cli v3) has `serve` (default), `migrate up|down|status|create`,
`version` and the app's commands, whose actions get a context carrying the
settings, pool and storage. Migrations run only with an explicit `migrate up`.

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
`CORS_ORIGINS`, `TLS_DOMAINS`, `STORAGE` (`local`/`s3`), `S3_*`. Everything else
(TTLs, limits, timeouts, CSP, log level) is a field set in code.

### HTTP

Middleware is yours: `routes.Register(ctx, r)` wires `tj/middleware` on the root
router — recover → access log → trusted hosts → security headers → CORS → CSRF;
add your own with `r.Use` or on a group. CSRF covers every route; exempt routes
that take cross-site form posts (webhooks) by pattern, e.g.
`middleware.CSRF(s.CORSOrigins, "/hooks/")`. `/health` bypasses app
middleware. The CSRF check covers every unsafe request without a bearer
token — including login and registration, which have no cookie yet: the body
must be JSON or multipart and the request same-origin (or a CORS origin).
Multipart bodies are capped at `MaxUploadSize` before anything parses them. `/health` pings the database. The API lives under `/api`; everything else
is the SPA (HTML navigations get `index.html`, `/assets/*` is immutable, `.br`/`.gz`
siblings are served by `Accept-Encoding`); API-only apps answer unknown paths
with a JSON 404. With `TLS_DOMAINS` set, Let's Encrypt certificates come from
`autocert` with a Postgres cache: HTTPS on :443, ACME challenges and redirects
on :80, both with the configured timeouts. SIGINT/SIGTERM drain requests
(15s); a second Ctrl-C exits at once.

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

`Bind` requires `application/json` (or a form media type) and answers 415
otherwise. For uploads, `FormFile(c, field)` returns the file or a 413/422
response, then `storage.PutFile` stores it.

Responses: `OK`, `Created`, `NoContent`, `Fail(Errors)`, `Abort(status, msg...)`,
`Error(err)`, `File(key)`, `Download(key, name)`, or `nil` when the handler wrote
the response itself. Bodies are encoded with `encoding/json/v2` (nil slices → `[]`).
Add rules with `api.RegisterRule` and wording with `api.RegisterMessage`.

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
issued stay valid until they expire. Refresh rotation, reuse detection and
`Revoke` serialize on a per-chain lock. No routes and no user type: the scaffold's
`handlers/auth.go` and `db/users.go` are yours.

### Storage — `tj/storage`

`Put`, `PutFile` (enforces the upload limit), `Get`, `Delete`, `Exists`, `URL`.
Local disk goes through `os.Root` with signed tj URLs; S3-compatible buckets use
presigned URLs.

### Tests — `tj/tjtest`

```go
func TestMain(m *testing.M) { tjtest.Main(m, app) } // postgres:19 via testcontainers

func TestMe(t *testing.T) {
	t.Parallel()
	tt := tjtest.New(t) // fresh database cloned from a migrated template
	tt.Client.LoginAs(tt.CreateUser("ada@example.com", "correct horse"))
	tt.Client.Get("/api/auth/me").AssertStatus(http.StatusOK)
}
```

## Developing tj

```sh
go test -short ./...                              # unit tests
go test ./internal/integration/                   # library against postgres:19 (Docker)
go test -run TestE2E ./cmd/tj                     # tj new → lint → fmt → go test → build
TJ_REPLACE=$PWD go run ./cmd/tj new example.com/x # scaffold against this checkout
```

The project template lives in `cmd/tj/template` (`*.tmpl` files use `[[ ]]`
delimiters). CI runs on GitHub Actions for this repository only; generated
projects get no CI.
