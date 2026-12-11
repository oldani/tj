package tj

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/oldani/tj/api"
	"github.com/oldani/tj/internal/spa"
	"github.com/oldani/tj/storage"
)

func init() { gin.SetMode(gin.ReleaseMode) }

func (i *Instance) Handler() (http.Handler, error) {
	s := i.settings
	e := gin.New()
	e.ContextWithFallback = true
	e.RemoveExtraSlash = true
	e.MaxMultipartMemory = 8 << 20
	if err := e.SetTrustedProxies(s.TrustedProxies); err != nil {
		return nil, fmt.Errorf("TRUSTED_PROXIES: %w", err)
	}

	e.GET("/health", i.health)
	e.HEAD("/health", i.health)
	e.Use(api.Limit(api.Limits{}))

	r := api.NewRouter(&e.RouterGroup)
	for _, fn := range i.app.routes {
		fn(i.Ctx, r)
	}

	e.GET(storage.SignedPath+"*key", signedFile)
	if i.app.frontend != nil {
		spa, err := spa.New(i.app.frontend)
		if err != nil {
			return nil, err
		}
		e.NoRoute(spa.Serve)
	} else {
		e.NoRoute(api.Wrap(func(*gin.Context) api.Response { return api.Abort(http.StatusNotFound) }))
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		e.ServeHTTP(w, r.WithContext(i.Attach(r.Context())))
	}), nil
}

func (i *Instance) health(c *gin.Context) {
	ctx, cancel := context.WithTimeout(c, time.Second)
	defer cancel()
	if err := i.pool.Ping(ctx); err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"status": "unavailable"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

func signedFile(c *gin.Context) {
	key := strings.TrimPrefix(c.Param("key"), "/")
	name := c.Query("name")
	if !storage.VerifyURL(c, key, c.Query("expires"), name, c.Query("signature")) {
		api.Abort(http.StatusForbidden, "Invalid or expired signature.").Render(c)
		return
	}
	api.Download(key, name).Render(c)
}
