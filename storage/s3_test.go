package storage

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/oldani/tj/internal/core"
)

type fakeS3 struct {
	mu     sync.Mutex
	data   map[string][]byte
	ctype  map[string]string
	disp   map[string]string
	ranges []string
}

func (f *fakeS3) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	key := strings.TrimPrefix(r.URL.Path, "/bucket/")
	switch r.Method {
	case http.MethodPut:
		body, _ := io.ReadAll(r.Body)
		f.data[key], f.ctype[key], f.disp[key] = body, r.Header.Get("Content-Type"), r.Header.Get("Content-Disposition")
	case http.MethodGet:
		f.ranges = append(f.ranges, r.Header.Get("Range"))
		data, ok := f.data[key]
		switch {
		case key == "m/broken.mp4":
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = io.WriteString(w, `<Error><Code>InternalError</Code></Error>`)
			return
		case key == "m/chunked.mp4":
			_, _ = w.Write([]byte("01234"))
			w.(http.Flusher).Flush()
			_, _ = w.Write([]byte("56789"))
			return
		case !ok:
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `<Error><Code>NoSuchKey</Code></Error>`)
			return
		}
		w.Header().Set("ETag", `"v1"`)
		http.ServeContent(w, r, "", time.Unix(1_700_000_000, 0), bytes.NewReader(data))
	}
}

