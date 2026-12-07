// Package storage stores files by key on local disk or an S3-compatible bucket.
// The disk is chosen by the STORAGE setting and travels on the context.
//
//	if err := storage.PutFile(c, "avatars/"+id.String(), fh); err != nil { … }
//	return api.File("avatars/" + id.String())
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
	// ErrNotFound is returned when a key does not exist.
	ErrNotFound = errors.New("storage: not found")
	// ErrTooLarge is returned by PutFile when the upload exceeds MaxUploadSize.
	ErrTooLarge = errors.New("storage: file too large")
	// ErrInvalidKey is returned for keys that are not clean relative paths.
	ErrInvalidKey = errors.New("storage: invalid key")
)

// Disk is a storage driver.
type Disk interface {
	Put(ctx context.Context, key string, r io.Reader) error
	Get(ctx context.Context, key string) (io.ReadCloser, error)
	Delete(ctx context.Context, key string) error
	Exists(ctx context.Context, key string) (bool, error)
	URL(ctx context.Context, key string, ttl time.Duration) (string, error)
}

// Open returns the disk configured by the settings.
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

// From returns the disk on the context.
func From(ctx context.Context) Disk {
	d, _ := core.Disk(ctx).(Disk)
	if d == nil {
		panic("tj: no storage disk on the context")
	}
	return d
}

// Put stores r under key, replacing any existing file.
func Put(ctx context.Context, key string, r io.Reader) error {
	if err := checkKey(key); err != nil {
		return err
	}
	return From(ctx).Put(ctx, key, r)
}

// PutFile stores an uploaded file under key, enforcing MaxUploadSize.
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

// Get opens the file at key. The caller closes it.
func Get(ctx context.Context, key string) (io.ReadCloser, error) {
	if err := checkKey(key); err != nil {
		return nil, err
	}
	return From(ctx).Get(ctx, key)
}

// Delete removes key. Deleting a missing key is not an error.
func Delete(ctx context.Context, key string) error {
	if err := checkKey(key); err != nil {
		return err
	}
	return From(ctx).Delete(ctx, key)
}

// Exists reports whether key exists.
func Exists(ctx context.Context, key string) (bool, error) {
	if err := checkKey(key); err != nil {
		return false, err
	}
	return From(ctx).Exists(ctx, key)
}

// URL returns a temporary URL for key, valid for ttl.
func URL(ctx context.Context, key string, ttl time.Duration) (string, error) {
	if err := checkKey(key); err != nil {
		return "", err
	}
	return From(ctx).URL(ctx, key, ttl)
}

// Serve writes the file at key to w. With a non-empty name it is sent as a
// download. It returns ErrNotFound before writing anything if key is missing.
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
	// Stored files are user content: never let them run as part of the app.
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
