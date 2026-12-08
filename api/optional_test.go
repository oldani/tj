package api

import (
	"encoding/json/v2"
	"net/http"
	"net/url"
	"reflect"
	"testing"

	"github.com/google/uuid"
)

type optAddress struct {
	City string `json:"city" binding:"required"`
}

type editProfile struct {
	Name     Optional[string]     `json:"name"     binding:"required,max=5" transform:"lower"`
	Bio      Optional[*string]    `json:"bio"      binding:"omitempty,max=10"`
	Quantity Optional[int]        `json:"quantity" binding:"min=1" label:"amount"`
	Owner    Optional[uuid.UUID]  `json:"owner"`
	Address  Optional[optAddress] `json:"address"`
	Tags     Optional[[]string]   `json:"tags"     binding:"max=2"`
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
	var errs fieldErrors
	decodeForm(&in, url.Values{"name": {"Ada"}, "bio": {""}, "quantity": {""}, "address[city]": {"Rome"}}, nil, &errs)
	if !errs.empty() || !in.Name.Set || in.Name.Value != "Ada" || !in.Bio.Set || in.Bio.Value != nil ||
		!in.Quantity.Set || !in.Quantity.null || in.Address.Value.City != "Rome" || in.Owner.Set {
		t.Fatalf("%+v %v", in, errs.errs)
	}

	in = editProfile{}
	w := bindRequest(t, "application/x-www-form-urlencoded", []byte("quantity=&name=Ada"), &in)
	var body failBody
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	if w.Code != http.StatusUnprocessableEntity || !reflect.DeepEqual(body.Errors, map[string][]string{"quantity": {"The amount field is required."}}) {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

func TestOptionalMarshal(t *testing.T) {
	type out struct {
		Name Optional[string]  `json:"name,omitzero"`
		Bio  Optional[*string] `json:"bio,omitzero"`
	}
	data, err := json.Marshal(out{Name: Some("Ada"), Bio: Some[*string](nil)})
	if err != nil || string(data) != `{"name":"Ada","bio":null}` {
		t.Fatalf("%s %v", data, err)
	}
	data, _ = json.Marshal(out{})
	if string(data) != `{}` {
		t.Fatalf("%s", data)
	}
}
