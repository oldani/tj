package api

import (
	"context"
	"io"
	"mime"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/oldani/tj/internal/core"
)

type Limits struct {
	Body   int64
	Upload int64
	Files  int
}

type (
	limitsKey struct{}
	bodyKey   struct{}
)

func limitsOf(ctx context.Context) Limits {
	if l, ok := ctx.Value(limitsKey{}).(Limits); ok {
		return l
	}
	s := core.From(ctx)
	return Limits{Body: s.MaxBodySize, Upload: s.MaxUploadSize, Files: s.MaxUploadFiles}
}

const multipartOverhead = 1 << 20

func Limit(l Limits) gin.HandlerFunc {
	return func(c *gin.Context) {
		r := c.Request
		cur := limitsOf(r.Context())
		if l.Body > 0 {
			cur.Body = l.Body
		}
		if l.Upload > 0 {
			cur.Upload = l.Upload
		}
		if l.Files > 0 {
			cur.Files = l.Files
		}
		ctx := context.WithValue(r.Context(), limitsKey{}, cur)
		body, ok := ctx.Value(bodyKey{}).(io.ReadCloser)
		if !ok {
			body = r.Body
			ctx = context.WithValue(ctx, bodyKey{}, body)
		}
		c.Request = r.WithContext(ctx)
		if body != nil && body != http.NoBody {
			limit := cur.Body
			if ctype, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); ctype == "multipart/form-data" {
				limit = cur.Upload + multipartOverhead
			}
			c.Request.Body = http.MaxBytesReader(c.Writer, body, limit)
		}
		c.Next()
		if form := c.Request.MultipartForm; form != nil {
			_ = form.RemoveAll()
		}
	}
}
