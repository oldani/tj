package storage

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path"
	"strconv"
	"time"

	"github.com/oldani/tj/internal/core"
)

// SignedPath is where tj serves signed local-disk URLs.
const SignedPath = "/_tj/files/"

// local stores files under a directory. All access goes through os.Root, so
// keys can never escape it.
type local struct {
	root *os.Root
	key  []byte
}

func newLocal(s *core.Settings) (*local, error) {
	dir := s.StoragePath
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, fmt.Errorf("storage: %w", err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("storage: %w", err)
	}
	return &local{root: root, key: s.Subkey("signed urls")}, nil
}

func (l *local) Put(_ context.Context, key string, r io.Reader) error {
	if dir := path.Dir(key); dir != "." {
		if err := l.root.MkdirAll(dir, 0o750); err != nil {
			return err
		}
	}
	tmp := key + ".tmp-" + rand.Text()
	f, err := l.root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o640)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, r)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = l.root.Rename(tmp, key)
	}
	if err != nil {
		_ = l.root.Remove(tmp)
	}
	return err
}

func (l *local) Get(_ context.Context, key string) (io.ReadCloser, error) {
	f, err := l.root.Open(key)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if fi, err := f.Stat(); err == nil && fi.IsDir() {
		f.Close()
		return nil, ErrNotFound
	}
	return f, nil
}

func (l *local) Delete(_ context.Context, key string) error {
	err := l.root.Remove(key)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

func (l *local) Exists(_ context.Context, key string) (bool, error) {
	fi, err := l.root.Stat(key)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil && !fi.IsDir(), err
}

func (l *local) URL(_ context.Context, key string, ttl time.Duration) (string, error) {
	exp := strconv.FormatInt(time.Now().Add(ttl).Unix(), 10)
	q := url.Values{"expires": {exp}, "signature": {l.sign(key, exp)}}
	return SignedPath + (&url.URL{Path: key}).EscapedPath() + "?" + q.Encode(), nil
}

func (l *local) sign(key, exp string) string {
	m := hmac.New(sha256.New, l.key)
	m.Write([]byte(key + "\x00" + exp))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

// VerifyURL checks a signed local URL's key, expires and signature. It
// reports false for other drivers.
func VerifyURL(ctx context.Context, key, expires, signature string) bool {
	l, ok := From(ctx).(*local)
	if !ok {
		return false
	}
	exp, err := strconv.ParseInt(expires, 10, 64)
	if err != nil || time.Now().Unix() > exp {
		return false
	}
	return hmac.Equal([]byte(l.sign(key, expires)), []byte(signature))
}
