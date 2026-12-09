package tests

import (
	"net/http"
	"strings"
	"testing"

	"github.com/oldani/tj/tjtest"
)

func TestHealth(t *testing.T) {
	t.Parallel()
	tt := tjtest.New(t)
	res := tt.Client.Get("/health").AssertStatus(http.StatusOK)
	if got := string(res.Body); got != `{"status":"ok"}` {
		t.Fatalf("body = %s", got)
	}
}

func TestSecurityHeaders(t *testing.T) {
	t.Parallel()
	tt := tjtest.New(t)
	res := tt.Client.Get("/api/empty").AssertStatus(http.StatusOK)
	want := map[string]string{
		"X-Content-Type-Options":  "nosniff",
		"Referrer-Policy":         "strict-origin-when-cross-origin",
		"X-Frame-Options":         "DENY",
		"Content-Security-Policy": "default-src 'self'; frame-ancestors 'none'",
	}
	for k, v := range want {
		if got := res.Header.Get(k); got != v {
			t.Errorf("%s = %q, want %q", k, got, v)
		}
	}
	if res.Header.Get("Strict-Transport-Security") != "" {
		t.Error("HSTS without TLS")
	}
}

func TestCSRFExempt(t *testing.T) {
	t.Parallel()
	tt := tjtest.New(t)
	c := tt.NewClient()
	c.Header.Set("Origin", "https://hooks.example")
	c.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if got := c.Post("/hooks/form", []byte("event=paid")).AssertStatus(http.StatusOK).Map()["event"]; got != "paid" {
		t.Fatalf("event = %v", got)
	}
	c.Post("/api/posts", []byte("title=x")).AssertStatus(http.StatusUnsupportedMediaType)
	c.Post("/form", []byte("event=paid")).AssertStatus(http.StatusUnsupportedMediaType)
}

func TestSettingsOnContext(t *testing.T) {
	t.Parallel()
	tt := tjtest.New(t)
	if got := tt.Client.Get("/api/greeting").AssertStatus(http.StatusOK).Map()["greeting"]; got != "hello" {
		t.Fatalf("greeting = %v", got)
	}
}

func TestNilSlicesEncodeAsEmptyArrays(t *testing.T) {
	t.Parallel()
	tt := tjtest.New(t)
	if got := string(tt.Client.Get("/api/empty").Body); got != `{"items":[]}` {
		t.Fatalf("body = %s", got)
	}
}

func TestValidation(t *testing.T) {
	t.Parallel()
	tt := tjtest.New(t)

	res := tt.Client.Post("/api/posts", map[string]any{
		"title":                "far too long a title",
		"items":                []map[string]int{{"qty": 1}, {"qty": 0}},
		"password":             "a",
		"passwordConfirmation": "b",
	}).AssertStatus(http.StatusUnprocessableEntity)

	var body struct {
		Message string              `json:"message"`
		Errors  map[string][]string `json:"errors"`
	}
	res.JSON(&body)
	want := map[string]string{
		"title":                "The title field must not be greater than 10 characters.",
		"author.name":          "The author.name field is required.",
		"items.1.qty":          "The items.1.qty field must be greater than or equal to 1.",
		"passwordConfirmation": "The password confirmation field must match password.",
	}
	for field, msg := range want {
		if got := body.Errors[field]; len(got) != 1 || got[0] != msg {
			t.Errorf("errors[%s] = %v, want %q", field, got, msg)
		}
	}
	if len(body.Errors) != len(want) {
		t.Errorf("errors = %v", body.Errors)
	}
	if body.Message != "The title field must not be greater than 10 characters. (and 3 more errors)" {
		t.Errorf("message = %q", body.Message)
	}
	res.AssertInvalid("title", "author.name", "items.1.qty").
		AssertInvalidMessage("items.1.qty", "greater than or equal to 1").
		AssertValid("items.0.qty", "password")
}

func TestBindDecodeErrors(t *testing.T) {
	t.Parallel()
	tt := tjtest.New(t)

	tt.Client.Header.Set("Content-Type", "application/json")
	tt.Client.Post("/api/posts", []byte(`{"title": 42}`)).
		AssertStatus(http.StatusUnprocessableEntity).
		AssertInvalidMessage("title", "The title field must be a string.")

	tt.Client.Post("/api/posts", []byte(`{"title": `)).AssertStatus(http.StatusBadRequest)
	tt.Client.Post("/api/posts", []byte(`not json`)).AssertStatus(http.StatusBadRequest)

	big := `{"title":"` + strings.Repeat("a", 2<<20) + `"}`
	tt.Client.Post("/api/posts", []byte(big)).AssertStatus(http.StatusRequestEntityTooLarge)

	tt.Client.Header.Del("Content-Type")
	tt.Client.Post("/api/posts", map[string]any{"title": "Hi", "author": map[string]string{"name": "Ada"}}).
		AssertStatus(http.StatusCreated).
		AssertValid().
		AssertJSONPath("title", "Hi").
		AssertJSONPath("author.name", "Ada")
}

func TestBindMultipartUsesJSONNames(t *testing.T) {
	t.Parallel()
	tt := tjtest.New(t)

	tt.Client.Post("/api/posts", tjtest.Form().Field("title", "Hi").Field("author[name]", "Ada").Field("items[0][qty]", "2")).
		AssertStatus(http.StatusCreated).
		AssertJSONPath("title", "Hi").
		AssertJSONPath("author.name", "Ada").
		AssertJSONPath("items.0.qty", 2)
	tt.Client.Post("/api/posts", tjtest.Form().Field("title", "Hi").Field("items[0][qty]", "two")).
		AssertStatus(http.StatusUnprocessableEntity).
		AssertInvalidMessage("items.0.qty", "must be an integer").
		AssertInvalid("author.name")
}

