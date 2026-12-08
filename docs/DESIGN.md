# tj — design

tj is a personal, opinionated framework for Go APIs (Gin + pgx + Postgres) with an optional Solid frontend served by the Go binary.

## 1. Shape
- Thin Go library + `tj` CLI in a single module: `github.com/oldani/tj`. Project templates are embedded in the CLI (`//go:embed`).
- Personal: opinions are hard-coded, no plugin system, breaking changes allowed.
- One tag (`v0.x.y`) versions both CLI and library; `tj new` pins the app's `go.mod` to the CLI's own version.
- tj itself: golangci-lint as a `go tool` dep (same pinned version and config as apps), linted with `go run ./cmd/tj lint`; library tests with testcontainers; an e2e test runs `tj new` → `tj lint` → `go test` → `tj build`; GitHub Actions on the tj repo only; docs = README.

## 2. Stack & versions
- Backend: Gin, goose, **pgx v5 (no sqlc)**, Postgres 19.
- Frontend: scaffolded from `npm create solid@latest` (Solid 2, `with-tailwindcss`): Solid 2 + `@solidjs/router` 2 + `@solidjs/meta`, file routes (`filesystem-routing`), Tailwind 4 (`@tailwindcss/vite`), Vite 8 (`@solidjs/vite-plugin`, turnkey client mode), Vitest, TypeScript 7, oxlint (+ `eslint-plugin-solid` v2) + oxfmt, npm.
- Go lint/format: golangci-lint v2 + gofumpt + tagliatelle (`json: camel`).
- No comments in Go code (tj and apps): `tj lint` runs `internal/nocomments`, which allows only `//go:` and `//nolint:` directives and skips generated files. Reasons live in tests, this document, or commit messages.
- Versions: Go 1.27, Node 26, `postgres:19`, exact npm pins. Each tj release bumps to the latest stable; no back-compat.
- Use the newest features where they fit: `os.Root`, `encoding/json/v2`, `go tool`, `t.Context`, `testing/synctest`, `sync.WaitGroup.Go`, iterators, `uuidv7()`.
- Per-project dev tools pinned as `go tool` deps: goose, air, golangci-lint.

