package tj

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/oldani/tj/api"
)

// spa serves the built frontend from memory. ETags are content hashes
// computed at boot; precompressed .br/.gz siblings are served when the client
// accepts them.
type spa struct {
	files map[string]*asset
}

type asset struct {
	ctype     string
	immutable bool
	variants  []variant // identity first
}

type variant struct {
	encoding string // "", "br" or "gzip"
	data     []byte
	etag     string
}

func newSPA(fsys fs.FS) (*spa, error) {
	s := &spa{files: map[string]*asset{}}
	if fsys == nil {
		return s, nil
	}
	err := fs.WalkDir(fsys, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || path.Base(name) == ".gitkeep" {
			return err
		}
		if strings.HasSuffix(name, ".br") || strings.HasSuffix(name, ".gz") {
			return nil
		}
		data, err := fs.ReadFile(fsys, name)
		if err != nil {
			return err
		}
		ctype := mime.TypeByExtension(path.Ext(name))
		if ctype == "" {
			ctype = http.DetectContentType(data)
		}
		a := &asset{
			ctype:     ctype,
			immutable: strings.HasPrefix(name, "assets/"),
			variants:  []variant{{data: data, etag: etag(data, "")}},
		}
		for _, enc := range []struct{ ext, name string }{{".br", "br"}, {".gz", "gzip"}} {
			if b, err := fs.ReadFile(fsys, name+enc.ext); err == nil {
				a.variants = append(a.variants, variant{encoding: enc.name, data: b, etag: etag(b, enc.name)})
			}
		}
		s.files[name] = a
		return nil
	})
	return s, err
}

func etag(data []byte, enc string) string {
	sum := sha256.Sum256(data)
	tag := hex.EncodeToString(sum[:8])
	if enc != "" {
		tag += "-" + enc
	}
	return `"` + tag + `"`
}

func (s *spa) serve(c *gin.Context) {
	p := c.Request.URL.Path
	if p == "/api" || strings.HasPrefix(p, "/api/") {
		api.Abort(http.StatusNotFound).Render(c)
		return
	}
	get := c.Request.Method == http.MethodGet || c.Request.Method == http.MethodHead
	name := strings.TrimPrefix(path.Clean("/"+p), "/")
	if a, ok := s.files[name]; ok && get {
		a.serve(c)
		return
	}
	if get && path.Ext(name) == "" && strings.Contains(c.GetHeader("Accept"), "text/html") {
		if index, ok := s.files["index.html"]; ok {
			index.serve(c)
			return
		}
		c.Header("Cache-Control", "no-cache")
		c.Data(http.StatusOK, "text/html; charset=utf-8", notBuilt)
		return
	}
	c.Header("Cache-Control", "no-cache")
	c.String(http.StatusNotFound, "404 page not found")
}

func (a *asset) serve(c *gin.Context) {
	v := a.variants[0]
	if len(a.variants) > 1 {
		c.Header("Vary", "Accept-Encoding")
		accepted := acceptedEncodings(c.GetHeader("Accept-Encoding"))
		for _, alt := range a.variants[1:] {
			if accepted[alt.encoding] {
				v = alt
				break
			}
		}
	}
	h := c.Writer.Header()
	h.Set("Content-Type", a.ctype)
	h.Set("ETag", v.etag)
	if v.encoding != "" {
		h.Set("Content-Encoding", v.encoding)
	}
	if a.immutable {
		h.Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		h.Set("Cache-Control", "no-cache")
	}
	http.ServeContent(c.Writer, c.Request, "", time.Time{}, bytes.NewReader(v.data))
}

// acceptedEncodings parses Accept-Encoding, honoring q=0.
func acceptedEncodings(header string) map[string]bool {
	out := map[string]bool{}
	for part := range strings.SplitSeq(header, ",") {
		name, params, _ := strings.Cut(strings.TrimSpace(part), ";")
		q := strings.ReplaceAll(strings.TrimSpace(params), " ", "")
		if q == "q=0" || q == "q=0.0" || q == "q=0.00" || q == "q=0.000" {
			continue
		}
		out[strings.ToLower(strings.TrimSpace(name))] = true
	}
	return out
}

var notBuilt = []byte(`<!doctype html>
<html lang="en">
<meta charset="utf-8">
<title>Frontend not built</title>
<body>
<h1>Frontend not built</h1>
<p>This binary was compiled without a frontend build.</p>
<p>In development, open the Vite dev server at <a href="http://localhost:5173">localhost:5173</a>.
To ship the frontend inside the binary, run <code>tj build</code>.</p>
</body>
</html>
`)
