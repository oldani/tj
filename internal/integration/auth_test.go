package integration_test

import (
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/oldani/tj"
	"github.com/oldani/tj/auth"
	"github.com/oldani/tj/tjtest"
)

func TestCookieSession(t *testing.T) {
	t.Parallel()
	tt := tjtest.New(t)
	id := tt.CreateUser("ada@example.com", "correct horse")

	tt.Client.Get("/api/me").AssertStatus(http.StatusUnauthorized)
	tt.Client.Post("/api/login", map[string]string{"email": "ADA@example.com", "password": "wrong"}).
		AssertStatus(http.StatusUnprocessableEntity)
	res := tt.Client.Post("/api/login", map[string]string{"email": "ADA@example.com", "password": "correct horse"}).
		AssertStatus(http.StatusNoContent)

	var cookie *http.Cookie
	for _, c := range res.Cookies() {
		if c.Name == auth.CookieName {
			cookie = c
		}
	}
	if cookie == nil || !cookie.HttpOnly || !cookie.Secure || cookie.SameSite != http.SameSiteLaxMode || cookie.MaxAge != int((720*time.Hour).Seconds()) {
		t.Fatalf("session cookie = %+v", cookie)
	}
	if got := tt.Client.Get("/api/me").AssertStatus(http.StatusOK).Map()["id"]; got != id.String() {
		t.Fatalf("me = %v, want %v", got, id)
	}

	tt.Client.Post("/api/logout", nil).AssertStatus(http.StatusNoContent)
	tt.Client.Get("/api/me").AssertStatus(http.StatusUnauthorized)
	if n := tjtest.Get[int](tt, `SELECT count(*) FROM sessions WHERE user_id = $1`, id); n != 0 {
		t.Fatalf("sessions left after logout: %d", n)
	}
}

func TestSessionExpiryAndSliding(t *testing.T) {
	t.Parallel()
	tt := tjtest.New(t)
	id := tt.CreateUser("ada@example.com", "correct horse")
	tt.Client.LoginAs(id)

	// An old session slides forward when used.
	tt.Exec(`UPDATE sessions SET expires_at = now() + interval '1 hour' WHERE user_id = $1`, id)
	tt.Client.Get("/api/me").AssertStatus(http.StatusOK)
	if left := tjtest.Get[float64](tt, `SELECT extract(epoch FROM expires_at - now()) FROM sessions WHERE user_id = $1`, id); left < (719 * time.Hour).Seconds() {
		t.Fatalf("session not extended: %v s left", left)
	}

	tt.Exec(`UPDATE sessions SET expires_at = now() - interval '1 second' WHERE user_id = $1`, id)
	tt.Client.Get("/api/me").AssertStatus(http.StatusUnauthorized)
}

func TestIdentify(t *testing.T) {
	t.Parallel()
	tt := tjtest.New(t)
	if got := tt.Client.Get("/api/whoami").AssertStatus(http.StatusOK).Map()["signedIn"]; got != false {
		t.Fatalf("anonymous signedIn = %v", got)
	}
	tt.Client.LoginAs(tt.CreateUser("ada@example.com", "pw-pw-pw-pw"))
	if got := tt.Client.Get("/api/whoami").Map()["signedIn"]; got != true {
		t.Fatalf("signedIn = %v", got)
	}
}

func TestTokens(t *testing.T) {
	t.Parallel()
	tt := tjtest.New(t)
	tt.CreateUser("ada@example.com", "correct horse")

	var first auth.Tokens
	tt.Client.Post("/api/token", map[string]string{"email": "ada@example.com", "password": "correct horse"}).
		AssertStatus(http.StatusOK).JSON(&first)
	if first.TokenType != "Bearer" || first.ExpiresIn != 900 || first.AccessToken == "" || first.RefreshToken == "" {
		t.Fatalf("tokens = %+v", first)
	}

	bearer := tt.NewClient()
	bearer.Header.Set("Authorization", "Bearer "+first.AccessToken)
	bearer.Get("/api/me").AssertStatus(http.StatusOK)
	// Bearer requests skip the CSRF checks.
	bearer.Header.Set("Origin", "https://evil.example")
	bearer.Post("/api/me/touch", []byte("x")).AssertStatus(http.StatusNoContent)

	bad := tt.NewClient()
	bad.Header.Set("Authorization", "Bearer "+first.AccessToken+"x")
	bad.Get("/api/me").AssertStatus(http.StatusUnauthorized)

	// Rotation: the new refresh token works, the old one is now a reuse that
	// revokes the whole chain.
	var second auth.Tokens
	tt.Client.Post("/api/refresh", map[string]string{"refreshToken": first.RefreshToken}).
		AssertStatus(http.StatusOK).JSON(&second)
	tt.Client.Post("/api/refresh", map[string]string{"refreshToken": first.RefreshToken}).
		AssertStatus(http.StatusUnauthorized)
	tt.Client.Post("/api/refresh", map[string]string{"refreshToken": second.RefreshToken}).
		AssertStatus(http.StatusUnauthorized)
}

