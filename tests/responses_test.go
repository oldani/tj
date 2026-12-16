package tests

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/oldani/tj/api"
)

type declinedError struct{ Reason string }

func (e *declinedError) Error() string   { return "The card was declined: " + e.Reason }
func (e *declinedError) StatusCode() int { return http.StatusPaymentRequired }

type outageError struct{}

func (outageError) Error() string   { return "billing db at 10.0.0.3 is down" }
func (outageError) StatusCode() int { return http.StatusServiceUnavailable }

func TestStatusAndPublicMessage(t *testing.T) {
	declined := &declinedError{"insufficient funds"}
	for _, tc := range []struct {
		name   string
		err    error
		status int
		msg    string
	}{
		{"plain", errors.New("db down"), 500, "Server error."},
		{"no rows", fmt.Errorf("loading post 7: %w", pgx.ErrNoRows), 404, "Not Found"},
		{"own status", declined, 402, "The card was declined: insufficient funds"},
		{"own status wrapped", fmt.Errorf("charging order 9: %w", declined), 402, "The card was declined: insufficient funds"},
		{"own 5xx hidden", outageError{}, 503, "Server error."},
		{"errorf", api.Errorf(http.StatusConflict, "Ticket #%d is already resolved.", 4), 409, "Ticket #4 is already resolved."},
		{"http error", &api.HTTPError{Status: http.StatusServiceUnavailable, Err: errors.New("search down")}, 503, "Service Unavailable"},
		{"http error message", &api.HTTPError{Status: http.StatusTooManyRequests, Message: "Slow down."}, 429, "Slow down."},
		{"errors", fmt.Errorf("inviting: %w", api.Errors{"email": {"That email is already invited."}}), 422, "That email is already invited."},
	} {
		if got := api.StatusOf(tc.err); got != tc.status {
			t.Errorf("%s: StatusOf = %d, want %d", tc.name, got, tc.status)
		}
		if got := api.PublicMessage(tc.err); got != tc.msg {
			t.Errorf("%s: PublicMessage = %q, want %q", tc.name, got, tc.msg)
		}
	}
}

func TestHTTPErrorText(t *testing.T) {
	cause := errors.New("connection refused")
	for _, tc := range []struct {
		err  error
		want string
	}{
		{&api.HTTPError{Status: 503}, "Service Unavailable"},
		{&api.HTTPError{Status: 503, Err: cause}, "connection refused"},
		{&api.HTTPError{Status: 503, Message: "Back soon.", Err: cause}, "Back soon.: connection refused"},
		{api.Errorf(503, "search: %w", cause), "search: connection refused"},
	} {
		if got := tc.err.Error(); got != tc.want {
			t.Errorf("Error() = %q, want %q", got, tc.want)
		}
	}
	if !errors.Is(api.Errorf(503, "search: %w", cause), cause) {
		t.Error("Errorf lost its %w cause")
	}
	if errors.Is(api.Errorf(503, "search: %v", cause), cause) {
		t.Error("Errorf wrapped a cause formatted with v")
	}
}

func TestErrorsMessage(t *testing.T) {
	for _, tc := range []struct {
		errs api.Errors
		want string
	}{
		{api.Errors{"b": {"B."}, "a": {"A."}}, "A. (and 1 more error)"},
		{api.Errors{"a": {"A.", "A2."}, "b": {"B."}}, "A. (and 2 more errors)"},
		{api.Errors{"a": {"A."}}, "A."},
		{api.Errors{}, "The given data was invalid."},
	} {
		if got := tc.errs.Error(); got != tc.want {
			t.Errorf("%v: message = %q, want %q", tc.errs, got, tc.want)
		}
	}
}

func TestErrorReportsOnlyFailures(t *testing.T) {
	cause := errors.New("connection refused")
	for _, tc := range []struct {
		err    error
		report bool
	}{
		{fmt.Errorf("charging order 9: %w", cause), true},
		{&api.HTTPError{Status: 503, Err: cause}, true},
		{api.Errorf(503, "search: %w", cause), true},
		{outageError{}, true},
		{&api.HTTPError{Status: 503, Message: "Back soon."}, false},
		{api.Errorf(503, "Back soon."), false},
		{pgx.ErrNoRows, false},
		{&declinedError{"x"}, false},
	} {
		_, logs := respond(t, t.Context(), api.Error(tc.err))
		if got := reported(logs); got != tc.report {
			t.Errorf("%v: reported = %v, want %v\n%s", tc.err, got, tc.report, logs)
		}
	}
}

