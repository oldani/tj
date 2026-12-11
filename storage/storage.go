package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/oldani/tj/internal/core"
)

var (
	ErrNotFound = errors.New("storage: not found")

	ErrTooLarge = errors.New("storage: file too large")

	ErrInvalidKey = errors.New("storage: invalid key")
)

type Disk interface {
	Put(ctx context.Context, key string, r io.Reader) error
	Get(ctx context.Context, key string) (io.ReadCloser, error)
	Delete(ctx context.Context, key string) error
	Exists(ctx context.Context, key string) (bool, error)
	URL(ctx context.Context, key string, ttl time.Duration, o URLOption) (string, error)
}

type URLOption struct {
	Name string
}

func DownloadAs(name string) URLOption { return URLOption{Name: name} }

func Open(ctx context.Context, s *core.Settings) (Disk, error) {
	switch s.Storage {
	case "", "local":
		return newLocal(s)
	case "s3":
		return newS3(ctx, s)
	default:
		return nil, fmt.Errorf("STORAGE: unknown driver %q (want local or s3)", s.Storage)
	}
}

func From(ctx context.Context) Disk {
	d, _ := core.Disk(ctx).(Disk)
	if d == nil {
		panic("tj: no storage disk on the context")
	}
	return d
}

func Put(ctx context.Context, key string, r io.Reader) error {
	if err := checkKey(key); err != nil {
		return err
	}
	return From(ctx).Put(ctx, key, r)
}

func Get(ctx context.Context, key string) (io.ReadCloser, error) {
	if err := checkKey(key); err != nil {
		return nil, err
	}
	return From(ctx).Get(ctx, key)
}

func Delete(ctx context.Context, key string) error {
	if err := checkKey(key); err != nil {
		return err
	}
	return From(ctx).Delete(ctx, key)
}

func Exists(ctx context.Context, key string) (bool, error) {
	if err := checkKey(key); err != nil {
		return false, err
	}
	return From(ctx).Exists(ctx, key)
}

func URL(ctx context.Context, key string, ttl time.Duration, opts ...URLOption) (string, error) {
	if err := checkKey(key); err != nil {
		return "", err
	}
	var o URLOption
	for _, opt := range opts {
		if opt.Name != "" {
			o.Name = opt.Name
		}
	}
	return From(ctx).URL(ctx, key, ttl, o)
}

func attachment(name string) string {
	return mime.FormatMediaType("attachment", map[string]string{"filename": name})
}

func Serve(w http.ResponseWriter, r *http.Request, key, name string) error {
	ctx := r.Context()
	if err := checkKey(key); err != nil {
		return err
	}
	var rc io.ReadCloser
	var err error
	if b, ok := From(ctx).(*bucket); ok {
		rc, err = b.open(ctx, key, singleRange(r))
		if errors.Is(err, errUnsatisfiable) {
			w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
			return nil
		}
	} else {
		rc, err = From(ctx).Get(ctx, key)
	}
	if err != nil {
		return err
	}
	defer rc.Close()

	h := w.Header()
	if name != "" {
		h.Set("Content-Disposition", attachment(name))
	}
	h.Set("Content-Type", contentType(key, name))
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox")
	h.Set("Cache-Control", "private, no-cache")

	status := http.StatusOK
	switch f := rc.(type) {
	case *object:
		h.Set("Accept-Ranges", "bytes")
		if !f.mod.IsZero() {
			h.Set("Last-Modified", f.mod.UTC().Format(http.TimeFormat))
		}
		if f.size >= 0 {
			h.Set("Content-Length", strconv.FormatInt(f.size, 10))
		}
		if f.contentRange != "" {
			h.Set("Content-Range", f.contentRange)
			status = http.StatusPartialContent
		}
	case io.ReadSeeker:
		var mod time.Time
		if st, ok := rc.(interface{ Stat() (fs.FileInfo, error) }); ok {
			if fi, err := st.Stat(); err == nil {
				mod = fi.ModTime()
			}
		}
		http.ServeContent(w, r, "", mod, f)
		return nil
	}
	w.WriteHeader(status)
	if r.Method != http.MethodHead {
		_, _ = io.Copy(w, rc)
	}
	return nil
}

func singleRange(r *http.Request) string {
	rng := r.Header.Get("Range")
	if !strings.HasPrefix(rng, "bytes=") || strings.Contains(rng, ",") || r.Header.Get("If-Range") != "" {
		return ""
	}
	return rng
}

func checkKey(key string) error {
	if !fs.ValidPath(key) || key == "." {
		return fmt.Errorf("%w: %q", ErrInvalidKey, key)
	}
	return nil
}
