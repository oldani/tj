# HTTP and handlers

## Middleware and limits

Middleware is yours: `routes.Register(ctx, r)` wires `tj/middleware` on the root
router — request ID → recover → access log → trusted hosts → security headers →
CORS → CSRF; add your own with `r.Use` or on a group, as a `gin.HandlerFunc` or
an `api.Handler` passed through `Wrap` (returning a response stops the chain,
returning nil continues). CSRF covers every route; exempt routes
that take cross-site form posts (webhooks) by pattern, e.g.
`middleware.CSRF(s.CORSOrigins, "/hooks/")`. Every unsafe request without a
bearer token, login and registration included, must send JSON or multipart from
the same origin (or a CORS origin).

Bodies are capped at `MaxBodySize` (1 MiB), or `MaxUploadSize` (32 MiB) and
`MaxUploadFiles` (20) for multipart. Change them for a group with
`api.Limit(api.Limits{Upload: 512 << 20})`; read bodies only in route or group
middleware, since root middleware runs under the defaults.

The server limits how long a client may take to send its headers
(`ReadHeaderTimeout`, 5s) and to keep an idle connection (`IdleTimeout`, 120s),
but not how long a body or response takes, so large uploads, downloads and
streams aren't cut off. Behind a proxy, the proxy's timeouts apply too.

The API lives under `/api`; everything else is the SPA.

### Behind a proxy

tj speaks plain HTTP; a reverse proxy in front terminates TLS, which also lets
several apps share one server. `serve` listens on `:PORT` (8080), or on
`--addr`: bind to `127.0.0.1` so the app is reachable only through the proxy.

- Set `TRUSTED_PROXIES` to the proxy's address (`127.0.0.1` on the same host),
  so the logged `ip` is the client's and not the proxy's.
- `ALLOWED_HOSTS` is still required, and the proxy must pass the `Host` header
  through (Caddy does; nginx needs `proxy_set_header Host $host`).
- The template's `middleware.SecurityHeaders(s.CSP, s.Mode == tj.ModeServe)`
  sends HSTS in serve mode; browsers ignore it over plain HTTP.

```
# Caddyfile: Caddy gets the certificates
api.example.com   { reverse_proxy 127.0.0.1:8080 }
admin.example.com { reverse_proxy 127.0.0.1:8081 }
```

```sh
api serve --addr 127.0.0.1:8080
admin serve --addr 127.0.0.1:8081
```

## Handlers — `tj/api`

```go
type CreatePost struct {
	Title string `json:"title" binding:"required,max=120"`
}

func Create(c *gin.Context) api.Response {
	var in CreatePost
	if res := api.Bind(c, &in); res != nil {
		return res // 400/413/422 with Laravel-style messages keyed by JSON path
	}
	post, err := db.CreatePost(c, auth.UserID(c), in.Title)
	if err != nil {
		return api.Error(err) // ErrNoRows → 404, unique violation → 409, else logged 500
	}
	return api.Created(post)
}
```

Responses: `api.OK`, `api.Created`, `api.NoContent`, `api.Fail(api.Errors)`,
`api.Abort(status, msg...)`, `api.Error(err)`, `api.File(key)`,
`api.Download(key, name)`, `api.Redirect(status, url)` (3xx
only; never redirect to a URL from the request unchecked), or `nil` when the handler wrote
the response itself. Bodies are encoded with `encoding/json/v2` (nil slices → `[]`).
`api.ParamUUID(c, "id")` parses a route parameter and answers 404 when it isn't a
UUID. `tj.Log(c)` is the app's logger (tagged with the job inside a job); on a
context tj didn't build it falls back to `slog.Default()`.

## Errors

Handlers turn errors into responses with `api.Error(err)`; code below them returns a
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
- `middleware.RequestID` puts a `request_id` on every log line of a request,
  so an error joins its access line, and echoes it in `X-Request-ID`. It keeps
  a client's `X-Request-ID` (letters, digits, `-_.@`, up to 128 bytes) or
  makes one. The access line also has `route` (the pattern) and `ip`
  (`TRUSTED_PROXIES` decides when forwarded headers count).

