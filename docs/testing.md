# Tests — `tj/tjtest`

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

`tt.Client.Stream(path)` opens a `Stream` route and fails unless it answers a
200 event stream; check other statuses with `Get`. `Next()` waits up to 5s for
the next event (`ID`, `Name`, raw `Data`, then `JSON(&v)` or
`AssertJSONPath`), and `AssertEnded()` waits for the server to end the stream.
The stream closes when the test ends:

```go
s := tt.Client.LoginAs(id).Stream("/api/orders/" + orderID + "/feed")
s.Next().AssertJSONPath("status", "paid")
s.AssertEnded()
```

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
