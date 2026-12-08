package api

import (
	"encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

type productFilters struct {
	Q        string   `json:"q"`
	Page     int      `json:"page"     binding:"min=1"`
	Status   string   `json:"status"   binding:"omitempty,oneof=active archived"`
	MaxPrice *float64 `json:"maxPrice" binding:"omitempty,gte=0"`
	Tags     []string `json:"tags"     binding:"max=3,dive,max=10"`
}

type oauthCallback struct {
	Code  string `json:"code"  binding:"required"`
	State string `json:"state" binding:"required,len=8"`
	Next  string `json:"next"  binding:"omitempty,startswith=/"`
}

func bindQuery(t *testing.T, query string, in any) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/?"+query, strings.NewReader("q=body"))
	c.Request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if res := BindQuery(c, in); res != nil {
		res.Render(c)
	}
	return w
}

func TestBindQuery(t *testing.T) {
	f := productFilters{Page: 1}
	w := bindQuery(t, "q=+shoes+&page=3&status=archived&maxPrice=50.5&tags=a&tags=b", &f)
	want := productFilters{Q: "shoes", Page: 3, Status: "archived", MaxPrice: ptr(50.5), Tags: []string{"a", "b"}}
	if w.Code != http.StatusOK || !reflect.DeepEqual(f, want) {
		t.Fatalf("%d %s %+v", w.Code, w.Body, f)
	}
}

func TestBindQueryDropsBadOptionalParams(t *testing.T) {
	for _, query := range []string{
		"",
		"q=&page=",
		"status=deleted&page=abc",
		"page=0&maxPrice=-1",
		"maxPrice=cheap&tags=a&tags=b&tags=c&tags=d",
		"tags=" + strings.Repeat("x", 11),
	} {
		f := productFilters{Page: 1, Tags: []string{"default"}}
		w := bindQuery(t, query, &f)
		want := productFilters{Page: 1, Tags: []string{"default"}}
		if w.Code != http.StatusOK || !reflect.DeepEqual(f, want) {
			t.Errorf("%q: %d %s %+v", query, w.Code, w.Body, f)
		}
	}
}

func TestBindQueryRequiredIs400(t *testing.T) {
	var cb oauthCallback
	w := bindQuery(t, "state=short&next=nope", &cb)
	var body failBody
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	want := map[string][]string{
		"code":  {"The code field is required."},
		"state": {"The state field must be 8 characters."},
	}
	if w.Code != http.StatusBadRequest || !reflect.DeepEqual(body.Errors, want) {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if cb.Next != "" {
		t.Errorf("next = %q, want dropped", cb.Next)
	}

	cb = oauthCallback{}
	w = bindQuery(t, "code=abc&state=12345678", &cb)
	if w.Code != http.StatusOK || cb.Code != "abc" {
		t.Fatalf("%d %s %+v", w.Code, w.Body, cb)
	}
}

func TestBindQueryNeverWritesThroughDefaults(t *testing.T) {
	price := 10.0
	f := productFilters{Page: 1, MaxPrice: &price}
	if w := bindQuery(t, "maxPrice=-1", &f); w.Code != http.StatusOK || f.MaxPrice != &price || price != 10 {
		t.Fatalf("%d maxPrice=%v default=%v", w.Code, *f.MaxPrice, price)
	}
	f = productFilters{Page: 1, MaxPrice: &price}
	if w := bindQuery(t, "maxPrice=20", &f); w.Code != http.StatusOK || *f.MaxPrice != 20 || price != 10 {
		t.Fatalf("%d maxPrice=%v default=%v", w.Code, *f.MaxPrice, price)
	}

	var in struct {
		Q    *string  `json:"q"`
		Tags []string `json:"tags"`
	}
	q, tags := " keep ", []string{" a "}
	in.Q, in.Tags = &q, tags
	if w := bindQuery(t, "", &in); w.Code != http.StatusOK || *in.Q != " keep " || tags[0] != " a " {
		t.Fatalf("%d defaults normalized in place: %q %q", w.Code, *in.Q, tags)
	}
}

type priceRange struct {
	Min int `json:"min" binding:"gte=0"`
	Max int `json:"max" binding:"gtefield=Min"`
}

func TestBindQueryCrossFieldRulesSeeFinalValues(t *testing.T) {
	r := priceRange{Min: 10, Max: 100}
	if w := bindQuery(t, "max=5", &r); w.Code != http.StatusOK || r != (priceRange{Min: 10, Max: 100}) {
		t.Fatalf("%d %+v", w.Code, r)
	}
	r = priceRange{Min: 10, Max: 100}
	if w := bindQuery(t, "min=50&max=60", &r); w.Code != http.StatusOK || r != (priceRange{Min: 50, Max: 60}) {
		t.Fatalf("%d %+v", w.Code, r)
	}
	r = priceRange{Min: 10, Max: 100}
	if w := bindQuery(t, "min=500", &r); w.Code != http.StatusOK || r != (priceRange{Min: 10, Max: 100}) {
		t.Fatalf("%d %+v", w.Code, r)
	}
}

func TestBindQueryRequiredFailureLeavesInputUntouched(t *testing.T) {
	cb := oauthCallback{Next: "/home"}
	if w := bindQuery(t, "next=/other", &cb); w.Code != http.StatusBadRequest || cb.Next != "/home" {
		t.Fatalf("%d %+v", w.Code, cb)
	}
}
