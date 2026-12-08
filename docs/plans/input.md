# Plan — request input, validation and uploads

**Status: done** (d01e396 … cacd820, one commit per step). Changes from the plan:
- `AssertInvalid` doesn't check the status, so it also works for 400s from `BindQuery`.
- JSON values decode exactly as json/v2 decodes them (the review reverted an
  early "numbers as text" leniency). The type-error hook decodes scalars with
  `json.Unmarshal`. Inputs with `,string` or `format:` options fall back to
  plain json/v2 and report the first error.
- The engine-level `Limit` caps every body, not only multipart. Raw readers
  such as webhooks are now limited to `MaxBodySize` unless a group raises it.
- Added `Some(v)` to build a set `Optional`.

Source: Laravel Go's "Requests" and "Validation" docs. Goal: adopt the parts
that fit a JSON API + SPA, and skip the server-rendered ones (old input, error
bags, redirect-back, content negotiation, policies).

## Current state (what we're changing)

- `api.Bind` (`api/bind.go`): json/v2 for JSON; Gin's `binding.Form` for
  form/multipart → validated by go-playground through `binding:"…"` tags.
- **Bug:** the form path matches the `form` tag or the **Go field name**, while
  error keys use the `json` tag. `firstName=Ada` fails as required;
  `FirstName=Ada` binds. Every camelCase multipart form is broken.
- JSON decode stops at the first type error. `uuid.UUID`/`time.Time` errors
  say only "is invalid".
