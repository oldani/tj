package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"mime/multipart"
	"net/http"
	"path"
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
	URL(ctx context.Context, key string, ttl time.Duration) (string, error)
}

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

func PutFile(ctx context.Context, key string, fh *multipart.FileHeader) error {
	if fh.Size > core.From(ctx).MaxUploadSize {
		return ErrTooLarge
	}
	f, err := fh.Open()
	if err != nil {
		return err
	}
	defer f.Close()
	return Put(ctx, key, f)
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

func URL(ctx context.Context, key string, ttl time.Duration) (string, error) {
	if err := checkKey(key); err != nil {
		return "", err
	}
	return From(ctx).URL(ctx, key, ttl)
}

func Serve(w http.ResponseWriter, r *http.Request, key, name string) error {
	rc, err := Get(r.Context(), key)
	if err != nil {
		return err
	}
	defer rc.Close()

	h := w.Header()
	ctype := mime.TypeByExtension(path.Ext(key))
	if name != "" {
		if ctype == "" {
			ctype = mime.TypeByExtension(path.Ext(name))
		}
		h.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	}
	if ctype == "" {
		ctype = "application/octet-stream"
	}
	h.Set("Content-Type", ctype)
	// Uploaded HTML or SVG must not run scripts on the app origin.
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox")
	h.Set("Cache-Control", "private, no-cache")

	if rs, ok := rc.(io.ReadSeeker); ok {
		var mod time.Time
		if st, ok := rc.(interface{ Stat() (fs.FileInfo, error) }); ok {
			if fi, err := st.Stat(); err == nil {
				mod = fi.ModTime()
			}
		}
		http.ServeContent(w, r, "", mod, rs)
		return nil
	}
	if sz, ok := rc.(interface{ Size() int64 }); ok && sz.Size() >= 0 {
		h.Set("Content-Length", fmt.Sprint(sz.Size()))
	}
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = io.Copy(w, rc)
	}
	return nil
}

func checkKey(key string) error {
	if !fs.ValidPath(key) || key == "." {
		return fmt.Errorf("%w: %q", ErrInvalidKey, key)
	}
	return nil
}
