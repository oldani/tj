package api

import (
	"mime"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/oldani/tj/internal/core"
)

type Limits = core.Limits

const multipartOverhead = 1 << 20

func Limit(l Limits) gin.HandlerFunc {
	return func(c *gin.Context) {
		r := c.Request
		cur := core.LimitsOf(r.Context())
		if l.Body > 0 {
			cur.Body = l.Body
		}
		if l.Upload > 0 {
			cur.Upload = l.Upload
		}
		if l.Files > 0 {
			cur.Files = l.Files
		}
		ctx := core.WithLimits(r.Context(), cur)
		body, ok := core.Body(ctx)
		if !ok {
			body = r.Body
			ctx = core.WithBody(ctx, body)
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
