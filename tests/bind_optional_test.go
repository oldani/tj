package tests

import (
	"encoding/json/v2"
	"net/http"
	"net/url"
	"reflect"
	"sync/atomic"
	"testing"

	"github.com/go-playground/validator/v10"
	"github.com/google/uuid"

	"github.com/oldani/tj/api"
)

type optAddress struct {
	City string `json:"city" binding:"required"`
}

type editProfile struct {
	Name     api.Optional[string]     `json:"name"     binding:"required,max=5" transform:"lower"`
	Bio      api.Optional[*string]    `json:"bio"      binding:"omitempty,max=10"`
	Quantity api.Optional[int]        `json:"quantity" binding:"min=1" label:"amount"`
	Owner    api.Optional[uuid.UUID]  `json:"owner"`
	Address  api.Optional[optAddress] `json:"address"`
	Tags     api.Optional[[]string]   `json:"tags"     binding:"max=2"`
}

func TestOptionalJSON(t *testing.T) {
	for _, tc := range []struct {
		body  string
		errs  map[string][]string
		check func(t *testing.T, in editProfile)
	}{
		{`{}`, nil, func(t *testing.T, in editProfile) {
			if in.Name.Set || in.Bio.Set || in.Quantity.Set || in.Address.Set {
				t.Errorf("set: %+v", in)
			}
		}},
		{`{"name":"  ADA ","quantity":3,"address":{"city":"Rome"}}`, nil, func(t *testing.T, in editProfile) {
			if v, ok := in.Name.Get(); !ok || v != "ada" || in.Quantity.Value != 3 || in.Address.Value.City != "Rome" || in.Bio.Set {
				t.Errorf("got %+v", in)
			}
		}},
		{`{"bio":null}`, nil, func(t *testing.T, in editProfile) {
			if !in.Bio.Set || in.Bio.Value != nil {
				t.Errorf("bio = %+v", in.Bio)
			}
		}},
		{`{"bio":"   "}`, nil, func(t *testing.T, in editProfile) {
			if !in.Bio.Set || in.Bio.Value != nil {
				t.Errorf("blank bio = %+v", in.Bio)
			}
		}},
		{`{"name":null}`, map[string][]string{"name": {"The name field is required."}}, nil},
		{`{"name":"  "}`, map[string][]string{"name": {"The name field is required."}}, nil},
		{`{"quantity":null}`, map[string][]string{"quantity": {"The amount field is required."}}, nil},
		{`{"quantity":0}`, map[string][]string{"quantity": {"The amount field must be at least 1."}}, nil},
		{`{"name":"toolong","bio":"far too long bio","address":{},"tags":["a","b","c"]}`, map[string][]string{
			"name":         {"The name field must not be greater than 5 characters."},
			"bio":          {"The bio field must not be greater than 10 characters."},
			"address.city": {"The address.city field is required."},
			"tags":         {"The tags field must not have more than 2 items."},
		}, nil},
		{`{"quantity":"x","owner":"nope","name":5}`, map[string][]string{
			"quantity": {"The amount field must be an integer."},
			"owner":    {"The owner field must be a valid UUID."},
			"name":     {"The name field must be a string."},
		}, nil},
	} {
		var in editProfile
		code, body := bindJSON(t, tc.body, &in)
		if tc.errs == nil {
			if code != http.StatusOK {
				t.Errorf("%s: %d %v", tc.body, code, body.Errors)
				continue
			}
			tc.check(t, in)
			continue
		}
		if code != http.StatusUnprocessableEntity || !reflect.DeepEqual(body.Errors, tc.errs) {
			t.Errorf("%s: %d %v", tc.body, code, body.Errors)
		}
	}
}

func TestOptionalForm(t *testing.T) {
	var in editProfile
	code, body := bindForm(t, url.Values{"name": {"Ada"}, "bio": {""}, "address[city]": {"Rome"}}, &in)
	if code != http.StatusOK || in.Name != api.Some("ada") || !in.Bio.Set || in.Bio.Value != nil ||
		in.Quantity.Set || in.Address != api.Some(optAddress{City: "Rome"}) || in.Owner.Set {
		t.Fatalf("%d %v %+v", code, body.Errors, in)
	}

	in = editProfile{}
	code, body = bindForm(t, url.Values{"quantity": {""}, "name": {"Ada"}}, &in)
	if code != http.StatusUnprocessableEntity || !reflect.DeepEqual(body.Errors, map[string][]string{"quantity": {"The amount field is required."}}) {
		t.Fatalf("%d %v", code, body.Errors)
	}
}

