package tjtest

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"math/big"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/oldani/tj/auth"
)

type Client struct {
	t      *T
	http   *http.Client
	bearer string

	Header http.Header
}

func (t *T) NewClient() *Client {
	jar, _ := cookiejar.New(nil)
	return &Client{
		t:      t,
		http:   &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		Header: http.Header{},
	}
}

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

func (c *Client) WithToken(userID uuid.UUID) *Client {
	c.t.Helper()
	tokens, err := auth.IssueTokens(c.t.Ctx, userID)
	if err != nil {
		c.t.Fatalf("tjtest: issue tokens: %v", err)
	}
	c.bearer = tokens.AccessToken
	return c
}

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
	res, err := c.http.Do(c.newRequest(c.t.Context(), method, path, r, "application/json", ctype))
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

func (c *Client) newRequest(ctx context.Context, method, path string, body io.Reader, accept, ctype string) *http.Request {
	c.t.Helper()
	req, err := http.NewRequestWithContext(ctx, method, c.t.URL+path, body)
	if err != nil {
		c.t.Fatalf("tjtest: %v", err)
	}
	req.Header.Set("Accept", accept)
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	if c.bearer != "" {
		req.Header.Set("Authorization", "Bearer "+c.bearer)
	}
	for k, v := range c.Header {
		req.Header[k] = v
	}
	return req
}

type Response struct {
	*http.Response
	Body []byte
	t    *testing.T
}

func (r *Response) AssertStatus(status int) *Response {
	r.t.Helper()
	if r.StatusCode != status {
		r.t.Fatalf("%s %s: status %d, want %d\n%s", r.Request.Method, r.Request.URL.Path, r.StatusCode, status, r.Body)
	}
	return r
}

func (r *Response) JSON(v any) {
	r.t.Helper()
	if err := json.Unmarshal(r.Body, v); err != nil {
		r.t.Fatalf("tjtest: decode %s: %v\n%s", r.Request.URL.Path, err, r.Body)
	}
}

func (r *Response) Map() map[string]any {
	r.t.Helper()
	var m map[string]any
	r.JSON(&m)
	return m
}

func (r *Response) errors() map[string][]string {
	r.t.Helper()
	var body struct {
		Errors map[string][]string `json:"errors"`
	}
	if err := json.Unmarshal(r.Body, &body); err != nil {
		r.t.Fatalf("%s %s: decode errors: %v\n%s", r.Request.Method, r.Request.URL.Path, err, r.Body)
	}
	return body.Errors
}

func (r *Response) AssertInvalid(fields ...string) *Response {
	r.t.Helper()
	errs := r.errors()
	if errs == nil {
		r.t.Fatalf("%s %s: status %d with no validation errors\n%s", r.Request.Method, r.Request.URL.Path, r.StatusCode, r.Body)
	}
	for _, f := range fields {
		if len(errs[f]) == 0 {
			r.t.Errorf("%s %s: no errors for %q; errors: %v", r.Request.Method, r.Request.URL.Path, f, errs)
		}
	}
	if r.t.Failed() {
		r.t.FailNow()
	}
	return r
}

func (r *Response) AssertInvalidMessage(field, substr string) *Response {
	r.t.Helper()
	msgs := r.AssertInvalid(field).errors()[field]
	if !slices.ContainsFunc(msgs, func(m string) bool { return strings.Contains(m, substr) }) {
		r.t.Fatalf("%s %s: no %q error contains %q; got %q", r.Request.Method, r.Request.URL.Path, field, substr, msgs)
	}
	return r
}

func (r *Response) AssertValid(fields ...string) *Response {
	r.t.Helper()
	if len(fields) == 0 {
		var body struct {
			Errors map[string][]string `json:"errors"`
		}
		_ = json.Unmarshal(r.Body, &body)
		if r.StatusCode == http.StatusUnprocessableEntity || body.Errors != nil {
			r.t.Fatalf("%s %s: status %d, want no validation errors\n%s", r.Request.Method, r.Request.URL.Path, r.StatusCode, r.Body)
		}
		return r
	}
	errs := r.errors()
	for _, f := range fields {
		if len(errs[f]) > 0 {
			r.t.Errorf("%s %s: unexpected errors for %q: %q", r.Request.Method, r.Request.URL.Path, f, errs[f])
		}
	}
	if r.t.Failed() {
		r.t.FailNow()
	}
	return r
}

