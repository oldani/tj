package tests

import (
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/oldani/tj"
	"github.com/oldani/tj/storage"
	"github.com/oldani/tj/tjtest"
)

func TestStorageLocal(t *testing.T) {
	t.Parallel()
	tt := tjtest.New(t)
	c := ctx(tt)

	if err := storage.Put(c, "a/b/hello.txt", strings.NewReader("hi")); err != nil {
		t.Fatal(err)
	}
	if ok, err := storage.Exists(c, "a/b/hello.txt"); !ok || err != nil {
		t.Fatalf("exists = %v, %v", ok, err)
	}
	rc, err := storage.Get(c, "a/b/hello.txt")
	if err != nil {
		t.Fatal(err)
	}
	data, _ := io.ReadAll(rc)
	rc.Close()
	if string(data) != "hi" {
		t.Fatalf("data = %q", data)
	}
	for _, bad := range []string{"../escape", "/abs", "a/../../b", ""} {
		if err := storage.Put(c, bad, strings.NewReader("x")); !errors.Is(err, storage.ErrInvalidKey) {
			t.Errorf("key %q: %v", bad, err)
		}
	}
	if err := storage.Delete(c, "a/b/hello.txt"); err != nil {
		t.Fatal(err)
	}
	if _, err := storage.Get(c, "a/b/hello.txt"); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("get deleted = %v", err)
	}
	if err := storage.Delete(c, "a/b/hello.txt"); err != nil {
		t.Fatalf("delete missing = %v", err)
	}
}

func TestUploadServeAndSignedURL(t *testing.T) {
	t.Parallel()
	tt := tjtest.New(t)

	res := tt.Client.Post("/api/upload", tjtest.Form().File("file", "note.txt", []byte("hello file"))).
		AssertStatus(http.StatusCreated).Map()
	url := res["url"].(string)

	if body := string(tt.Client.Get("/api/files/uploads/note.txt").AssertStatus(http.StatusOK).Body); body != "hello file" {
		t.Fatalf("file body = %q", body)
	}
	dl := tt.Client.Get("/api/download/uploads/note.txt").AssertStatus(http.StatusOK)
	if cd := dl.Header.Get("Content-Disposition"); cd != `attachment; filename=report.txt` {
		t.Fatalf("Content-Disposition = %q", cd)
	}
	tt.Client.Get("/api/files/uploads/missing.txt").AssertStatus(http.StatusNotFound)

	anon := tt.NewClient()
	if body := string(anon.Get(url).AssertStatus(http.StatusOK).Body); body != "hello file" {
		t.Fatalf("signed body = %q", body)
	}
	anon.Get(strings.Replace(url, "signature=", "signature=x", 1)).AssertStatus(http.StatusForbidden)
	anon.Get(strings.Replace(url, "note.txt", "other.txt", 1)).AssertStatus(http.StatusForbidden)
}

func TestSignedURLDownloadAs(t *testing.T) {
	t.Parallel()
	tt := tjtest.New(t)
	c := ctx(tt)
	if err := storage.Put(c, "media/abc.bin", strings.NewReader("%PDF-1.4")); err != nil {
		t.Fatal(err)
	}
	url, err := storage.URL(c, "media/abc.bin", time.Minute, storage.DownloadAs("Résumé.pdf"))
	if err != nil {
		t.Fatal(err)
	}
	anon := tt.NewClient()
	res := anon.Get(url).AssertStatus(http.StatusOK)
	if cd := res.Header.Get("Content-Disposition"); cd != `attachment; filename*=utf-8''R%C3%A9sum%C3%A9.pdf` {
		t.Errorf("Content-Disposition = %q", cd)
	}
	if ct := res.Header.Get("Content-Type"); ct != "application/pdf" {
		t.Errorf("Content-Type = %q", ct)
	}
	anon.Get(strings.Replace(url, "name=R", "name=X", 1)).AssertStatus(http.StatusForbidden)
	anon.Get(regexp.MustCompile(`&?name=[^&]*`).ReplaceAllString(url, "")).AssertStatus(http.StatusForbidden)
}

func TestUploadStoreNamesBySniffedType(t *testing.T) {
	t.Parallel()
	tt := tjtest.New(t)

	png := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR")
	res := tt.Client.Post("/api/upload", tjtest.Form().Field("name", "random").File("file", "../../evil.html", png)).
		AssertStatus(http.StatusCreated).Map()
	key := res["key"].(string)
	if !strings.HasPrefix(key, "uploads/") || !strings.HasSuffix(key, ".png") || strings.Contains(key, "evil") {
		t.Fatalf("key = %q", key)
	}
	got := tt.Client.Get("/api/files/" + key).AssertStatus(http.StatusOK)
	if ct := got.Header.Get("Content-Type"); ct != "image/png" {
		t.Fatalf("Content-Type = %q", ct)
	}

	tt.Client.Post("/api/upload", tjtest.Form().Field("name", "random")).
		AssertStatus(http.StatusUnprocessableEntity).
		AssertInvalidMessage("file", "The file field is required.")
}

