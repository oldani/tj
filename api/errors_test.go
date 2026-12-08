package api

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"

	"github.com/oldani/tj/internal/core"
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
		{"errorf", Errorf(http.StatusConflict, "Ticket #%d is already resolved.", 4), 409, "Ticket #4 is already resolved."},
		{"http error", &HTTPError{Status: http.StatusServiceUnavailable, Err: errors.New("search down")}, 503, "Service Unavailable"},
		{"http error message", &HTTPError{Status: http.StatusTooManyRequests, Message: "Slow down."}, 429, "Slow down."},
		{"errors", fmt.Errorf("inviting: %w", Errors{"email": {"That email is already invited."}}), 422, "That email is already invited."},
	} {
		if got := StatusOf(tc.err); got != tc.status {
			t.Errorf("%s: StatusOf = %d, want %d", tc.name, got, tc.status)
		}
		if got := PublicMessage(tc.err); got != tc.msg {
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
		{&HTTPError{Status: 503}, "Service Unavailable"},
		{&HTTPError{Status: 503, Err: cause}, "connection refused"},
		{&HTTPError{Status: 503, Message: "Back soon.", Err: cause}, "Back soon.: connection refused"},
		{Errorf(503, "search: %w", cause), "search: connection refused"},
	} {
		if got := tc.err.Error(); got != tc.want {
			t.Errorf("Error() = %q, want %q", got, tc.want)
		}
	}
	if !errors.Is(Errorf(503, "search: %w", cause), cause) {
		t.Error("Errorf lost its %w cause")
	}
}

func render(t *testing.T, ctx context.Context, res Response) (*httptest.ResponseRecorder, string) {
	t.Helper()
	var buf bytes.Buffer
	w := httptest.NewRecorder()
	c, engine := gin.CreateTestContext(w)
	engine.ContextWithFallback = true
	logger := slog.New(slog.NewTextHandler(&buf, nil))
	c.Request = httptest.NewRequestWithContext(core.WithLogger(ctx, logger), http.MethodPost, "/orders", nil)
	res.Render(c)
	c.Writer.WriteHeaderNow()
	return w, buf.String()
}

func TestErrorReportsOnlyFailures(t *testing.T) {
	cause := errors.New("connection refused")
	for _, tc := range []struct {
		err    error
		report bool
	}{
		{fmt.Errorf("charging order 9: %w", cause), true},
		{&HTTPError{Status: 503, Err: cause}, true},
		{Errorf(503, "search: %w", cause), true},
		{outageError{}, true},
		{&HTTPError{Status: 503, Message: "Back soon."}, false},
		{Errorf(503, "Back soon."), false},
		{pgx.ErrNoRows, false},
		{&declinedError{"x"}, false},
	} {
		_, logs := render(t, context.Background(), Error(tc.err))
		if got := strings.Contains(logs, "server error"); got != tc.report {
			t.Errorf("%v: reported = %v, want %v\n%s", tc.err, got, tc.report, logs)
		}
	}
}

func TestErrorLogsTypeAndLocation(t *testing.T) {
	_, logs := render(t, context.Background(), Error(fmt.Errorf("loading post 7: %w", &HTTPError{Status: 503, Err: outageError{}})))
	if !strings.Contains(logs, "type=api.outageError") {
		t.Errorf("type missing:\n%s", logs)
	}
	if !strings.Contains(logs, "location=") || !strings.Contains(logs, "errors_test.go:") {
		t.Errorf("location missing:\n%s", logs)
	}
	if !strings.Contains(logs, "method=POST path=/orders") {
		t.Errorf("request missing:\n%s", logs)
	}
}

func TestErrorBodies(t *testing.T) {
	w, _ := render(t, context.Background(), Error(&HTTPError{
		Status:  http.StatusTooManyRequests,
		Message: "Try again shortly.",
		Header:  http.Header{"retry-after": {"60"}},
	}))
	if w.Code != 429 || w.Body.String() != `{"message":"Try again shortly."}` || w.Header().Get("Retry-After") != "60" {
		t.Errorf("429: %d %s %v", w.Code, w.Body, w.Header())
	}

	w, _ = render(t, context.Background(), Error(fmt.Errorf("inviting: %w", Errors{"email": {"Taken."}})))
	if w.Code != 422 || w.Body.String() != `{"message":"Taken.","errors":{"email":["Taken."]}}` {
		t.Errorf("422: %d %s", w.Code, w.Body)
	}

	w, _ = render(t, context.Background(), Error(fmt.Errorf("charging: %w", &declinedError{"insufficient funds"})))
	if w.Code != 402 || w.Body.String() != `{"message":"The card was declined: insufficient funds"}` {
		t.Errorf("402: %d %s", w.Code, w.Body)
	}
}

func TestCanceledRequestIsNotAFailure(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	w, logs := render(t, ctx, Error(fmt.Errorf("query: %w", context.Canceled)))
	if w.Code != StatusClientClosedRequest || w.Body.Len() != 0 || logs != "" {
		t.Errorf("canceled: %d %q logs=%q", w.Code, w.Body, logs)
	}

	w, logs = render(t, context.Background(), Error(context.Canceled))
	if w.Code != 500 || logs == "" {
		t.Errorf("canceled without a canceled request: %d logs=%q", w.Code, logs)
	}
}