func newFakeBucket(t *testing.T) (*bucket, *fakeS3, context.Context) {
	t.Helper()
	f := &fakeS3{data: map[string][]byte{}, ctype: map[string]string{}, disp: map[string]string{}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	b, err := newS3(t.Context(), &core.Settings{S3: core.S3{
		Endpoint: srv.URL, Bucket: "bucket", AccessKey: "k", SecretKey: "s",
	}})
	if err != nil {
		t.Fatal(err)
	}
	return b, f, core.WithDisk(t.Context(), b)
}

func TestS3PutSetsContentType(t *testing.T) {
	b, f, ctx := newFakeBucket(t)
	for key, want := range map[string][2]string{
		"m/voice.ogg": {"audio/ogg", ""},
		"m/clip.aac":  {"audio/aac", ""},
		"m/v.3gp":     {"video/3gpp", ""},
		"m/blob":      {"application/octet-stream", "attachment"},
		"m/page.html": {"text/html; charset=utf-8", "attachment"},
		"m/logo.svg":  {"image/svg+xml", "attachment"},
	} {
		if err := b.Put(ctx, key, strings.NewReader("x")); err != nil {
			t.Fatal(err)
		}
		if got := [2]string{f.ctype[key], f.disp[key]}; got != want {
			t.Errorf("%s: Content-Type, Content-Disposition = %q, want %q", key, got, want)
		}
	}
}

func serve(t *testing.T, ctx context.Context, key string, header ...string) (*httptest.ResponseRecorder, error) {
	t.Helper()
	r := httptest.NewRequestWithContext(ctx, http.MethodGet, "/", nil)
	for i := 0; i+1 < len(header); i += 2 {
		r.Header.Set(header[i], header[i+1])
	}
	w := httptest.NewRecorder()
	return w, Serve(w, r, key, "")
}

func TestS3ServeRange(t *testing.T) {
	b, f, ctx := newFakeBucket(t)
	if err := b.Put(ctx, "m/clip.mp4", strings.NewReader("0123456789")); err != nil {
		t.Fatal(err)
	}

	w, err := serve(t, ctx, "m/clip.mp4", "Range", "bytes=4-6")
	if err != nil {
		t.Fatal(err)
	}
	if w.Code != http.StatusPartialContent || w.Body.String() != "456" {
		t.Fatalf("got %d %q", w.Code, w.Body)
	}
	h := w.Header()
	if h.Get("Content-Range") != "bytes 4-6/10" || h.Get("Content-Length") != "3" || h.Get("Content-Type") != "video/mp4" {
		t.Errorf("headers = %v", h)
	}
	if h.Get("Last-Modified") == "" || h.Get("Accept-Ranges") != "bytes" {
		t.Errorf("headers = %v", h)
	}
	if f.ranges[len(f.ranges)-1] != "bytes=4-6" || len(f.ranges) != 1 {
		t.Errorf("S3 GETs = %q", f.ranges)
	}

	for _, header := range [][]string{nil, {"Range", "bytes=0-1,4-5"}, {"Range", "bytes=4-6", "If-Range", `"old"`}} {
		f.ranges = nil
		w, err = serve(t, ctx, "m/clip.mp4", header...)
		if err != nil {
			t.Fatal(err)
		}
		if w.Code != http.StatusOK || w.Body.String() != "0123456789" || w.Header().Get("Content-Length") != "10" {
			t.Errorf("%v: %d %q %v", header, w.Code, w.Body, w.Header())
		}
		if len(f.ranges) != 1 || f.ranges[0] != "" {
			t.Errorf("%v: S3 GETs = %q", header, f.ranges)
		}
	}

	w, err = serve(t, ctx, "m/clip.mp4", "Range", "bytes=50-")
	if err != nil || w.Code != http.StatusRequestedRangeNotSatisfiable {
		t.Errorf("unsatisfiable: %d, %v", w.Code, err)
	}
}

func TestS3ServeUpstreamFailure(t *testing.T) {
	_, _, ctx := newFakeBucket(t)
	w, err := serve(t, ctx, "m/broken.mp4", "Range", "bytes=4-6")
	if err == nil {
		t.Fatal("Serve hid the S3 error")
	}
	if len(w.Header()) != 0 || w.Body.Len() != 0 {
		t.Fatalf("Serve wrote %v %q before failing", w.Header(), w.Body)
	}
}

func TestS3ServeUnknownLength(t *testing.T) {
	_, _, ctx := newFakeBucket(t)
	w, err := serve(t, ctx, "m/chunked.mp4")
	if err != nil {
		t.Fatal(err)
	}
	if w.Code != http.StatusOK || w.Body.String() != "0123456789" || w.Header().Get("Content-Length") != "" {
		t.Fatalf("got %d %q %v", w.Code, w.Body, w.Header())
	}
}

func TestS3PresignedURL(t *testing.T) {
	_, _, ctx := newFakeBucket(t)
	raw, err := URL(ctx, "m/voice.opus", time.Minute, DownloadAs("Nota de voz.opus"))
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(raw)
	q := u.Query()
	if got := q.Get("response-content-type"); got != "audio/ogg" {
		t.Errorf("response-content-type = %q", got)
	}
	if got := q.Get("response-content-disposition"); got != `attachment; filename="Nota de voz.opus"` {
		t.Errorf("response-content-disposition = %q", got)
	}

	raw, _ = URL(ctx, "m/clip.mp4", time.Minute)
	if q := mustQuery(t, raw); q.Get("response-content-type") != "video/mp4" || q.Has("response-content-disposition") {
		t.Errorf("media URL = %s", raw)
	}
	for _, key := range []string{"m/page.html", "m/logo.svg", "m/blob"} {
		raw, _ = URL(ctx, key, time.Minute)
		if q := mustQuery(t, raw); q.Get("response-content-disposition") != "attachment" {
			t.Errorf("%s: URL = %s, want an attachment", key, raw)
		}
	}
}

func mustQuery(t *testing.T, raw string) url.Values {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u.Query()
}

func TestTypeAndExtension(t *testing.T) {
	for name, want := range map[string]string{
		"a.aac": "audio/aac", "a.AMR": "audio/amr", "a.mp4": "video/mp4", "a.mp3": "audio/mpeg",
		"a.m4a": "audio/mp4", "a.mov": "video/quicktime", "a.opus": "audio/ogg", "a.webm": "video/webm", "a.png": "image/png", "noext": "application/octet-stream",
	} {
		if got := TypeFor(name); got != want {
			t.Errorf("TypeFor(%q) = %q, want %q", name, got, want)
		}
	}
	if got := TypeFor("a.docx"); !strings.Contains(got, "wordprocessingml") {
		t.Errorf("TypeFor(docx) = %q", got)
	}
	for ctype, want := range map[string]string{
		"audio/ogg; codecs=opus": "ogg", "image/jpeg": "jpg", "video/3gpp": "3gp", "AUDIO/AAC": "aac",
		"application/vnd.openxmlformats-officedocument.wordprocessingml.document": "docx",
		"x/unknown": "", "": "",
	} {
		if got := ExtensionFor(ctype); got != want {
			t.Errorf("ExtensionFor(%q) = %q, want %q", ctype, got, want)
		}
	}
}