func TestAccessTokenExpires(t *testing.T) {
	t.Parallel()
	tt := tjtest.New(t, func(s *tj.Settings) { s.AccessTokenTTL = -time.Minute })
	id := tt.CreateUser("ada@example.com", "correct horse")
	tt.Client.WithToken(id).Get("/api/me").AssertStatus(http.StatusUnauthorized)
}

func TestRevoke(t *testing.T) {
	t.Parallel()
	tt := tjtest.New(t)
	id := tt.CreateUser("ada@example.com", "correct horse")
	tokens, err := auth.IssueTokens(ctx(tt), id)
	if err != nil {
		t.Fatal(err)
	}
	if err := auth.Revoke(ctx(tt), tokens.RefreshToken); err != nil {
		t.Fatal(err)
	}
	tt.Client.Post("/api/refresh", map[string]string{"refreshToken": tokens.RefreshToken}).
		AssertStatus(http.StatusUnauthorized)
}

func TestPasswords(t *testing.T) {
	t.Parallel()
	h, err := auth.Hash("correct horse")
	if err != nil || !auth.Check(h, "correct horse") || auth.Check(h, "wrong") {
		t.Fatal("hash/check round trip failed")
	}
	long := string(make([]byte, 73))
	if _, err := auth.Hash(long); !errors.Is(err, auth.ErrPasswordTooLong) {
		t.Fatalf("73-byte password: %v", err)
	}
}

func TestCSRF(t *testing.T) {
	t.Parallel()
	tt := tjtest.New(t)
	tt.Client.LoginAs(tt.CreateUser("ada@example.com", "correct horse"))

	tt.Client.Post("/api/me/touch", map[string]string{}).AssertStatus(http.StatusNoContent)
	tt.Client.Post("/api/me/touch", []byte("a=b")).AssertStatus(http.StatusUnsupportedMediaType) // no JSON content type

	tt.Client.Header.Set("Origin", "https://evil.example")
	tt.Client.Post("/api/me/touch", map[string]string{}).AssertStatus(http.StatusForbidden)
	tt.Client.Header.Set("Origin", tt.URL)
	tt.Client.Post("/api/me/touch", map[string]string{}).AssertStatus(http.StatusNoContent)
	tt.Client.Header.Del("Origin")
	tt.Client.Header.Set("Sec-Fetch-Site", "cross-site")
	tt.Client.Post("/api/me/touch", map[string]string{}).AssertStatus(http.StatusForbidden)
}

// Requests that establish a session are guarded too (login CSRF): no cookie
// is needed for the checks to apply.
func TestLoginCSRF(t *testing.T) {
	t.Parallel()
	tt := tjtest.New(t)
	tt.CreateUser("ada@example.com", "correct horse")
	creds := map[string]string{"email": "ada@example.com", "password": "correct horse"}

	cross := tt.NewClient()
	cross.Header.Set("Origin", "https://evil.example")
	cross.Post("/api/login", creds).AssertStatus(http.StatusForbidden)
	if cross.Cookie(auth.CookieName) != "" {
		t.Fatal("cross-origin login set a session cookie")
	}

	site := tt.NewClient()
	site.Header.Set("Sec-Fetch-Site", "cross-site")
	site.Post("/api/login", creds).AssertStatus(http.StatusForbidden)

	form := tt.NewClient()
	form.Header.Set("Content-Type", "text/plain")
	form.Post("/api/login", []byte(`{"email":"ada@example.com","password":"correct horse"}`)).
		AssertStatus(http.StatusUnsupportedMediaType)
	if n := tjtest.Get[int](tt, `SELECT count(*) FROM sessions`); n != 0 {
		t.Fatalf("%d sessions created", n)
	}

	same := tt.NewClient()
	same.Header.Set("Origin", tt.URL)
	same.Post("/api/login", creds).AssertStatus(http.StatusNoContent)
}

