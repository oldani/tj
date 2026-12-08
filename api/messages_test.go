package api

import (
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
	}
	if code != http.StatusUnprocessableEntity || !reflect.DeepEqual(body.Errors, want) {
		t.Fatalf("%d %v", code, body.Errors)
	}
	if body.Message != "The title field must be a string. (and 10 more errors)" {
		t.Errorf("message = %q", body.Message)
	}
	if in.Quoted != 12 || string(in.Data) != "hi" || in.Items[0].Qty != 1 || in.Tags[0] != "ok" {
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
