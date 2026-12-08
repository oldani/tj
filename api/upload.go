package api

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"

	"github.com/google/uuid"

	"github.com/oldani/tj/internal/core"
	"github.com/oldani/tj/storage"
)

type Upload struct {
	Name string `json:"name"`
	Size int64  `json:"size"`

	header *multipart.FileHeader
	sniff  *sniffed
}

type sniffed struct {
	once  sync.Once
	ctype string
}

func newUpload(fh *multipart.FileHeader) *Upload {
	return &Upload{Name: path.Base(fh.Filename), Size: fh.Size, header: fh, sniff: &sniffed{}}
}

var errNotFile = errors.New("api: an Upload can only be bound from a multipart file")

func (u *Upload) UnmarshalJSONFrom(*jsontext.Decoder) error { return errNotFile }

func (u *Upload) Open() (multipart.File, error) {
	if u.header == nil {
		return nil, errNotFile
	}
	return u.header.Open()
}

func (u *Upload) ContentType() string {
	if u.sniff == nil {
		return "application/octet-stream"
	}
	u.sniff.once.Do(func() {
		u.sniff.ctype = "application/octet-stream"
		f, err := u.Open()
		if err != nil {
			return
		}
		defer f.Close()
		buf := make([]byte, 512)
		n, _ := io.ReadFull(f, buf)
		if mt, _, err := mime.ParseMediaType(http.DetectContentType(buf[:n])); err == nil {
			u.sniff.ctype = mt
		}
	})
	return u.sniff.ctype
}

var extensions = map[string]string{
	"image/jpeg":                   "jpg",
	"image/png":                    "png",
	"image/gif":                    "gif",
	"image/webp":                   "webp",
	"image/bmp":                    "bmp",
	"image/x-icon":                 "ico",
	"image/avif":                   "avif",
	"application/pdf":              "pdf",
	"application/zip":              "zip",
	"application/x-gzip":           "gz",
	"application/x-rar-compressed": "rar",
	"application/wasm":             "wasm",
	"application/ogg":              "ogg",
	"audio/mpeg":                   "mp3",
	"audio/wave":                   "wav",
	"audio/aiff":                   "aiff",
	"audio/basic":                  "au",
	"audio/midi":                   "mid",
	"video/mp4":                    "mp4",
	"video/webm":                   "webm",
	"video/avi":                    "avi",
	"font/ttf":                     "ttf",
	"font/otf":                     "otf",
	"font/woff":                    "woff",
	"font/woff2":                   "woff2",
	"text/plain":                   "txt",
	"text/html":                    "html",
	"text/xml":                     "xml",
}

func (u *Upload) Extension() string { return extensions[u.ContentType()] }

func (u *Upload) Store(ctx context.Context, dir string) (string, error) {
	name := uuid.Must(uuid.NewV7()).String()
	if ext := u.Extension(); ext != "" {
		name += "." + ext
	}
	key := path.Join(dir, name)
	return key, u.StoreAs(ctx, key)
}

func (u *Upload) StoreAs(ctx context.Context, key string) error {
	if u.Size > core.From(ctx).MaxUploadSize {
		return storage.ErrTooLarge
	}
	f, err := u.Open()
	if err != nil {
		return err
	}
	defer f.Close()
	return storage.Put(ctx, key, f)
}

var imageTypes = map[string]bool{
	"image/jpeg": true, "image/png": true, "image/gif": true, "image/webp": true, "image/bmp": true,
}

func uploadOf(v any) (*Upload, bool) {
	switch u := v.(type) {
	case Upload:
		return &u, true
	case *Upload:
		return u, u != nil
	}
	return nil, false
}

func isImage(v any) bool {
	u, ok := uploadOf(v)
	return ok && imageTypes[u.ContentType()]
}

func hasMime(v any, param string) bool {
	u, ok := uploadOf(v)
	if !ok {
		return false
	}
	ctype, ext := u.ContentType(), u.Extension()
	for _, want := range strings.Fields(param) {
		want = strings.ToLower(want)
		switch {
		case want == ext, want == "jpeg" && ext == "jpg", want == ctype:
			return true
		case strings.HasSuffix(want, "/*") && strings.HasPrefix(ctype, strings.TrimSuffix(want, "*")):
			return true
		}
	}
	return false
}

func parseSize(s string) int64 {
	s = strings.ToUpper(strings.TrimSpace(s))
	units := []struct {
		suffix string
		mult   int64
	}{{"GB", 1 << 30}, {"MB", 1 << 20}, {"KB", 1 << 10}, {"B", 1}}
	for _, u := range units {
		if num, ok := strings.CutSuffix(s, u.suffix); ok {
			n, err := strconv.ParseFloat(strings.TrimSpace(num), 64)
			if err != nil || n < 0 {
				break
			}
			return int64(n * float64(u.mult))
		}
	}
	panic("api: invalid file size " + strconv.Quote(s) + " (want a number with B, KB, MB or GB)")
}

func uploadSize(v any) (int64, bool) {
	u, ok := uploadOf(v)
	if !ok {
		return 0, false
	}
	return u.Size, true
}
