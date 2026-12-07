// Package api is tj's handler layer. It is meant to be dot-imported:
//
//	func ShowPost(c *gin.Context) Response {
//		post, err := db.FindPost(c, c.Param("id"))
//		if err != nil {
//			return Error(err)
//		}
//		return OK(post)
//	}
package api

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

// Handler handles a request and returns its response. Returning nil means the
// handler already wrote the response itself (streaming, SSE).
type Handler func(c *gin.Context) Response

// Router registers [Handler]s on a gin router group.
type Router struct{ g *gin.RouterGroup }

// NewRouter wraps a gin router group.
func NewRouter(g *gin.RouterGroup) *Router { return &Router{g: g} }

// Gin returns the underlying group, for raw gin handlers.
func (r *Router) Gin() *gin.RouterGroup { return r.g }

// Group creates a sub-router with a path prefix and middleware.
func (r *Router) Group(path string, middleware ...gin.HandlerFunc) *Router {
	return &Router{g: r.g.Group(path, middleware...)}
}

// Use adds middleware to the router.
func (r *Router) Use(middleware ...gin.HandlerFunc) *Router {
	r.g.Use(middleware...)
	return r
}

func (r *Router) GET(path string, h Handler)    { r.Handle(http.MethodGet, path, h) }
func (r *Router) POST(path string, h Handler)   { r.Handle(http.MethodPost, path, h) }
func (r *Router) PUT(path string, h Handler)    { r.Handle(http.MethodPut, path, h) }
func (r *Router) PATCH(path string, h Handler)  { r.Handle(http.MethodPatch, path, h) }
func (r *Router) DELETE(path string, h Handler) { r.Handle(http.MethodDelete, path, h) }

// Handle registers h for method and path.
func (r *Router) Handle(method, path string, h Handler) {
	r.g.Handle(method, path, Wrap(h))
}

// Wrap turns a Handler into a gin handler.
func Wrap(h Handler) gin.HandlerFunc {
	return func(c *gin.Context) {
		if res := h(c); res != nil {
			res.Render(c)
		}
	}
}