func TestOptionalMarshal(t *testing.T) {
	type out struct {
		Name api.Optional[string]  `json:"name,omitzero"`
		Bio  api.Optional[*string] `json:"bio,omitzero"`
	}
	data, err := json.Marshal(out{Name: api.Some("Ada"), Bio: api.Some[*string](nil)})
	if err != nil || string(data) != `{"name":"Ada","bio":null}` {
		t.Fatalf("%s %v", data, err)
	}
	data, _ = json.Marshal(out{})
	if string(data) != `{}` {
		t.Fatalf("%s", data)
	}
}

var countedCalls atomic.Int32

type optionalBase struct {
	Nick api.Optional[string] `json:"nick" binding:"required"`
}

type countedInput struct {
	optionalBase
	Name  api.Optional[string] `json:"name"  binding:"counted"`
	Items []struct {
		Note api.Optional[string] `json:"note" binding:"counted"`
	} `json:"items" binding:"dive"`
}

func TestOmittedOptionalSkipsRules(t *testing.T) {
	if err := api.RegisterRule("counted", func(validator.FieldLevel) bool { countedCalls.Add(1); return true }, "x"); err != nil {
		t.Fatal(err)
	}
	countedCalls.Store(0)
	var in countedInput
	if code, body := bindJSON(t, `{"items":[{}]}`, &in); code != http.StatusOK || countedCalls.Load() != 0 {
		t.Fatalf("%d %v calls=%d", code, body.Errors, countedCalls.Load())
	}
	in = countedInput{}
	code, body := bindJSON(t, `{"nick":"","name":"x","items":[{"note":"y"}]}`, &in)
	if code != http.StatusUnprocessableEntity || !reflect.DeepEqual(body.Errors, map[string][]string{"nick": {"The nick field is required."}}) {
		t.Fatalf("%d %v", code, body.Errors)
	}
	if countedCalls.Load() != 2 {
		t.Fatalf("calls = %d, want 2", countedCalls.Load())
	}
}

func TestAnonymousRootPaths(t *testing.T) {
	var in struct {
		Author struct {
			Name string `json:"name" binding:"required"`
		} `json:"author"`
	}
	if code, body := bindJSON(t, `{}`, &in); code != http.StatusUnprocessableEntity ||
		!reflect.DeepEqual(body.Errors, map[string][]string{"author.name": {"The author.name field is required."}}) {
		t.Fatalf("%d %v", code, body.Errors)
	}
}

type staleAddress struct {
	City string `json:"city"`
	Zip  string `json:"zip"`
}

type staleProfile struct {
	Bio      api.Optional[*string]      `json:"bio"`
	Quantity api.Optional[*int]         `json:"quantity"`
	Address  api.Optional[staleAddress] `json:"address"`
	Tags     api.Optional[[]string]     `json:"tags"`
}

func TestOptionalPresenceClearsPreviousValue(t *testing.T) {
	old := "old"
	in := staleProfile{Bio: api.Some(&old), Quantity: api.Some(ptr(5)), Address: api.Some(staleAddress{City: "Rome"})}
	code, body := bindForm(t, url.Values{"bio": {""}, "quantity": {""}, "address[zip]": {"x"}}, &in)
	if code != http.StatusOK || !in.Bio.Set || in.Bio.Value != nil || !in.Quantity.Set || in.Quantity.Value != nil ||
		in.Address != api.Some(staleAddress{Zip: "x"}) {
		t.Fatalf("form kept stale values: %d %v %+v", code, body.Errors, in)
	}

	in = staleProfile{Bio: api.Some(&old), Quantity: api.Some(ptr(5)), Tags: api.Some([]string{"a"})}
	code, body = bindJSON(t, `{"bio":null,"quantity":null,"tags":["b"]}`, &in)
	if code != http.StatusOK || !in.Bio.Set || in.Bio.Value != nil || !in.Quantity.Set || in.Quantity.Value != nil ||
		!reflect.DeepEqual(in.Tags.Value, []string{"b"}) {
		t.Fatalf("json kept stale values: %d %v %+v", code, body.Errors, in)
	}
}
