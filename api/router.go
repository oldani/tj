package api

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

type Handler func(c *gin.Context) Response

type Router struct{ g *gin.RouterGroup }

func NewRouter(g *gin.RouterGroup) *Router { return &Router{g: g} }

func (r *Router) Gin() *gin.RouterGroup { return r.g }

func (r *Router) Group(path string, middleware ...gin.HandlerFunc) *Router {
	return &Router{g: r.g.Group(path, middleware...)}
}

func (r *Router) Use(middleware ...gin.HandlerFunc) *Router {
	r.g.Use(middleware...)
	return r
}

func (r *Router) GET(path string, h Handler)    { r.Handle(http.MethodGet, path, h) }
func (r *Router) POST(path string, h Handler)   { r.Handle(http.MethodPost, path, h) }
func (r *Router) PUT(path string, h Handler)    { r.Handle(http.MethodPut, path, h) }
func (r *Router) PATCH(path string, h Handler)  { r.Handle(http.MethodPatch, path, h) }
func (r *Router) DELETE(path string, h Handler) { r.Handle(http.MethodDelete, path, h) }

func (r *Router) Handle(method, path string, h Handler) {
	r.g.Handle(method, path, Wrap(h))
}

func Wrap(h Handler) gin.HandlerFunc {
	return func(c *gin.Context) {
		if res := h(c); res != nil {
			res.Render(c)
			c.Abort()
		}
	}
}