// Rotation of a successor racing with reuse of its predecessor must never
// leave a live token in the chain.
func TestRefreshReuseRace(t *testing.T) {
	t.Parallel()
	tt := tjtest.New(t)
	id := tt.CreateUser("ada@example.com", "correct horse")

	for range 20 {
		first, err := auth.IssueTokens(ctx(tt), id)
		if err != nil {
			t.Fatal(err)
		}
		second, err := auth.Refresh(ctx(tt), first.RefreshToken)
		if err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		wg.Go(func() { _, _ = auth.Refresh(ctx(tt), first.RefreshToken) }) // reuse
		wg.Go(func() { _, _ = auth.Refresh(ctx(tt), second.RefreshToken) })
		wg.Wait()

		live := tjtest.Get[int](tt, `SELECT count(*) FROM sessions
			WHERE kind = 'refresh' AND revoked_at IS NULL
			AND family_id = (SELECT family_id FROM sessions WHERE token_hash = sha256($1::bytea))`,
			[]byte(first.RefreshToken))
		if live != 0 {
			t.Fatalf("%d live tokens left in a reused chain", live)
		}
	}
}

func TestSetPasswordEndsSessions(t *testing.T) {
	t.Parallel()
	tt := tjtest.New(t)
	id := tt.CreateUser("ada@example.com", "correct horse")
	tt.Client.LoginAs(id)
	tokens, err := auth.IssueTokens(ctx(tt), id)
	if err != nil {
		t.Fatal(err)
	}

	if err := auth.SetPassword(ctx(tt), id, "battery staple"); err != nil {
		t.Fatal(err)
	}
	tt.Client.Get("/api/me").AssertStatus(http.StatusUnauthorized)
	tt.Client.Post("/api/refresh", map[string]string{"refreshToken": tokens.RefreshToken}).
		AssertStatus(http.StatusUnauthorized)
	if _, err := auth.Attempt(ctx(tt), "ada@example.com", "battery staple"); err != nil {
		t.Fatalf("new password: %v", err)
	}

	// A failure leaves both the password and the sessions untouched.
	tt.Client.LoginAs(id)
	if err := auth.SetPassword(ctx(tt), id, strings.Repeat("x", 73)); err == nil {
		t.Fatal("73-byte password accepted")
	}
	tt.Client.Get("/api/me").AssertStatus(http.StatusOK)
}

func TestCORS(t *testing.T) {
	t.Parallel()
	tt := tjtest.New(t, func(s *tj.Settings) { s.CORSOrigins = []string{"https://app.example"} })
	c := tt.NewClient()
	c.Header.Set("Origin", "https://app.example")
	c.Header.Set("Access-Control-Request-Method", "POST")
	c.Header.Set("Access-Control-Request-Headers", "content-type")
	res := c.Do(http.MethodOptions, "/api/posts", nil).AssertStatus(http.StatusNoContent)
	if res.Header.Get("Access-Control-Allow-Origin") != "https://app.example" ||
		res.Header.Get("Access-Control-Allow-Credentials") != "true" ||
		res.Header.Get("Access-Control-Allow-Headers") != "content-type" {
		t.Fatalf("preflight headers = %v", res.Header)
	}

	c.Header.Set("Origin", "https://other.example")
	res = c.Get("/api/empty")
	if res.Header.Get("Access-Control-Allow-Origin") != "" {
		t.Fatal("unlisted origin allowed")
	}

	// A listed origin may send cookie-authenticated writes.
	tt.Client.LoginAs(tt.CreateUser("ada@example.com", "correct horse"))
	tt.Client.Header.Set("Origin", "https://app.example")
	tt.Client.Post("/api/me/touch", map[string]string{}).AssertStatus(http.StatusNoContent)
}