func reported(logs string) bool {
	for line := range strings.SplitSeq(logs, "\n") {
		if strings.Contains(line, "level=ERROR") && strings.Contains(line, " err=") {
			return true
		}
	}
	return false
}

func TestErrorLogsTypeAndLocation(t *testing.T) {
	_, logs := respond(t, t.Context(), api.Error(fmt.Errorf("loading post 7: %w", &api.HTTPError{Status: 503, Err: outageError{}})))
	for _, want := range []string{"type=tests.outageError", "location=", "responses_test.go:", "method=POST path=/orders"} {
		if !strings.Contains(logs, want) {
			t.Errorf("%s missing:\n%s", want, logs)
		}
	}
}

func TestErrorBodies(t *testing.T) {
	w, _ := respond(t, t.Context(), api.Error(&api.HTTPError{
		Status:  http.StatusTooManyRequests,
		Message: "Try again shortly.",
		Header:  http.Header{"retry-after": {"60"}},
	}))
	if w.Code != 429 || w.Body.String() != `{"message":"Try again shortly."}` || w.Header().Get("Retry-After") != "60" {
		t.Errorf("429: %d %s %v", w.Code, w.Body, w.Header())
	}

	w, _ = respond(t, t.Context(), api.Error(fmt.Errorf("inviting: %w", api.Errors{"email": {"Taken."}})))
	if w.Code != 422 || w.Body.String() != `{"message":"Taken.","errors":{"email":["Taken."]}}` {
		t.Errorf("422: %d %s", w.Code, w.Body)
	}
}

func TestCanceledRequestIsNotAFailure(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	w, logs := respond(t, ctx, api.Error(fmt.Errorf("query: %w", context.Canceled)))
	if w.Code != api.StatusClientClosedRequest || w.Body.Len() != 0 || reported(logs) {
		t.Errorf("canceled: %d %q logs=%q", w.Code, w.Body, logs)
	}

	w, logs = respond(t, t.Context(), api.Error(context.Canceled))
	if w.Code != 500 || !reported(logs) {
		t.Errorf("canceled without a canceled request: %d logs=%q", w.Code, logs)
	}
}

func TestUnencodableJSONIs500(t *testing.T) {
	w, logs := respond(t, t.Context(), api.OK(map[string]any{"ch": make(chan int)}))
	if w.Code != http.StatusInternalServerError || w.Body.String() != `{"message":"Server error."}` {
		t.Fatalf("got %d %q", w.Code, w.Body.String())
	}
	if !reported(logs) {
		t.Errorf("not reported: %q", logs)
	}
}

func TestParamUUID(t *testing.T) {
	b := serveHandler(t, http.MethodGet, "/items/:id", func(c *gin.Context) api.Response {
		id, res := api.ParamUUID(c, "id")
		if res != nil {
			return res
		}
		return api.OK(map[string]uuid.UUID{"id": id})
	})
	w := b.get("/items/01937b4e-0000-7000-8000-000000000000")
	if w.Code != http.StatusOK || w.Body.String() != `{"id":"01937b4e-0000-7000-8000-000000000000"}` {
		t.Errorf("valid id: %d %s", w.Code, w.Body)
	}
	w = b.get("/items/nope")
	if w.Code != http.StatusNotFound || w.Body.String() != `{"message":"Not Found"}` {
		t.Errorf("bad id: %d %s", w.Code, w.Body)
	}
}

func TestRedirect(t *testing.T) {
	w, _ := respond(t, t.Context(), api.Redirect(http.StatusFound, "https://bucket.example/a.mp4?sig=1"))
	if w.Code != http.StatusFound || w.Header().Get("Location") != "https://bucket.example/a.mp4?sig=1" {
		t.Fatalf("got %d %q", w.Code, w.Header().Get("Location"))
	}
	mustPanic(t, "Redirect(200)", func() { api.Redirect(http.StatusOK, "/x") })
	mustPanic(t, "Redirect(304)", func() { api.Redirect(http.StatusNotModified, "/x") })
}
