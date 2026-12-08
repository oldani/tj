package api

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"net/http"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"
)

type jsonItem struct {
	Qty int `json:"qty" binding:"gte=1"`
}

type jsonInput struct {
	Title    string            `json:"title"    binding:"required"`
	Age      int               `json:"age"`
	Ratio    *float64          `json:"ratio"`
	Admin    bool              `json:"admin"`
	ID       uuid.UUID         `json:"id"`
	OwnerID  *uuid.UUID        `json:"ownerId"`
	At       time.Time         `json:"at"`
	Tags     []string          `json:"tags"`
	Items    []jsonItem        `json:"items"    binding:"dive"`
	Meta     map[string]string `json:"meta"`
	Any      any               `json:"any"`
	Data     []byte            `json:"data"`
	Quoted   int               `json:"quoted"`
	Nullable *int              `json:"nullable"`
}

func bindJSON(t *testing.T, body string, in any) (int, failBody) {
	t.Helper()
	w := bindRequest(t, "application/json", []byte(body), in)
	var fb failBody
	if w.Code != http.StatusOK {
		if err := json.Unmarshal(w.Body.Bytes(), &fb); err != nil {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
	}
	return w.Code, fb
}

func TestBindJSONCollectsEveryTypeError(t *testing.T) {
	var in jsonInput
	code, body := bindJSON(t, `{
		"title": 42,
		"age": "x",
		"ratio": true,
		"admin": "yes",
		"id": "nope",
		"ownerId": 7,
		"at": "yesterday",
		"tags": ["ok", 1],
		"items": [{"qty": 1}, {"qty": "two"}, {"qty": 0}],
		"meta": [],
		"any": {"free": true},
		"data": "aGk=",
		"quoted": "12",
		"nullable": null
	}`, &in)
	want := map[string][]string{
		"title":       {"The title field must be a string."},
		"age":         {"The age field must be an integer."},
		"ratio":       {"The ratio field must be a number."},
		"admin":       {"The admin field must be true or false."},
		"id":          {"The id field must be a valid UUID."},
		"ownerId":     {"The owner id field must be a valid UUID."},
		"at":          {"The at field must be a valid RFC 3339 date and time."},
		"tags.1":      {"The tags.1 field must be a string."},
		"items.1.qty": {"The items.1.qty field must be an integer."},
		"items.2.qty": {"The items.2.qty field must be greater than or equal to 1."},
		"meta":        {"The meta field must be an object."},
		"quoted":      {"The quoted field must be an integer."},
	}
	if code != http.StatusUnprocessableEntity || !reflect.DeepEqual(body.Errors, want) {
		t.Fatalf("%d %v", code, body.Errors)
	}
	if body.Message != "The title field must be a string. (and 11 more errors)" {
		t.Errorf("message = %q", body.Message)
	}
	if string(in.Data) != "hi" || in.Items[0].Qty != 1 || in.Tags[0] != "ok" {
		t.Errorf("valid fields not decoded: %+v", in)
	}
}

func TestBindJSONStructuralErrorsAre400(t *testing.T) {
	for _, body := range []string{`[1]`, `"x"`, `{"title": `, `nope`, ``} {
		var in jsonInput
		if code, _ := bindJSON(t, body, &in); code != http.StatusBadRequest {
			t.Errorf("%q: %d", body, code)
		}
	}
}

type labelledInput struct {
	Email        string `json:"email"        binding:"required,email" label:"email address"`
	StartsOn     string `json:"startsOn"     label:"arrival date"`
	EndsOn       string `json:"endsOn"       binding:"nefield=StartsOn" label:"departure date"`
	Confirmation string `json:"confirmation" binding:"eqfield=EndsOn"`
	Count        int    `json:"count"        label:"ticket count"`
	Lines        []struct {
		Note string `json:"note" binding:"required" label:"line note"`
	} `json:"lines" binding:"dive"`
}

func TestLabels(t *testing.T) {
	var in labelledInput
	code, body := bindJSON(t, `{"email":"x","startsOn":"a","endsOn":"a","count":"many","lines":[{}]}`, &in)
	want := map[string][]string{
		"email":        {"The email address field must be a valid email address."},
		"endsOn":       {"The departure date field and arrival date must be different."},
		"confirmation": {"The confirmation field must match departure date."},
		"count":        {"The ticket count field must be an integer."},
		"lines.0.note": {"The line note field is required."},
	}
	if code != http.StatusUnprocessableEntity || !reflect.DeepEqual(body.Errors, want) {
		t.Fatalf("%d %v", code, body.Errors)
	}
}

type compatItem struct {
	SKU string `json:"sku"`
	Qty uint8  `json:"qty"`
}

type compatInput struct {
	Bytes  [2]byte                `json:"bytes"`
	Blob   []byte                 `json:"blob"`
	Big    int64                  `json:"big"`
	Float  float32                `json:"float"`
	Ptr    *int                   `json:"ptr"`
	PtrPtr **string               `json:"ptrPtr"`
	ID     uuid.UUID              `json:"id"`
	At     time.Time              `json:"at"`
	Opt    Optional[int]          `json:"opt"`
	Items  []compatItem           `json:"items"`
	Fixed  [2]compatItem          `json:"fixed"`
	Map    map[string][]int       `json:"map"`
	Any    any                    `json:"any"`
	Raw    jsontext.Value         `json:"raw"`
	Nested map[string]*compatItem `json:"nested"`
}

func TestBindJSONMatchesStandardDecoding(t *testing.T) {
	for _, doc := range []string{
		`{}`,
		`{"bytes":"aGk=","blob":"aGVsbG8=","big":9007199254740993,"float":1.5,"ptr":7,"ptrPtr":"x"}`,
		`{"id":"01937b4e-0000-7000-8000-000000000000","at":"2024-02-29T09:30:00-05:00","opt":3}`,
		`{"items":[{"sku":"A","qty":255}],"fixed":[{"sku":"B"},{"qty":2}],"map":{"a":[1,2]},"any":{"x":[1,"y",null]}}`,
		`{"raw":{"keep":[1,2]},"nested":{"a":{"qty":1},"b":null},"ptr":null}`,
	} {
		var want, got compatInput
		if err := json.Unmarshal([]byte(doc), &want); err != nil {
			t.Fatalf("%s: standard: %v", doc, err)
		}
		if code, body := bindJSON(t, doc, &got); code != http.StatusOK {
			t.Fatalf("%s: %d %v", doc, code, body.Errors)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s:\n got  %+v\n want %+v", doc, got, want)
		}
	}
}

func TestBindJSONCollectsPastOverflow(t *testing.T) {
	var in struct {
		N     int        `json:"n"`
		Small uint8      `json:"small"`
		Frac  int        `json:"frac"`
		S     string     `json:"s"`
		Items []jsonItem `json:"items"`
	}
	code, body := bindJSON(t, `{"n":1e400,"small":256,"frac":1.5,"s":5,"items":[{"qty":-1e999}]}`, &in)
	want := map[string][]string{
		"n":           {"The n field must be an integer."},
		"small":       {"The small field must be an integer."},
		"frac":        {"The frac field must be an integer."},
		"s":           {"The s field must be a string."},
		"items.0.qty": {"The items.0.qty field must be an integer."},
	}
	if code != http.StatusUnprocessableEntity || !reflect.DeepEqual(body.Errors, want) {
		t.Fatalf("%d %v", code, body.Errors)
	}
}

func TestBindJSONKeepsValueOptions(t *testing.T) {
	var in struct {
		Count int    `json:"count,string"`
		Name  string `json:"name"`
	}
	if code, body := bindJSON(t, `{"count":"12","name":"x"}`, &in); code != http.StatusOK || in.Count != 12 {
		t.Fatalf("%d %v %+v", code, body.Errors, in)
	}
	code, body := bindJSON(t, `{"count":"x","name":5}`, &in)
	if code != http.StatusUnprocessableEntity || len(body.Errors) != 1 {
		t.Fatalf("%d %v", code, body.Errors)
	}
}
