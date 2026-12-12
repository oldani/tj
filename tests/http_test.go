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
		t.Error("HSTS outside serve mode")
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

	tt.Client.Post("/api/dupe", nil).AssertStatus(http.StatusConflict)
	tt.Client.Get("/api/does-not-exist").AssertStatus(http.StatusNotFound).AssertJSONPath("message", "Not Found")
	tt.AssertNothingReported()

	tt.Client.Get("/api/boom").AssertStatus(http.StatusInternalServerError).AssertJSONPath("message", "Server error.")
	tt.AssertReportedWhere(func(err error) bool { return err.Error() == "panic: boom" })
	if n := len(tt.Reported()); n != 1 {
		t.Errorf("reported %d errors, want 1: %v", n, tt.Reported())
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