## Input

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
func (in *CreateOrder) Validate(c *gin.Context, errs api.Errors) error {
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
`api.Optional[T]`. A field the request leaves out has `Set == false` and skips all
of its rules, `required` included; a field it sends is `Set` and checked as
usual, so `required` means "not empty, if sent". `null` on a field whose `T`
can't hold it (`Optional[int]`) fails as required; use `Optional[*T]` when
`null` should clear the value:

```go
type EditProfile struct {
	Name api.Optional[string]  `json:"name" binding:"required,max=255"`
	Bio  api.Optional[*string] `json:"bio"  binding:"omitempty,max=1000"`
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
if res := api.BindQuery(c, &f); res != nil {
	return res
}
```

## Uploads

Declare files on the input struct and bind a multipart body with `Bind`:

```go
type UpdateProfile struct {
	Avatar *api.Upload   `json:"avatar" binding:"required,image,maxsize=2MB"`
	Resume *api.Upload   `json:"resume" binding:"omitempty,mimes=pdf"`
	Photos []*api.Upload `json:"photos" binding:"max=5,dive,image,maxsize=5MB"`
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

## Streaming (server-sent events)

`Stream` holds the response open and sends
[server-sent events](https://developer.mozilla.org/en-US/docs/Web/API/Server-sent_events).
Check everything that can fail with a status before you return it; once the
stream starts, the status is 200:

```go
func Feed(c *gin.Context) api.Response {
	id, res := api.ParamUUID(c, "id")
	if res != nil {
		return res
	}
	if _, err := db.FindOrder(c, id); err != nil {
		return api.Error(err) // 404 before the stream starts
	}
	return api.Stream(func(s *api.EventStream) error {
		changed, err := pg.Listen[string](s, "order:"+id.String())
		if err != nil {
			return err
		}
		defer changed.Close()
		for {
			order, err := db.FindOrder(s, id)
			if err != nil {
				return err
			}
			if err := s.Send(api.Event{ID: order.Version, Name: "order", Data: order}); err != nil {
				return err // the client is gone
			}
			if _, ok := <-changed.C; !ok {
				return changed.Err() // nil once s is done
			}
		}
	})
}
```

The handler listens before it reads, so an update committed in between still
wakes it; whatever changes the order calls `pg.Notify(c, "order:"+id.String(),
"")` in the same transaction ([notifications](data.md#notifications)). If the
subscription ends with `pg.ErrMissed`, the stream ends quietly and
`EventSource` reconnects, which reads the order again.

- `s` is the context for everything the stream does. It carries the request's
  settings, pool, services and user (`auth.UserID(s)`), and is done when the
  client disconnects or the server begins shutting down. Use `s` rather than
  `c` as the context, because `c` ignores shutdown.
- `Data` is encoded as JSON on one `data:` line (`nil` → `null`, so
  `EventSource` still delivers it). `Name` sets `event:` (default `message`),
  `ID` sets `id:` (the browser sends it back as `Last-Event-ID` when it
  reconnects: `c.GetHeader("Last-Event-ID")`), and `Retry` sets the
  reconnection delay. An ID or name with a line break is an error.
- `Send` is safe from several goroutines and flushes each event. A comment line
  goes out after `StreamHeartbeat` (15s) without events, so proxies don't close
  an idle stream.
- On shutdown, `s` is done and the stream ends right away instead of holding
  up `ShutdownTimeout`; `EventSource` reconnects to the next server.
- An error `fn` returns is logged like `Error` (5xx only, with the file and
  line that called `Stream`) unless the stream had already ended.
  `pg.ErrMissed` and `pg.ErrListenerClosed` end the stream without a log: the
  client reconnects and reads the state again.
- Browsers reconnect a stream that ends. To make an `EventSource` stop, answer
  something other than a 200 stream (`NoContent()`) or close it on the client.
- The browser's `EventSource` sends cookies but no `Authorization` header;
  token clients read the stream with `fetch`.