func (r *Response) AssertJSONPath(path string, want any) *Response {
	r.t.Helper()
	got, wantJSON, err := jsonPathMatch(r.Body, path, want)
	if err != nil {
		r.t.Fatalf("%s %s: %v\n%s", r.Request.Method, r.Request.URL.Path, err, r.Body)
	}
	if got != "" {
		r.t.Fatalf("%s %s: %s = %s, want %s", r.Request.Method, r.Request.URL.Path, path, got, wantJSON)
	}
	return r
}

func jsonPathMatch(body []byte, path string, want any) (mismatch, wantJSON string, err error) {
	root, err := exactJSON(body)
	if err != nil {
		return "", "", fmt.Errorf("decode body: %w", err)
	}
	got := root
	for seg := range strings.SplitSeq(path, ".") {
		switch v := got.(type) {
		case map[string]any:
			var ok bool
			if got, ok = v[seg]; !ok {
				return "", "", fmt.Errorf("no %q in body", path)
			}
		case []any:
			i, err := strconv.Atoi(seg)
			if err != nil || i < 0 || i >= len(v) {
				return "", "", fmt.Errorf("no %q in body", path)
			}
			got = v[i]
		default:
			return "", "", fmt.Errorf("no %q in body", path)
		}
	}
	data, err := json.Marshal(want)
	if err != nil {
		return "", "", fmt.Errorf("encode %v: %w", want, err)
	}
	norm, err := exactJSON(data)
	if err != nil {
		return "", "", err
	}
	if exactEqual(got, norm) {
		return "", string(data), nil
	}
	gotJSON, _ := json.Marshal(got)
	return string(gotJSON), string(data), nil
}

func exactJSON(data []byte) (any, error) {
	dec := jsontext.NewDecoder(bytes.NewReader(data))
	v, err := readExact(dec)
	if err != nil {
		return nil, err
	}
	if _, err := dec.ReadToken(); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("trailing data after JSON value")
	}
	return v, nil
}

type exactNumber struct {
	raw string
	rat *big.Rat
}

func (n exactNumber) MarshalJSON() ([]byte, error) { return []byte(n.raw), nil }

func readExact(dec *jsontext.Decoder) (any, error) {
	tok, err := dec.ReadToken()
	if err != nil {
		return nil, err
	}
	switch tok.Kind() {
	case '{':
		m := map[string]any{}
		for dec.PeekKind() != '}' {
			name, err := dec.ReadToken()
			if err != nil {
				return nil, err
			}
			if m[name.String()], err = readExact(dec); err != nil {
				return nil, err
			}
		}
		_, err := dec.ReadToken()
		return m, err
	case '[':
		list := []any{}
		for dec.PeekKind() != ']' {
			v, err := readExact(dec)
			if err != nil {
				return nil, err
			}
			list = append(list, v)
		}
		_, err := dec.ReadToken()
		return list, err
	case '"':
		return tok.String(), nil
	case '0':
		rat, ok := new(big.Rat).SetString(tok.String())
		if !ok {
			return nil, fmt.Errorf("bad number %s", tok.String())
		}
		return exactNumber{tok.String(), rat}, nil
	case 't', 'f':
		return tok.Bool(), nil
	}
	return nil, nil
}

func exactEqual(a, b any) bool {
	switch a := a.(type) {
	case map[string]any:
		b, ok := b.(map[string]any)
		if !ok || len(a) != len(b) {
			return false
		}
		for k, v := range a {
			if w, ok := b[k]; !ok || !exactEqual(v, w) {
				return false
			}
		}
		return true
	case []any:
		b, ok := b.([]any)
		return ok && slices.EqualFunc(a, b, exactEqual)
	case exactNumber:
		b, ok := b.(exactNumber)
		return ok && a.rat.Cmp(b.rat) == 0
	}
	return a == b
}

type Multipart struct {
	fields map[string]string
	files  []file
}

type file struct {
	field, name string
	data        []byte
}

func Form() *Multipart { return &Multipart{fields: map[string]string{}} }

func (m *Multipart) Field(name, value string) *Multipart { m.fields[name] = value; return m }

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
