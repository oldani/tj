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
| `tj dev` | `docker compose up -d --wait` (every service in `compose.yaml`, if there is one) → `go tool air` (runs the app's `serve` in dev mode) → Vite → each process in `Procfile.dev`; prefixed output; a process that exits doesn't stop the others; Ctrl-C stops all |
| `tj build` | `npm run build` → `go build -trimpath -ldflags "-X …version=<git describe>"` for `.` → `bin/<name>` and each main package under `cmd/` → `bin/<dir>` |
| `tj lint` | golangci-lint + nocomments (no Go comments except `//go:` and `//nolint:`) + oxlint + `tsc --noEmit` |
| `tj fmt` | `golangci-lint fmt` (gofumpt) + oxfmt |
| `tj <anything else>` | `go run . <anything else>` in dev mode — `tj migrate up`, `tj users:set-password <email>`, your commands |
| `tj`, `tj --help` | tj's commands, then the app's (`go run . --help`) when `go.mod` requires tj; `tj help <command>` shows a command's arguments and flags |

`tj` loads `.env` for `dev` and forwarded commands. The app binary never reads `.env`.

## Docs

| Doc | Covers |
|---|---|
| [App](docs/app.md) | `main.go` wiring, the binary's commands, tj's tables, settings, services |
| [HTTP and handlers](docs/http.md) | middleware, body limits, responses, errors, input binding and validation, uploads, server-sent events |
| [Data, auth and storage](docs/data.md) | `tj/pg` (queries, transactions, notifications), sessions and tokens, `tj/storage` |
| [Jobs](docs/jobs.md) | defining and dispatching jobs, workers, the schedule |
| [Commands](docs/commands.md) | app CLI commands: output, exit status, signals |
| [Tests](docs/testing.md) | `tj/tjtest`: HTTP, command and job tests |

Apps scaffolded by `tj new` point their agents at these docs from `AGENTS.md`.

## Developing tj

```sh
go run ./cmd/tj lint                              # lint (same checks as apps)
go tool golangci-lint fmt ./...                   # gofumpt + goimports
go test -short ./...                              # everything that doesn't need Docker
go test ./tests/                                  # tj as apps use it, against postgres:19 (Docker)
go test -run TestE2E ./cmd/tj                     # tj new → lint → fmt → go test → build
go test -run TestDev ./cmd/tj                     # tj dev with real air and Procfile.dev
TJ_REPLACE=$PWD go run ./cmd/tj new example.com/x # scaffold against this checkout
```

Tests live in `tests/` and use tj the way an app does: `tj.New`, routes,
commands and jobs, checked through responses, exit codes, logs and the
database. Tests that need Postgres use `tjtest.New` and are skipped with
`-short`; the rest boot an app without a database. Two kinds of tests stay
next to their code because they can't be reached that way: the job lease races
in `internal/jobs` and the `tj` CLI in `cmd/tj`.

The project template lives in `cmd/tj/template` (`*.tmpl` files use `[[ ]]`
delimiters). Its `AGENTS.md.tmpl` routes agents to `docs/`; a test in `cmd/tj`
checks that every doc it names exists.

Generated apps keep their copy of the template, so a change they need to make
goes into [CHANGELOG.md](CHANGELOG.md) in the same commit. That covers template
edits, breaking API or settings changes, new tj migrations and deploy changes.
Add the entry under `## Unreleased` at the top, creating it if needed, and mark
it Required, Optional or Note. When tagging a release, rename that heading to
the version and date: `## v0.2.0 (2026-12-20)`.