## 3. `tj` CLI
| Command | Behavior |
|---|---|
| `tj new <module> [--api-only]` | Scaffold, `git init`, `go mod tidy`, `npm install`, random `SECRET_KEY` written to `.env` |
| `tj dev` | `docker compose up -d db` → `go tool air` (runs `serve`) → Vite; prefixed, colored output; Ctrl-C stops all; restores `web/dist/.gitkeep`. Each child runs in its own process group (the group ID is the leader's PID) and is signaled as a group, since background jobs of a non-interactive shell ignore SIGINT |
| `tj build` | `npm run build` → `go build -trimpath -ldflags "-X …version=<git describe>" -o bin/<name>`; restores `web/dist/.gitkeep` |
| `tj lint` | golangci-lint + nocomments + oxlint + `tsc --noEmit` |
| `tj fmt` | golangci-lint fmt (gofumpt) + oxfmt |
| anything else | forwarded to `go run . <cmd>` (`tj migrate up`, `tj users:set-password`, custom commands) |

- `tj` loads `.env` for `dev` and forwarded commands. The app binary never reads `.env`.
- No generators (`make:*`), no CI scaffold.

## 4. App binary
- urfave/cli v3. Built-ins from the library: `serve` (default), `migrate up|down|status|create`, `version`. App commands in `commands/`, registered in `main.go`.
- Mode (`dev` / `serve`) is decided by the command; no `APP_ENV`.
- Migrations: goose SQL, embedded. Only applied via explicit `migrate up` — never on boot, never in dev, no startup refusal. Single history: tj ships no migrations of its own.
- Boot: `App.Boot` builds settings, logger, pool, storage disk and services (`serve`, `dev`, app commands, `tjtest.New`). `App.BootDB` stops after the pool; `migrate up|down|status` and tjtest's template migration use it, so a storage or service problem never blocks migrations.

## 5. Project layout
```
main.go                 tj.New(settings.New).Services(services.New), routes, commands, //go:embed all:web/dist
go.mod  package.json  vite.config.ts  tsconfig.json  oxlint.config.ts  .oxfmtrc.json
AGENTS.md               agent guide: commands, layout, conventions, services (both modes)
Dockerfile  compose.yaml  .env  .env.example  .golangci.yml
settings/settings.go    type Settings struct{ tj.Settings; …app fields }; settings.Get(c)
services/services.go    type Services struct{ …shared clients }; New(ctx) (*Services, error); services.From(c)
routes/routes.go        Register(ctx, r): middleware stack + every route (api.Router)
handlers/<feature>.go   one file per feature; handlers/auth.go scaffolded
commands/<cmd>.go       commands/users.go → users:set-password <email>
db/<table>.go           model struct + query funcs (inline SQL)
db/migrations/*.sql     initial migration: users, sessions, tls_certs
tests/                  black-box HTTP tests
web/AGENTS.md           Solid 2 primer + ui-sdk pointers (SPA only)
web/src/{App,Document}.tsx  app shell + document shell (no index.html)
web/src/routes/         file routes: index, login, register, [...404]
web/src/{api,components}/
web/file-routes.d.ts    generated route types (committed)
web/public/             favicon.ico, robots.txt (copied as-is by Vite)
web/dist/.gitkeep       build output (`web/dist/client`); only .gitkeep committed
storage/                local storage (gitignored)
```
- `--api-only` omits `web/`, `package.json`, Vite/TS/oxc config.
- Binary name = last segment of the module path.
- `web/dist/.gitkeep` is committed so a fresh clone compiles; without a build the binary serves a "frontend not built" page.

## 6. Settings
- Go code, not files: `settings.New(mode tj.Mode) Settings` starts from `tj.Defaults()` (reads tj's env vars). `tj.Env("X")` = required, `tj.EnvOr("X", def)` = optional; all missing vars reported together at boot, then exit.
- Carried on the request context: `settings.Get(c)`.
- **Env** (secret or per-deployment): `SECRET_KEY` (HKDF-derived subkeys for JWT and signed URLs), `DATABASE_URL`, `PORT` (8080), `ALLOWED_HOSTS`, `TRUSTED_PROXIES`, `CORS_ORIGINS`, `TLS_DOMAINS`, `STORAGE` (`local`/`s3`), `S3_ENDPOINT`, `S3_BUCKET`, `S3_REGION`, `S3_ACCESS_KEY`, `S3_SECRET_KEY`.
- **Code** (behavior): log level, access-token TTL (15m), session TTL (720h), max upload size (32 MiB) and files (20), storage path, CSP override, server timeouts (read-header 5s, read 30s, write 60s, idle 120s), shutdown timeout 15s, JSON body limit 1 MB.

## 6.1 Services
- Shared dependencies built once per boot: `App.Services[T](func(ctx) (*T, error))` (a generic method), read with `tj.ServicesOf[T](ctx)`, wrapped by the app as `services.From(c)`.
- Env → settings → services: the constructor reads `settings.Get(ctx)` (pool, disk and logger are on `ctx` too), never the environment. Secrets get empty fallbacks and fail when used, not at boot.
- Not built for migrations (`BootDB`). A constructor error (or a nil result) stops boot with `services: …`.
- If `*T` implements `io.Closer`, `Instance.Close` calls it after requests drain and before the pool closes; its error is logged.
- Lives on the instance, not in globals: each `tjtest.New` builds its own, so parallel tests swap fields on `services.From(tt.Ctx)` freely.
- Integration packages (`billing`, `geo`, …) never import `services`; dependencies between them are passed in `services.New`. Fields must be safe for concurrent use; per-request values stay on the context.
- No tj HTTP client wrapper: `*http.Client` is reusable and safe for concurrent use; tests point clients at `httptest.Server`.

## 7. HTTP
- Middleware lives in `github.com/oldani/tj/middleware` and is wired by the app in `routes.Register`, not hidden in tj. `App.Routes(fn)` gets the root router and the boot context (`settings.Get(ctx)`); tests share the same function, so they run the same stack. App middleware is a plain `gin.HandlerFunc` on `r.Use` or a group.
- Scaffolded order: root `Recover` → `AccessLog` (no request ID) → `TrustedHosts(s.HostAllowlist())` → `SecurityHeaders(s.CSP, s.TLS())` → `CORS(s.CORSOrigins)` → `CSRF(s.CORSOrigins, exempt...)`. CSRF covers every route; routes that take cross-site form posts (webhooks) are exempted by ServeMux pattern, e.g. `CSRF(s.CORSOrigins, "/hooks/")`.
- tj still owns the plumbing: request context (settings, pool, disk, logger, services), body limits (`api.Limit(api.Limits{})` on the engine, after `/health`: `MaxBodySize`, or `MaxUploadSize` + 1 MiB for multipart, wrapped before any handler reads; route groups rewrap the *original* body with `api.Limit(api.Limits{…})`, so they can raise limits too, and `Bind`, the file count and `Upload.Store` read the effective limits from the context; `Limit` is the only layer that wraps the body, and it removes the parsed multipart form's temp files after the chain returns, because net/http only cleans up the original request, not Gin's copy. `MaxUploadFiles` is checked after parsing: the byte cap bounds the parse itself), `/health` (registered before app middleware, so it bypasses it), signed-file route and SPA/404 fallback (registered after, so root middleware covers them). `CORS_ORIGINS` is validated at boot.
  - Trusted hosts: `Settings.HostAllowlist()` = `ALLOWED_HOSTS` + `TLS_DOMAINS` (+ localhost in dev); nil (any host) in test mode or when `ALLOWED_HOSTS` contains `*`. A leading dot matches the domain and its subdomains. Others → 400. `TRUSTED_PROXIES` controls client IP.
  - Security headers: `X-Content-Type-Options: nosniff`, `Referrer-Policy: strict-origin-when-cross-origin`, `X-Frame-Options: DENY`, `Content-Security-Policy: default-src 'self'; frame-ancestors 'none'` (overridable), HSTS only with TLS.
  - CORS: off unless `CORS_ORIGINS` is set; credentials only for listed origins.
  - CSRF: cookie-authenticated POST/PUT/PATCH/DELETE must be `application/json` or `multipart/form-data` and `Origin` must match host. No tokens. Runs without a session cookie too, to block login CSRF. Bearer requests are exempt (browsers can't send that header cross-origin without a preflight). Panics on an invalid origin or exempt pattern; Boot validates `CORS_ORIGINS`.
- `/health`: DB ping (1s timeout) → 200 `{"status":"ok"}` / 503 `{"status":"unavailable"}`; not access-logged.
- API under `/api`, no version prefix.
- SPA serving:
  - `/api/*` and missing files → real 404. HTML navigations (GET, `Accept: text/html`, no extension) → `index.html`.
  - Precompressed `.br` / `.gz` served by `Accept-Encoding`.
  - `/assets/*` → `public, max-age=31536000, immutable`. `index.html` and `web/public` files → `no-cache` + ETag (content hash at boot).
  - JSON responses are not compressed.
- TLS: off (default) or Let's Encrypt via `gin-gonic/autotls` `RunWithOptions(ctx, …, WithManager(m))` when `TLS_DOMAINS` is set, cert cache in Postgres (`tls_certs`). `:80` serves ACME + redirects to HTTPS.
- Graceful shutdown on SIGINT/SIGTERM: stop accepting, drain in-flight requests (15s), close pgx pool, exit. Second Ctrl-C forces exit.

## 8. Handlers — `github.com/oldani/tj/api` (dot-imported; whitelisted in `.golangci.yml`)
- Signature: `func(c *gin.Context) Response`. Registered on `api.Router` (wraps `*gin.RouterGroup`; `Group`/`Use` pass through; `.Gin()` for raw handlers).
- Responses: `OK(v)`, `Created(v)`, `NoContent()`, `Fail(Errors)`, `Abort(status, msg ...string)` (default msg = status text), `Error(err)`, `File(key)`, `Download(key, name)`. Returning `nil` = response already written (streaming, SSE).
- Hook: an input with `Validate(c *gin.Context, errs Errors) error` is called by `Bind`/`BindQuery` only after tags pass (expensive checks never see malformed input). tj supplies `errs` (no typed-nil trap); added errors → 422/400 after tag errors; a returned error → `Error(err)`.
- `Optional[T]{Value, Set}` tells "not sent" from `null`/empty: json/v2 calls its `UnmarshalJSONFrom` only for present keys; the form decoder sets it when the key is present. go-playground validates `Value` through its `Valuer` interface; tj drops errors for unset fields (and anything under them) and reports `null` on a non-nullable `T` as required. No `pg` helper for partial updates yet.
- Query strings: `BindQuery(c, &in)` uses the same decoder and trimming on `URL.Query()` only. Lenient: parameters decode into a fresh value (defaults are never written through), sent fields are copied over the defaults, and rules run on that final value, so cross-field rules see it whole. A sent parameter that fails to convert or validate is dropped (its default restored) and rules run again; an error on a field that wasn't sent drops the remaining sent parameters. Only fields whose rules start with `required` (before `dive`) fail, with 400, and then the input is left untouched.
- Uploads: `*Upload` / `[]*Upload` fields, filled only from multipart files (a JSON value is a type error). Content type and extension are sniffed from the first 512 bytes. Rules `image` (no SVG), `mimes=…` (extension, type or `type/*`), `maxsize`/`minsize` with units. Gin's `MaxMultipartMemory` is 8 MiB; bigger files spill to temp files. Replaces `FormFile` and `storage.PutFile`.
- Also exported: `Bind`, `BindQuery`, `Upload`, `Optional`, `Some`, `Errors`, `Log(c)`, `ParamUUID(c, name)` (a malformed ID → 404, like a missing row, so the ID format isn't an error case).
- Input: explicit `if res := Bind(c, &in); res != nil { return res }`. JSON is decoded with json/v2; form and multipart bodies with tj's form decoder, by `json` names (`a[b]`, `items[0][x]`, `tags[]`), body only, collecting every conversion error. Strings are then trimmed (except fields named `*password*` and `transform:"raw"`), blank `*string` → `nil`, and `transform:"lower|upper"` applied, before validation with Gin's validator; a field that failed to convert skips its rules.
- Validation messages: Laravel-style English (`The title field is required.`) for common rules; apps can register custom rules + messages. Keys are JSON paths (`author.name`, `items.0.qty`). `label:"…"` replaces the humanized name in `:attribute` and in `:param` of field comparisons. JSON type errors are collected for every field by a `json.WithUnmarshalers` hook that decodes each scalar with standard `json.Unmarshal` (recording a semantic error at its path instead of stopping) and skips objects/arrays sent to a type that can't hold them; accepted values are exactly what json/v2 accepts. Inputs with value options (`,string`, `format:`), which the per-value decode can't see, use plain json/v2 and report the first error. `uuid.UUID` and `time.Time` errors name the expected format.
- Error bodies:
  - 422: `{"message": "<first> (and N more errors)", "errors": {"field": ["…"]}}`
  - other errors: `{"message": "…"}`
  - `pgx.ErrNoRows` → 404, unique violation → 409, anything else → logged, 500 `"Server error."`
- Success bodies: no envelope, json/v2 (nil slices → `[]`). No pagination in v1.
- Models are returned directly; request input uses separate structs.

## 9. Data — `github.com/oldani/tj/pg`
- `Get[T](c, sql, args...)`, `Select[T]`, `Rows[T]` (`iter.Seq2`), `Exec` (rows affected), `Tx(c, func(c context.Context) error)`. Pool/transaction found through the context; `Tx` commits on nil, rolls back on error/panic.
- `db/<table>.go`: struct + query functions, SQL inline. `pgx.NamedArgs` for named params; slices with `= ANY($1)`.
- Tags: `json:"camelCase"` only (no `db` tags — pgx matches `CreatedAt` ↔ `created_at`).
- Nullable columns → pointers → always `null` in JSON.
- Primary keys: UUIDv7 via `uuidv7()`.

## 10. Auth — `github.com/oldani/tj/auth` (no routes)
- Passwords: `Hash(pw)`, `Check(hash, pw)` — **bcrypt** (cost 12; passwords over 72 bytes rejected). `Attempt` compares against a dummy hash for unknown emails so it takes as long as for known ones.
- `Attempt(c, email, pw) (uuid.UUID, error)` — reads only `id, password_hash`.
- Cookie sessions: `Login(c, userID)`, `Logout(c)`. Cookie `session`: opaque, HttpOnly, Secure, SameSite=Lax, DB-backed, 720h sliding.
- Tokens: `IssueTokens(c, userID)`, `Refresh(c, token)`, `Revoke(c, …)`. Access JWT (HS256, `Authorization: Bearer`, 15m default); opaque refresh token in `sessions`, rotated on use, reuse revokes the chain. Refresh locks the whole family, not the token row, so rotation and reuse of different tokens in one chain serialize and a revocation can't miss a fresh successor.
- Middleware: `Authenticate` (401 without valid session/token). `Identify(c) (uuid.UUID, bool)` for rare mixed routes. `UserID(c)`.
- No `tj.User`: apps load their own user (`db.FindUser(c, id)`).
- Schema contract: `users(id uuid, email text unique, password_hash text)`, `sessions(…)`. Tables are app-owned (scaffolded migration) and freely alterable.
- Scaffolded `handlers/auth.go`: SPA projects → register, login, logout, me, change password (cookie); `--api-only` → token, refresh.
- Out: email verification, SMTP, lockout, roles.

## 11. Storage — `github.com/oldani/tj/storage`
- `Put(c, key, r)`, `Get(c, key)`, `Delete`, `Exists`, `URL(c, key, ttl)`. Uploads are `*api.Upload` fields bound by `Bind`; `Upload.Store(c, dir)` writes `dir/<uuidv7>.<sniffed ext>` (never the client's name) and `StoreAs(c, key)` a chosen key, both enforcing the route's upload limit.
- Drivers: local disk (`os.Root`, signed tj URLs) or S3-compatible (presigned URLs). Disk found through the context.
- Keys only; no metadata table. Serving via `api.File` / `api.Download`; served files get `Content-Security-Policy: default-src 'none'; style-src 'unsafe-inline'; sandbox` so uploaded HTML or SVG can't run scripts on the app origin.
- S3 `Put` spools non-seekable readers to a temp file: the SDK only signs seekable bodies.

## 12. Logging
- slog: JSON in `serve`, colored text in `dev`. One access line per request: method, path, status, duration, user ID.

## 13. Frontend (scaffold, copied into the project)
- `@solidjs/router` 2 with file routes (`web/src/routes/`, typed `paths` from `router.ts`); Solid 2 built-in async + router data helpers; no TanStack Query; no component library.
- `api.ts`: fetch wrapper throwing typed `ApiError` (`message` / `errors`); 401 → `/login?next=<path>`. TS types written by hand.
- Auth: login/register pages, auth store (`/api/auth/me` on boot), `<Protected>` wrapper, logout.
- `vite-plugin-compression2`: gzip + brotli (quality 11), threshold 1 KB, originals kept.
- `@solidjs/vite-plugin` in client start mode prerenders the shell into `web/dist/client` (its convention); `Frontend()` serves that subdirectory of the embedded `web/dist`.
- Dev: Vite on `:5173` proxies `/api` → Go `:8080`, preserving `Host`.

## 14. Testing & deploy
- `tjtest` (library): `tests/main_test.go` `TestMain` starts `postgres:19` via testcontainers-go, migrates a template DB; `tjtest.New(t)` clones it (`CREATE DATABASE … TEMPLATE`) and returns an app + HTTP client with a login helper and assertions (`AssertStatus`, `AssertInvalid`, `AssertInvalidMessage`, `AssertValid`, `AssertJSONPath`). Parallel-safe. The client uses `localhost` instead of `127.0.0.1`, because cookie jars (like browsers) send Secure cookies over plain HTTP only to localhost. No frontend tests.
- Dockerfile: `node:26` → `golang:1.27` → distroless static, non-root; entrypoint = binary (`serve` default). Deploy runs `migrate up` as a separate step.
- `compose.yaml`: `postgres:19` only.

## 15. Not in v1
Background jobs, websockets, email/SMTP, email verification, OAuth, pagination, rate limiting / login lockout, roles, OpenTelemetry, request IDs, generators, CI scaffold, file metadata table.