- Uploads: `FormFile(c, field)` + `storage.PutFile(c, key, fh)`; the app picks
  the key (often from the client's filename). `storage.Serve` sets
  Content-Type from the key's extension, which nothing checks.
- Limits: `MaxBodySize` (JSON, 1 MiB) is applied in `Bind`; `MaxUploadSize`
  (32 MiB) + 1 MiB overhead wraps multipart bodies **before routing** in
  `server.go`. Gin's `MaxMultipartMemory` is the default (32 MiB), so every
  allowed upload is held in memory.
- `tjtest.Response` has only `AssertStatus`, `JSON` and `Map`.

## Pipeline after this plan

```
Bind(c, &in)        BindQuery(c, &in)
  │ decode: JSON (json/v2) | form + multipart (tj decoder, json tags, *Upload)
  │ normalize: trim strings (not passwords), blank *string → nil, transform tag
  │ validate tags (go-playground), Optional[T] only when Set
  │ if tags pass and in has Validate(c, errs) → run it
  └ 422 (Bind) | lenient drop or 400 (BindQuery)
```

One decoder, one normalizer and one error formatter shared by both entry
points. Each step below adds a part of the pipeline, and each step ships as
its own commit with tests and doc updates (README, DESIGN.md, template
`AGENTS.md`).

---

## Order

| # | Step | Depends on | Size |
|---|---|---|---|
| 1 | Test assertions | — | S |
| 2 | `ParamUUID` | — | S |
| A | tj form decoder (fixes the form-tag bug) | — | M |
| 4 | Normalize: trim, blank → nil, `transform` | A | S |
| 3 | `BindQuery` | A, 4 | M |
| 8 | Messages: all type errors, type names, labels | A | M |
| 5 | `Validate(c, errs)` hook | — | S |
| 7 | `*Upload` fields, file rules, `Store` | A, 8 | L |
| 6 | `Optional[T]` | 8 | M |
| 9 | Per-route limits | 7 | M |

Assertions come first so every later step's tests use them. Step A comes
before 3, 4 and 7, which all build on it.

---

## 1. Test assertions — `tjtest`

```go
res.AssertInvalid("title", "author.name") // 422 and each field has errors
res.AssertInvalidMessage("title", "is required") // a message contains substr
res.AssertValid("body")                   // those fields have no errors
res.AssertValid()                         // not a 422 with an errors object
res.AssertJSONPath("user.email", "ada@example.com") // optional; dot path into body
```

- Parse the body once, lazily, into the `{message, errors}` shape.
- Failure output lists the actual `errors` map.
- Migrate `internal/integration/http_test.go` and the template's
  `tests/auth_test.go.tmpl` to use them.

## 2. `ParamUUID` — `api`

```go
id, res := ParamUUID(c, "id")
if res != nil { return res }
```

- A malformed ID answers **404** `{"message":"Not Found"}`, like a missing row,
  so it doesn't reveal the ID format. (Decision 1.)
- UUID only. Primary keys are always `uuidv7()`; no `ParamInt` until a caller
  needs one.
- Migrate the `/api/users/:id` route in the integration test.

## A. tj form decoder — `api/form.go`

Replace Gin's form mapping with a decoder that walks the target struct by
**`json` tags** (the same names as JSON bodies and error keys).

- Sources: `url.Values` (query and urlencoded body) and `MultipartForm`
  (values and files).
- Supports: `string`, `bool` (`1/0`, `true/false`, `on/off`, `yes/no`), ints,
  uints, floats, `encoding.TextUnmarshaler` (`uuid.UUID`, `time.Time`, …),
  pointers, slices (repeated `tag=a&tag=b` or `tag[]=`), nested structs
  (`address[city]`), and slices of structs (`items[0][sku]`).
- **Collects every conversion error** by field path (`items.0.qty`) instead of
  stopping at the first, using the same type wording as JSON (step 8).
- Fields the request doesn't send keep their current value, so
  `in := Filters{Page: 1}` survives.
- The urlencoded body stays capped by `MaxBodySize`.
- Delete the `binding.Form` and `binding.FormMultipart` paths.

Tests are table-driven unit tests in `api`, with no Docker: camelCase names,
nesting, slices, bools, uuid, time, pointers, and multiple errors at once.

## 4. Normalize — `api/normalize.go`

Runs after decoding, for JSON and forms alike, before validation.

- Trim surrounding whitespace on every `string`, `*string` and `[]string`,
  including nested ones, **except** fields whose json name contains
  `password` (case-insensitive). That covers `password`, `currentPassword`
  and `passwordConfirmation`.
- After trimming, a blank `*string` becomes `nil` and a blank `string` becomes
  `""`. So `required` rejects `"   "`.
- `transform:"lower"` / `transform:"upper"` on string-like fields (including
  slices and `Optional[string]` after step 6).
- `transform:"raw"` opts a field out of trimming. (Decision 2.)
- Template: `RegisterInput.Email` gets `transform:"lower"`, so `email,max=255`
  checks the stored value. `auth.NormalizeEmail` stays for `Attempt` and
  `CreateUser` callers outside HTTP.

## 3. `BindQuery` — `api`

```go
f := ProductFilters{Page: 1}
if res := BindQuery(c, &f); res != nil { return res }
```

- Reads only `c.Request.URL.Query()` through decoder A and normalizer 4. It
  never touches the body and doesn't check Content-Type.
- **Lenient by default:** a parameter that fails to convert, or fails a rule
  on a field **without** `required`, is dropped, and the field is reset to its
  value from before binding (snapshot before decoding).
- A field **with** `required` (or `required_*`) that is missing, blank or
  invalid → **400** with the usual `{message, errors}` body.
- Runs the step 5 hook; hook errors → 400.
- Flat structs only, since query strings are flat. Nested fields are decoded
  but not reset individually.

## 8. Messages — `api/bind.go`, `api/validation.go`

1. **Every JSON type error.** Decode with `json.WithUnmarshalers` and an
   `UnmarshalFromFunc[any]` that peeks the next token's kind and compares it
   with the target's reflect kind. On a mismatch it records an error at
   `dec.StackPointer()`, calls `SkipValue`, and returns nil. Otherwise it
   returns `json.SkipFunc`. Syntax errors stay a 400.
   *Spike first* to confirm the `any` hook is called for nested values and has
   no noticeable cost. If it fails, keep the current single error.
2. **Type names:** `uuid.UUID` → "must be a valid UUID", `time.Time` → "must be
   a valid date and time (RFC 3339)", `*Upload` → "must be a file". Used by
   both the JSON and form decoders.
3. **Labels:** `label:"email address"` replaces the humanized name in
   `:attribute`. When another field is referenced (`eqfield=Password`), its
   label is used in `:param`. Labels are resolved by walking the input's type
   along `fe.StructNamespace()`.
4. Ordering is unchanged: the first message follows struct order, and hook
   errors come after tag errors.

## 5. `Validate` hook — `api`

```go
func (in *StoreOrder) Validate(c *gin.Context, errs Errors) error {
	stock, err := db.ProductStock(c, in.ProductID)
	if err != nil { return err }
	if in.Quantity > stock { errs.Add("quantity", fmt.Sprintf("Only %d left.", stock)) }
	return nil
}
```

- Optional interface on the input pointer. `Bind` and `BindQuery` call it
  **only after the tag rules pass**, so database checks never see malformed
  input. This acts as Laravel's `Bail` for the expensive checks. (Decision 3.)
- `errs` is non-nil and supplied by tj. That avoids the "typed nil map as
  error" trap, and the hook never builds the response.
- Returning a non-nil error → `Error(err)` (logged 500, or 404/409 by the
  usual mapping). Non-empty `errs` → 422 (Bind) or 400 (BindQuery).
- Covers conditional rules, request-dependent limits (`auth.UserID(c)`) and
  existence checks. Top-level only: nested structs add their own paths
  (`items.2.qty`).

## 7. Uploads — `api/upload.go`

```go
type UpdateAvatar struct {
	Avatar *Upload   `json:"avatar" binding:"required,image,maxsize=2MB"`
	Photos []*Upload `json:"photos" binding:"max=5,dive,image,maxsize=5MB"`
}

key, err := in.Avatar.Store(c, "avatars") // "avatars/<uuidv7>.png"
```

- `Upload{Name, Size}` plus `ContentType()` (sniffed from the first 512 bytes
  with `http.DetectContentType`, lazy and cached), `Extension()` (from the
  sniffed type through a small table, `""` when unknown), `Open()`,
  `Store(ctx, dir)` and `StoreAs(ctx, key)`.
- `Name` is the client's base name and is never used in keys.
- Decoder A fills `*Upload`/`[]*Upload` from `MultipartForm.File` (`photos`
  or `photos[]`). Nil means no file was sent.
- Rules registered on go-playground, with Laravel wording:
  - `image`: jpeg, png, gif, webp, bmp; SVG never passes.
  - `mimes=pdf png`: by sniffed extension or type, with `video/*` allowed.
  - `maxsize=2MB` / `minsize=10KB`: units required.
- `Store` enforces `MaxUploadSize` (or the route limit from step 9) and
  writes through `storage.Put`. Because the stored extension comes from the
  sniffed type, `storage.Serve`'s extension-based Content-Type becomes correct.
- **Delete** `FormFile` and `storage.PutFile`. Migrate the integration
  `/upload` route and the storage tests to `*Upload` and `Store`.
- Set `engine.MaxMultipartMemory` to 8 MiB so larger files spill to temp
  files. Go removes them after the request.
- Add `tjtest.Form().Files(field, …)` for multi-file tests.

## 6. `Optional[T]` — `api/optional.go`

```go
type EditProfile struct {
	Name Optional[string]  `json:"name" binding:"required,max=255"`
	Bio  Optional[*string] `json:"bio"  binding:"max=1000"`
}
name, ok := in.Name.Get()
```

- `json/v2` `UnmarshalJSONFrom`: an absent field never calls it (`Set=false`).
  `null` or a value sets `Set=true`. Decoder A sets it when the key is present.
- Validation: tj validates `Optional` fields itself with `validate.Var(value,
  tag)` **only when `Set`**, under the field's path. `required` means "not
  empty, if sent", and `null` on a non-pointer `T` fails as required.
  *Spike first:* confirm how go-playground treats tags on struct-typed fields,
  and stop it from evaluating them on `Optional` (Decision 4).
- `MarshalJSONTo` encodes `Value`. `IsZero() == !Set`, so `omitzero` omits
  unset fields when echoing.
- Normalizer 4 and `transform` see through it.
- **Out of scope:** a `pg` helper that writes only the fields that were set.
  Revisit after a real PATCH handler exists (Decision 5).

## 9. Per-route limits — `api`

```go
videos := r.Group("/videos", api.Limit(api.Limits{Upload: 512 << 20}))
```

- Move the multipart cap out of the pre-routing wrapper in `server.go`. A tj
  engine middleware, registered before app middleware, keeps the original
  body on the context and wraps it with `MaxBytesReader(default)`.
- `Limit` rewraps **the original body** with the new cap, so a route can raise
  the limit as well as lower it, and stores the limits on the context. `Bind`
  (JSON `Body`) and `Upload.Store` read them from there, falling back to
  settings.
- Add `MaxUploadFiles` (default 20), counted in decoder A → 413.
- Rule for apps (from Laravel): read bodies only in route or group
  middleware. A root middleware that reads the body is bound by the default
  limits.
- Test: a 2 MiB upload is rejected by default and accepted on a route with a
  raised `Limit`. The early 413 without reading the whole body still holds.

---

## Decisions to confirm

1. A malformed `:id` → **404** (proposed) or 400?
2. Opt-out-of-trimming tag name: `transform:"raw"` (proposed)?
3. Should the hook run only when tags pass (proposed), or always, with its
   errors merged?
4. Should `Optional` keep using the `binding` tag, with tj skipping it for
   go-playground (proposed), or use a separate tag?
5. Skip the `pg` partial-update helper for now (proposed)?
6. Should file sizes use units (`maxsize=2MB`, proposed) or Laravel's
   kilobytes (`max=2048`)?

## Not doing

Old input and flash, error bags, redirect-back responses, `Prefers` /
`ExpectsJSON` / `IsPrefetch`, `Authorize` and policies, a pointer-based
`rule.Field` system replacing tags, and `Unique`/`Exists` rules (the
unique-violation → 422 pattern is safe under concurrent requests; checking
first can race).