func TestMultipartTempFilesRemoved(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	tt := tjtest.New(t)
	big := make([]byte, 9<<20)

	tt.Client.Post("/api/upload", tjtest.Form().File("file", "ok.bin", big)).AssertStatus(http.StatusCreated)
	tt.Client.Post("/api/upload", tjtest.Form().Field("name", "random").File("other", "rejected.bin", big)).
		AssertStatus(http.StatusUnprocessableEntity)
	tt.Client.Post("/api/big/upload", tjtest.Form().File("file", "a.bin", big)).
		AssertStatus(http.StatusRequestEntityTooLarge)

	left, _ := filepath.Glob(filepath.Join(tmp, "multipart-*"))
	if len(left) > 0 {
		t.Fatalf("temp files left behind: %v", left)
	}
}

func TestRouteLimits(t *testing.T) {
	t.Parallel()
	tt := tjtest.New(t, func(s *tj.Settings) {
		s.MaxUploadSize = 1 << 20
		s.MaxUploadFiles = 2
	})
	file := make([]byte, 2<<20)
	tt.Client.Post("/api/upload", tjtest.Form().File("file", "a.bin", file)).
		AssertStatus(http.StatusRequestEntityTooLarge)
	tt.Client.Post("/api/big/upload", tjtest.Form().File("file", "a.bin", file)).
		AssertStatus(http.StatusCreated)

	three := tjtest.Form().File("file", "a.txt", []byte("a")).File("file", "b.txt", []byte("b")).File("other", "c.txt", []byte("c"))
	tt.Client.Post("/api/upload", three).AssertStatus(http.StatusRequestEntityTooLarge)
	tt.Client.Post("/api/big/upload", three).AssertStatus(http.StatusCreated)

	post := map[string]any{"title": "Hi", "author": map[string]string{"name": strings.Repeat("a", 2<<20)}}
	tt.Client.Post("/api/posts", post).AssertStatus(http.StatusRequestEntityTooLarge)
	tt.Client.Post("/api/big/posts", post).AssertStatus(http.StatusCreated)
}

func TestUploadTooLarge(t *testing.T) {
	t.Parallel()
	tt := tjtest.New(t, func(s *tj.Settings) { s.MaxUploadSize = 4 })
	tt.Client.Post("/api/upload", tjtest.Form().File("file", "big.txt", []byte("more than four bytes"))).
		AssertStatus(http.StatusRequestEntityTooLarge)
	pr, pw := io.Pipe()
	mw := multipart.NewWriter(pw)
	var written atomic.Int64
	go func() {
		fw, _ := mw.CreateFormFile("file", "huge.bin")
		chunk := make([]byte, 64<<10)
		for range 1024 {
			n, err := fw.Write(chunk)
			written.Add(int64(n))
			if err != nil {
				pw.CloseWithError(err)
				return
			}
		}
		_ = mw.Close()
		_ = pw.Close()
	}()
	tt.Client.Header.Set("Content-Type", mw.FormDataContentType())
	tt.Client.Post("/api/upload", io.Reader(pr)).AssertStatus(http.StatusRequestEntityTooLarge)
	_ = pr.Close()
	if n := written.Load(); n >= 64<<20 {
		t.Fatalf("server read the whole %d-byte upload", n)
	}
	if ok, _ := storage.Exists(ctx(tt), "uploads/huge.bin"); ok {
		t.Fatal("oversized upload stored")
	}
}

func TestServedTypesDontDependOnTheMachine(t *testing.T) {
	t.Parallel()
	tt := tjtest.New(t)
	for key, want := range map[string]string{
		"t/voice.opus": "audio/ogg",
		"t/a.aac":      "audio/aac",
		"t/a.AMR":      "audio/amr",
		"t/a.m4a":      "audio/mp4",
		"t/a.3gp":      "video/3gpp",
		"t/a.mov":      "video/quicktime",
		"t/noext":      "application/octet-stream",
	} {
		if err := storage.Put(ctx(tt), key, strings.NewReader("x")); err != nil {
			t.Fatal(err)
		}
		if ct := tt.Client.Get("/api/files/" + key).AssertStatus(http.StatusOK).Header.Get("Content-Type"); ct != want {
			t.Errorf("%s: Content-Type = %q, want %q", key, ct, want)
		}
	}

	if err := storage.Put(ctx(tt), "t/blob", strings.NewReader("x")); err != nil {
		t.Fatal(err)
	}
	if ct := tt.Client.Get("/api/download/t/blob").AssertStatus(http.StatusOK).Header.Get("Content-Type"); ct != "text/plain; charset=utf-8" {
		t.Errorf("a key without a type takes the download name's: Content-Type = %q", ct)
	}
}

func TestExtensionFor(t *testing.T) {
	t.Parallel()
	for ctype, want := range map[string]string{
		"audio/ogg; codecs=opus": "ogg",
		"image/jpeg":             "jpg",
		"video/3gpp":             "3gp",
		"AUDIO/AAC":              "aac",
		"x/unknown":              "",
		"":                       "",
	} {
		if got := storage.ExtensionFor(ctype); got != want {
			t.Errorf("ExtensionFor(%q) = %q, want %q", ctype, got, want)
		}
	}
}
