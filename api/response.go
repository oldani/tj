package api

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"

	"github.com/oldani/tj/internal/core"
	"github.com/oldani/tj/pg"
	"github.com/oldani/tj/storage"
)

// Response is what a [Handler] returns.
type Response interface {
	Render(c *gin.Context)
}

// ResponseFunc adapts a function to [Response].
type ResponseFunc func(c *gin.Context)

func (f ResponseFunc) Render(c *gin.Context) { f(c) }

// JSON responds with v encoded as JSON. Nil slices encode as [].
func JSON(status int, v any) Response {
	return ResponseFunc(func(c *gin.Context) { writeJSON(c, status, v) })
}

// OK responds 200 with v.
func OK(v any) Response { return JSON(http.StatusOK, v) }

// Created responds 201 with v.
func Created(v any) Response { return JSON(http.StatusCreated, v) }

// NoContent responds 204.
func NoContent() Response {
	return ResponseFunc(func(c *gin.Context) { c.Status(http.StatusNoContent) })
}

// Abort responds with status and {"message": msg}. The message defaults to the status text.
func Abort(status int, msg ...string) Response {
	m := http.StatusText(status)
	if len(msg) > 0 {
		m = msg[0]
	}
	return JSON(status, message{m})
}

// Fail responds 422 with validation errors.
func Fail(errs Errors) Response {
	return JSON(http.StatusUnprocessableEntity, errs.body(nil))
}

// Error maps err to a response: no rows → 404, unique violation → 409, an
// upload over the limit → 413. Anything else is logged and answered with 500.
func Error(err error) Response {
	return ResponseFunc(func(c *gin.Context) {
		var tooLarge *http.MaxBytesError
		switch {
		case errors.Is(err, pgx.ErrNoRows), errors.Is(err, storage.ErrNotFound):
			Abort(http.StatusNotFound).Render(c)
		case pg.IsUniqueViolation(err):
			Abort(http.StatusConflict).Render(c)
		case errors.Is(err, storage.ErrTooLarge), errors.As(err, &tooLarge):
			Abort(http.StatusRequestEntityTooLarge).Render(c)
		default:
			if err == nil {
				err = errors.New("api.Error called with a nil error")
			}
			if !errors.Is(err, context.Canceled) {
				Log(c).ErrorContext(c, "server error", "err", err)
			}
			_ = c.Error(err)
			writeJSON(c, http.StatusInternalServerError, message{"Server error."})
		}
	})
}

// File responds with the stored file at key, inline.
func File(key string) Response { return Download(key, "") }

// Download responds with the stored file at key as an attachment named name.
func Download(key, name string) Response {
	return ResponseFunc(func(c *gin.Context) {
		if err := storage.Serve(c.Writer, c.Request, key, name); err != nil {
			Error(err).Render(c)
		}
	})
}

// Log returns the request's logger.
func Log(c context.Context) *slog.Logger { return core.Logger(c) }

type message struct {
	Message string `json:"message"`
}

// writeJSON encodes v before committing the status, so an unencodable value
// becomes a 500 instead of an empty success. Stream from a raw handler
// (return nil) when the body should not be buffered.
func writeJSON(c *gin.Context, status int, v any) {
	data, err := json.Marshal(v, json.Deterministic(true))
	if err != nil {
		Log(c).ErrorContext(c, "encode response", "err", err)
		_ = c.Error(err)
		status, data = http.StatusInternalServerError, []byte(`{"message":"Server error."}`)
	}
	c.Header("Content-Type", "application/json; charset=utf-8")
	c.Status(status)
	if c.Request.Method != http.MethodHead {
		_, _ = c.Writer.Write(data)
	}
}

// Errors are validation errors keyed by JSON path (author.name, items.0.qty).
type Errors map[string][]string

// Add appends a message for field.
func (e Errors) Add(field, msg string) { e[field] = append(e[field], msg) }

type failBody struct {
	Message string              `json:"message"`
	Errors  map[string][]string `json:"errors"`
}

// body builds the 422 body. order lists fields in the order they were found;
// fields missing from it come after, alphabetically.
func (e Errors) body(order []string) failBody {
	total := 0
	for _, msgs := range e {
		total += len(msgs)
	}
	first := ""
	for _, f := range order {
		if len(e[f]) > 0 {
			first = e[f][0]
			break
		}
	}
	if first == "" {
		keys := make([]string, 0, len(e))
		for k, msgs := range e {
			if len(msgs) > 0 {
				keys = append(keys, k)
			}
		}
		slices.Sort(keys)
		if len(keys) > 0 {
			first = e[keys[0]][0]
		} else {
			first = "The given data was invalid."
		}
	}
	switch more := total - 1; {
	case more == 1:
		first += " (and 1 more error)"
	case more > 1:
		first += fmt.Sprintf(" (and %d more errors)", more)
	}
	return failBody{Message: first, Errors: e}
}
