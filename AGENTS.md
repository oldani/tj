# tj

## Testing

Test tj the way an app uses it. A test that passes must mean an app works.

- Black-box only. Test through tj's public surface: HTTP, commands and jobs
  through `tjtest` in `tests/`, the exported Go API from `tests/`, and the built
  `tj` binary in `cmd/tj/` (`package main_test`; build a fixture project and run
  `tj` in it).
- No unit tests, no in-package tests, no `export_test.go`, and no test hooks or
  test-only variables in production code. `tests/lint_test.go` enforces where
  tests live.
- Assert outcomes an app can see: status codes, bodies, headers, rows, files,
  exit codes and output. Don't assert which internal functions ran.
- Test what tj decides, not what libraries and services do. Trust S3, the AWS
  SDK, bcrypt, `mime`, gin and Postgres. Don't fake them and don't start
  containers for them. Postgres runs for real because tj can't run without it.
- If a bug can only be caught by reaching inside, change the design so the bug
  can't be written. For example, job writes go through one function that adds
  the lease check, and `WorkOnce` claims only while nothing is running.
- Don't mock tj's own packages.

Run `go test ./...` (needs Docker). `-short` skips the database and e2e tests.
