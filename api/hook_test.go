package api

import (
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
)

type booking struct {
	Kind   string `json:"kind"   binding:"required,oneof=http ping"`
	Target string `json:"target" binding:"required"`
	calls  int
}

func (b *booking) Validate(c *gin.Context, errs Errors) error {
	b.calls++
	switch b.Target {
	case "boom":
		return errors.New("db down")
	case "gone":
		return pgx.ErrNoRows
	case "invited":
		errs.Add("kind", "Pick another kind.")
		return fmt.Errorf("checking invites: %w", Errors{"target": {"That target is already invited."}})
	}
	if b.Kind == "http" && b.Target[0] != 'h' {
		errs.Add("target", "The target must be a URL for HTTP monitors.")
	}
	if b.Target == "taken" {
		errs.Add("target", "The target has already been taken.")
		errs.Add("kind", "Pick another kind.")
	}
	return nil
}

func TestValidateHook(t *testing.T) {
	var in booking
	code, body := bindJSON(t, `{"kind":"smtp","target":"x"}`, &in)
	if code != http.StatusUnprocessableEntity || in.calls != 0 || len(body.Errors) != 1 {
		t.Fatalf("hook ran before tags passed: %d %v calls=%d", code, body.Errors, in.calls)
	}

	in = booking{}
	code, body = bindJSON(t, `{"kind":"http","target":"taken"}`, &in)
	want := map[string][]string{
		"kind":   {"Pick another kind."},
		"target": {"The target must be a URL for HTTP monitors.", "The target has already been taken."},
	}
	if code != http.StatusUnprocessableEntity || !reflect.DeepEqual(body.Errors, want) || in.calls != 1 {
		t.Fatalf("%d %v", code, body.Errors)
	}
	if body.Message != "Pick another kind. (and 2 more errors)" {
		t.Errorf("message = %q", body.Message)
	}

	in = booking{}
	code, body = bindJSON(t, `{"kind":"http","target":"invited"}`, &in)
	want = map[string][]string{"kind": {"Pick another kind."}, "target": {"That target is already invited."}}
	if code != http.StatusUnprocessableEntity || !reflect.DeepEqual(body.Errors, want) {
		t.Fatalf("returned Errors: %d %v", code, body.Errors)
	}

	for target, status := range map[string]int{"boom": 500, "gone": 404, "https://ok": 200} {
		in = booking{}
		if code, _ := bindJSON(t, `{"kind":"http","target":"`+target+`"}`, &in); code != status {
			t.Errorf("%s: %d, want %d", target, code, status)
		}
	}
}

func TestValidateHookInQueryIs400(t *testing.T) {
	var in booking
	w := bindQuery(t, "kind=http&target=x", &in)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "must be a URL") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}
