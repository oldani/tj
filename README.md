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
| `tj lint` | golangci-lint + nocomments (no Go comments except `//go:` and `//nolint:`) + oxlint + `tsc --noEmit` |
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
		Services(services.New).
		Migrations(db.Migrations).
		Routes(routes.Register).
		Commands(commands.SetPassword()).
		Frontend(dist).
		Run()
}
```

The binary (urfave/cli v3) has `serve` (default), `migrate up|down|status|create`,
`version` and the app's commands, whose actions get a context carrying the
settings, pool, storage and services. Migrations run only with an explicit
`migrate up`, and boot only settings and the pool: no storage, no services.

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

- `serve`, `dev`, app commands and every `tjtest.New` build services; `migrate`
  doesn't. An error from `New` stops boot with `services: …`.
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
`middleware.CSRF(s.CORSOrigins, "/hooks/")`. `/health` bypasses app
middleware. The CSRF check covers every unsafe request without a bearer
token — including login and registration, which have no cookie yet: the body
must be JSON or multipart and the request same-origin (or a CORS origin).
Request bodies are capped before anything reads them: `MaxBodySize` (1 MiB), or `MaxUploadSize` (32 MiB, plus 1 MiB) for multipart, plus `MaxUploadFiles` (20), which `Bind` checks after parsing (the byte cap is what bounds parsing). Raise or lower them for a group with `api.Limit(api.Limits{Upload: 512 << 20})`; read bodies only in route or group middleware, since root middleware runs under the defaults. `/health` pings the database. The API lives under `/api`; everything else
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

Responses: `OK`, `Created`, `NoContent`, `Fail(Errors)`, `Abort(status, msg...)`,
`Error(err)`, `File(key)`, `Download(key, name)`, or `nil` when the handler wrote
the response itself. Bodies are encoded with `encoding/json/v2` (nil slices → `[]`).
`ParamUUID(c, "id")` parses a route parameter and answers 404 when it isn't a
UUID.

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
adds give a 422 (400 from `BindQuery`); a returned error goes through `Error`:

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
- Files over 8 MiB spill to temp files, removed after the request.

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

`Put`, `Get`, `Delete`, `Exists`, `URL`. Store uploads with `Upload.Store`.
Local disk goes through `os.Root` with signed tj URLs; S3-compatible buckets use
presigned URLs.

### Tests — `tj/tjtest`

```go
func TestMain(m *testing.M) { tjtest.Main(m, app) } // postgres:19 via testcontainers

func TestMe(t *testing.T) {
	t.Parallel()
	tt := tjtest.New(t) // fresh database cloned from a migrated template
	tt.Client.LoginAs(tt.CreateUser("ada@example.com", "correct horse"))
	tt.Client.Get("/api/auth/me").AssertStatus(http.StatusOK).AssertJSONPath("email", "ada@example.com")
	tt.Client.Post("/api/posts", map[string]any{"title": ""}).
		AssertStatus(http.StatusUnprocessableEntity).
		AssertInvalidMessage("title", "is required"). // a message contains the text
		AssertValid("body")                           // no errors for body
}
```

`AssertInvalid(fields...)` needs an `errors` body with every field;
`AssertValid()` with no fields means no validation errors at all.
`AssertJSONPath` reads a dot path (`items.0.id`) and compares by JSON value.

## Developing tj

```sh
go run ./cmd/tj lint                              # lint (same checks as apps)
go tool golangci-lint fmt ./...                   # gofumpt + goimports
go test -short ./...                              # unit tests
go test ./internal/integration/                   # library against postgres:19 (Docker)
go test -run TestE2E ./cmd/tj                     # tj new → lint → fmt → go test → build
TJ_REPLACE=$PWD go run ./cmd/tj new example.com/x # scaffold against this checkout
```

The project template lives in `cmd/tj/template` (`*.tmpl` files use `[[ ]]`
delimiters). CI runs on GitHub Actions for this repository only; generated
projects get no CI.