func TestBindRequiresJSON(t *testing.T) {
	t.Parallel()
	tt := tjtest.New(t)

	c := tt.NewClient().WithToken(tt.CreateUser("ada@example.com", "correct horse"))
	c.Header.Set("Content-Type", "text/plain")
	c.Post("/api/posts", []byte(`{"title":"Hi","author":{"name":"Ada"}}`)).
		AssertStatus(http.StatusUnsupportedMediaType)
	c.Header.Set("Content-Type", "application/json; charset=utf-8")
	c.Post("/api/posts", []byte(`{"title":"Hi","author":{"name":"Ada"}}`)).AssertStatus(http.StatusCreated)
}

func TestErrorMapping(t *testing.T) {
	t.Parallel()
	tt := tjtest.New(t)

	res := tt.Client.Get("/api/users/01937b4e-0000-7000-8000-000000000000").AssertStatus(http.StatusNotFound)
	if got := string(res.Body); got != `{"message":"Not Found"}` {
		t.Errorf("404 body = %s", got)
	}
	res = tt.Client.Get("/api/users/not-a-uuid").AssertStatus(http.StatusNotFound)
	if got := string(res.Body); got != `{"message":"Not Found"}` {
		t.Errorf("bad id body = %s", got)
	}
	tt.Client.Post("/api/dupe", nil).AssertStatus(http.StatusConflict)
	tt.Client.Get("/api/does-not-exist").AssertStatus(http.StatusNotFound)

	res = tt.Client.Get("/api/busy").AssertStatus(http.StatusServiceUnavailable)
	if got := string(res.Body); got != `{"message":"Back in a minute."}` || res.Header.Get("Retry-After") != "60" {
		t.Errorf("503 = %s %v", got, res.Header)
	}
	tt.AssertNothingReported()

	res = tt.Client.Get("/api/oops").AssertStatus(http.StatusInternalServerError)
	if got := string(res.Body); got != `{"message":"Server error."}` {
		t.Errorf("500 body = %s", got)
	}
	tt.AssertReported(errSecret)

	tt.Client.Get("/api/boom").AssertStatus(http.StatusInternalServerError)
	tt.AssertReportedWhere(func(err error) bool { return err.Error() == "panic: boom" })
	if n := len(tt.Reported()); n != 2 {
		t.Errorf("reported %d errors, want 2: %v", n, tt.Reported())
	}
}

func TestSPA(t *testing.T) {
	t.Parallel()
	tt := tjtest.New(t)
	c := tt.NewClient()

	get := func(path string, header ...string) *tjtest.Response {
		for i := 0; i < len(header); i += 2 {
			c.Header.Set(header[i], header[i+1])
		}
		defer func() { c.Header = http.Header{} }()
		return c.Get(path)
	}

	res := get("/settings/profile", "Accept", "text/html,application/xhtml+xml")
	res.AssertStatus(http.StatusOK)
	if !strings.Contains(string(res.Body), "<title>app</title>") || res.Header.Get("Cache-Control") != "no-cache" {
		t.Fatalf("index: %s %v", res.Body, res.Header)
	}
	etag := res.Header.Get("ETag")
	get("/settings/profile", "Accept", "text/html", "If-None-Match", etag).AssertStatus(http.StatusNotModified)

	get("/settings/profile", "Accept", "application/json").AssertStatus(http.StatusNotFound)
	get("/missing.png", "Accept", "text/html").AssertStatus(http.StatusNotFound)
	get("/.gitkeep").AssertStatus(http.StatusNotFound)

	res = get("/assets/app-123.js", "Accept-Encoding", "gzip, br")
	if string(res.Body) != "brotli-bytes" || res.Header.Get("Content-Encoding") != "br" ||
		res.Header.Get("Cache-Control") != "public, max-age=31536000, immutable" {
		t.Fatalf("br asset: %q %v", res.Body, res.Header)
	}
	res = get("/assets/app-123.js", "Accept-Encoding", "gzip, br;q=0")
	if string(res.Body) != "gzip-bytes" {
		t.Fatalf("gzip asset: %q", res.Body)
	}
	res = get("/assets/app-123.js", "Accept-Encoding", "identity")
	if string(res.Body) != "console.log('identity')" || res.Header.Get("Content-Encoding") != "" {
		t.Fatalf("identity asset: %q", res.Body)
	}
	for accept, want := range map[string]string{
		"GZIP, BR":            "brotli-bytes",
		"gzip, br; q=0":       "gzip-bytes",
		"br;q=0.000, gzip":    "gzip-bytes",
		"br;q=0.5":            "brotli-bytes",
		"deflate, zstd;q=0.5": "console.log('identity')",
		"br;q=0, gzip;q=0.0":  "console.log('identity')",
	} {
		if got := string(get("/assets/app-123.js", "Accept-Encoding", accept).Body); got != want {
			t.Errorf("Accept-Encoding %q: %q, want %q", accept, got, want)
		}
	}

	if cc := get("/favicon.svg").Header.Get("Cache-Control"); cc != "no-cache" {
		t.Fatalf("favicon Cache-Control = %q", cc)
	}
}
