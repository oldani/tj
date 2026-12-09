package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"runtime"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"

	"github.com/oldani/tj/internal/core"
	"github.com/oldani/tj/pg"
	"github.com/oldani/tj/storage"
)

const serverError = "Server error."

const StatusClientClosedRequest = 499

type HTTPError struct {
	Status  int
	Message string
	Header  http.Header
	Err     error

	cause error
}

func Errorf(status int, format string, args ...any) error {
	err := fmt.Errorf(format, args...)
	e := &HTTPError{Status: status, Message: err.Error()}
	var multi interface{ Unwrap() []error }
	switch {
	case errors.Unwrap(err) != nil:
		e.cause = errors.Unwrap(err)
	case errors.As(err, &multi):
		e.cause = errors.Join(multi.Unwrap()...)
	}
	return e
}

func (e *HTTPError) Error() string {
	switch {
	case e.Message != "" && e.Err != nil:
		return e.Message + ": " + e.Err.Error()
	case e.Message != "":
		return e.Message
	case e.Err != nil:
		return e.Err.Error()
	}
	return http.StatusText(e.StatusCode())
}

func (e *HTTPError) Unwrap() error {
	if e.Err != nil {
		return e.Err
	}
	return e.cause
}

func (e *HTTPError) StatusCode() int {
	if e.Status == 0 {
		return http.StatusInternalServerError
	}
	return e.Status
}

func (e *HTTPError) PublicMessage() string {
	if e.Message != "" {
		return e.Message
	}
	return http.StatusText(e.StatusCode())
}

func (e Errors) Error() string { return e.body(nil).Message }

func (e Errors) StatusCode() int { return http.StatusUnprocessableEntity }

func (e Errors) PublicMessage() string { return e.Error() }

type statusError interface {
	error
	StatusCode() int
}

type publicMessager interface{ PublicMessage() string }

func StatusOf(err error) int {
	if sc, ok := errors.AsType[statusError](err); ok {
		return sc.StatusCode()
	}
	var tooLarge *http.MaxBytesError
	switch {
	case errors.Is(err, pgx.ErrNoRows), errors.Is(err, storage.ErrNotFound):
		return http.StatusNotFound
	case pg.IsUniqueViolation(err):
		return http.StatusConflict
	case errors.Is(err, storage.ErrTooLarge), errors.As(err, &tooLarge):
		return http.StatusRequestEntityTooLarge
	}
	return http.StatusInternalServerError
}

func PublicMessage(err error) string {
	status := StatusOf(err)
	if sc, ok := errors.AsType[statusError](err); ok {
		if pm, ok := sc.(publicMessager); ok {
			return pm.PublicMessage()
		}
		if status < 500 {
			return sc.Error()
		}
	}
	if status < 500 {
		return http.StatusText(status)
	}
	return serverError
}

func Error(err error) Response {
	if err == nil {
		err = errors.New("api.Error called with a nil error")
	}
	at := ""
	if reportable(err) {
		at = location()
	}
	return errorAt(err, at)
}

func errorAt(err error, at string) Response {
	return ResponseFunc(func(c *gin.Context) {
		_ = c.Error(err)
		if errors.Is(err, context.Canceled) && c.Request.Context().Err() != nil {
			c.Status(StatusClientClosedRequest)
			return
		}
		if reportable(err) {
			core.Logger(c).ErrorContext(c, "server error", "err", err, "type", errorType(err), "location", at,
				"method", c.Request.Method, "path", c.Request.URL.Path)
		}
		sc, _ := errors.AsType[statusError](err)
		switch e := sc.(type) {
		case Errors:
			writeJSON(c, http.StatusUnprocessableEntity, e.body(nil))
			return
		case *HTTPError:
			h := c.Writer.Header()
			for k, vs := range e.Header {
				h.Del(k)
				for _, v := range vs {
					h.Add(k, v)
				}
			}
		}
		writeJSON(c, StatusOf(err), message{PublicMessage(err)})
	})
}

func reportable(err error) bool {
	if StatusOf(err) < 500 {
		return false
	}
	sc, _ := errors.AsType[statusError](err)
	he, ok := sc.(*HTTPError)
	return !ok || he.Unwrap() != nil
}

func errorType(err error) string {
	for {
		next := errors.Unwrap(err)
		if next == nil {
			return fmt.Sprintf("%T", err)
		}
		if t := fmt.Sprintf("%T", err); t != "*fmt.wrapError" && t != "*api.HTTPError" {
			return t
		}
		err = next
	}
}

const apiPackage = "github.com/oldani/tj/api."

func location() string {
	var pcs [32]uintptr
	frames := runtime.CallersFrames(pcs[:runtime.Callers(3, pcs[:])])
	for {
		f, more := frames.Next()
		if f.File != "" && (!strings.HasPrefix(f.Function, apiPackage) || strings.HasSuffix(f.File, "_test.go")) {
			return fmt.Sprintf("%s:%d", f.File, f.Line)
		}
		if !more {
			return ""
		}
	}
}
