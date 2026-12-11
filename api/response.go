package api

import (
	"encoding/json/v2"
	"fmt"
	"net/http"
	"slices"

	"github.com/gin-gonic/gin"

	"github.com/oldani/tj/internal/core"
	"github.com/oldani/tj/storage"
)

type Response interface {
	Render(c *gin.Context)
}

type ResponseFunc func(c *gin.Context)

func (f ResponseFunc) Render(c *gin.Context) { f(c) }

func JSON(status int, v any) Response {
	return ResponseFunc(func(c *gin.Context) { writeJSON(c, status, v) })
}

func OK(v any) Response { return JSON(http.StatusOK, v) }

func Created(v any) Response { return JSON(http.StatusCreated, v) }

func NoContent() Response {
	return ResponseFunc(func(c *gin.Context) { c.Status(http.StatusNoContent) })
}

func Abort(status int, msg ...string) Response {
	m := http.StatusText(status)
	if len(msg) > 0 {
		m = msg[0]
	}
	return JSON(status, message{m})
}

func Fail(errs Errors) Response {
	return JSON(http.StatusUnprocessableEntity, errs.body(nil))
}

func File(key string) Response { return Download(key, "") }

func Download(key, name string) Response {
	at := location()
	return ResponseFunc(func(c *gin.Context) {
		if err := storage.Serve(c.Writer, c.Request, key, name); err != nil {
			errorAt(err, at).Render(c)
		}
	})
}

func Redirect(status int, url string) Response {
	switch status {
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther,
		http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
	default:
		panic(fmt.Sprintf("api: Redirect with status %d", status))
	}
	return ResponseFunc(func(c *gin.Context) { c.Redirect(status, url) })
}

type message struct {
	Message string `json:"message"`
}

func writeJSON(c *gin.Context, status int, v any) {
	data, err := json.Marshal(v, json.Deterministic(true))
	if err != nil {
		core.Logger(c).ErrorContext(c, "encode response", "err", err)
		_ = c.Error(err)
		status, data = http.StatusInternalServerError, []byte(`{"message":"`+serverError+`"}`)
	}
	c.Header("Content-Type", "application/json; charset=utf-8")
	c.Status(status)
	if c.Request.Method != http.MethodHead {
		_, _ = c.Writer.Write(data)
	}
}

type Errors map[string][]string

func (e Errors) Add(field, msg string) { e[field] = append(e[field], msg) }

type failBody struct {
	Message string              `json:"message"`
	Errors  map[string][]string `json:"errors"`
}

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
