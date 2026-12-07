package api

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestFailMessage(t *testing.T) {
	for _, tc := range []struct {
		errs Errors
		want string
	}{
		{Errors{"b": {"B."}, "a": {"A."}}, "A. (and 1 more error)"},
		{Errors{"a": {"A.", "A2."}, "b": {"B."}}, "A. (and 2 more errors)"},
		{Errors{"a": {"A."}}, "A."},
		{Errors{}, "The given data was invalid."},
	} {
		if got := tc.errs.body(nil).Message; got != tc.want {
			t.Errorf("%v: message = %q, want %q", tc.errs, got, tc.want)
		}
	}
}

func TestPaths(t *testing.T) {
	if got := fieldPath("createPost.items[1].qty"); got != "items.1.qty" {
		t.Errorf("fieldPath = %q", got)
	}
	if got := pointerPath("/author/na~1me"); got != "author.na/me" {
		t.Errorf("pointerPath = %q", got)
	}
	if got := attribute("passwordConfirmation"); got != "password confirmation" {
		t.Errorf("attribute = %q", got)
	}
	if got := humanizeParam("FirstName LastName"); got != "first name, last name" {
		t.Errorf("humanizeParam = %q", got)
	}
}

func TestUnencodableJSONIs500(t *testing.T) {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/", nil)
	OK(map[string]any{"ch": make(chan int)}).Render(c)
	if w.Code != http.StatusInternalServerError || w.Body.String() != `{"message":"Server error."}` {
		t.Fatalf("got %d %q", w.Code, w.Body.String())
	}
}
