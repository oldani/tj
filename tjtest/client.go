package tjtest

import (
	"bytes"
	"encoding/json/v2"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"testing"

	"github.com/google/uuid"

	"github.com/oldani/tj/auth"
)

// Client is an HTTP client for the test server. It keeps cookies, sends
// bodies as JSON and fails the test on transport errors.
type Client struct {
	t      *T
	http   *http.Client
	bearer string
	// Header is sent with every request.
	Header http.Header
}

// NewClient returns a fresh client (no cookies, no token).
func (t *T) NewClient() *Client {
	jar, _ := cookiejar.New(nil)
	return &Client{
		t:      t,
		http:   &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		Header: http.Header{},
	}
}

// LoginAs starts a cookie session for userID, as auth.Login would.
func (c *Client) LoginAs(userID uuid.UUID) *Client {
	c.t.Helper()
	token, err := auth.NewSession(c.t.Ctx, userID)
	if err != nil {
		c.t.Fatalf("tjtest: login: %v", err)
	}
	u, _ := url.Parse(c.t.URL)
	c.http.Jar.SetCookies(u, []*http.Cookie{{Name: auth.CookieName, Value: token, Path: "/", Secure: true, HttpOnly: true}})
	return c
}

// WithToken authenticates requests with a fresh access token for userID.
func (c *Client) WithToken(userID uuid.UUID) *Client {
	c.t.Helper()
	tokens, err := auth.IssueTokens(c.t.Ctx, userID)
	if err != nil {
		c.t.Fatalf("tjtest: issue tokens: %v", err)
	}
	c.bearer = tokens.AccessToken
	return c
}

// Cookie returns the value of a cookie the client holds, or "".
func (c *Client) Cookie(name string) string {
	u, _ := url.Parse(c.t.URL)
	for _, ck := range c.http.Jar.Cookies(u) {
		if ck.Name == name {
			return ck.Value
		}
	}
	return ""
}

func (c *Client) Get(path string) *Response             { return c.Do(http.MethodGet, path, nil) }
func (c *Client) Post(path string, body any) *Response  { return c.Do(http.MethodPost, path, body) }
func (c *Client) Put(path string, body any) *Response   { return c.Do(http.MethodPut, path, body) }
func (c *Client) Patch(path string, body any) *Response { return c.Do(http.MethodPatch, path, body) }

func (c *Client) Delete(path string) *Response { return c.Do(http.MethodDelete, path, nil) }

// Do sends a request. A non-nil body is encoded as JSON, unless it is a
// []byte or io.Reader (sent as is) or a *Multipart.
func (c *Client) Do(method, path string, body any) *Response {
	c.t.Helper()
	var r io.Reader
	ctype := ""
	switch b := body.(type) {
	case nil:
	case []byte:
		r = bytes.NewReader(b)
	case io.Reader:
		r = b
	case *Multipart:
		r, ctype = b.encode(c.t.T)
	default:
		data, err := json.Marshal(b)
		if err != nil {
			c.t.Fatalf("tjtest: encode body: %v", err)
		}
		r, ctype = bytes.NewReader(data), "application/json"
	}
	req, err := http.NewRequestWithContext(c.t.Context(), method, c.t.URL+path, r)
	if err != nil {
		c.t.Fatalf("tjtest: %v", err)
	}
	req.Header.Set("Accept", "application/json")
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	if c.bearer != "" {
		req.Header.Set("Authorization", "Bearer "+c.bearer)
	}
	for k, v := range c.Header {
		req.Header[k] = v
	}
	res, err := c.http.Do(req)
	if err != nil {
		c.t.Fatalf("tjtest: %s %s: %v", method, path, err)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	if err != nil {
		c.t.Fatalf("tjtest: read body: %v", err)
	}
	return &Response{Response: res, Body: data, t: c.t.T}
}

// Response is a fully read response.
type Response struct {
	*http.Response
	Body []byte
	t    *testing.T
}

// AssertStatus fails the test when the status differs, printing the body.
func (r *Response) AssertStatus(status int) *Response {
	r.t.Helper()
	if r.StatusCode != status {
		r.t.Fatalf("%s %s: status %d, want %d\n%s", r.Request.Method, r.Request.URL.Path, r.StatusCode, status, r.Body)
	}
	return r
}

// JSON decodes the body into v.
func (r *Response) JSON(v any) {
	r.t.Helper()
	if err := json.Unmarshal(r.Body, v); err != nil {
		r.t.Fatalf("tjtest: decode %s: %v\n%s", r.Request.URL.Path, err, r.Body)
	}
}

// Map decodes a JSON object body.
func (r *Response) Map() map[string]any {
	r.t.Helper()
	var m map[string]any
	r.JSON(&m)
	return m
}

// Multipart is a multipart/form-data body.
type Multipart struct {
	fields map[string]string
	files  []file
}

type file struct {
	field, name string
	data        []byte
}

// Form starts a multipart body.
func Form() *Multipart { return &Multipart{fields: map[string]string{}} }

// Field adds a form field.
func (m *Multipart) Field(name, value string) *Multipart { m.fields[name] = value; return m }

// File adds a file.
func (m *Multipart) File(field, filename string, data []byte) *Multipart {
	m.files = append(m.files, file{field, filename, data})
	return m
}

func (m *Multipart) encode(t *testing.T) (io.Reader, string) {
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	for k, v := range m.fields {
		if err := w.WriteField(k, v); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range m.files {
		fw, err := w.CreateFormFile(f.field, f.name)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = fw.Write(f.data)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return &buf, w.FormDataContentType()
}
