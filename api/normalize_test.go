package api

import (
	"reflect"
	"testing"
)

type upperCode string

type normalizeInner struct {
	City string `json:"city"`
	Code string `json:"code" transform:"upper"`
}

type normalizeInput struct {
	Name                 string            `json:"name"`
	Email                string            `json:"email" transform:"lower"`
	Password             string            `json:"password"`
	PasswordConfirmation string            `json:"passwordConfirmation"`
	CurrentPassword      *string           `json:"currentPassword"`
	Raw                  string            `json:"raw" transform:"raw"`
	RawLower             string            `json:"rawLower" transform:"raw,lower"`
	Nick                 *string           `json:"nick"`
	Bio                  *string           `json:"bio"`
	Country              upperCode         `json:"country" transform:"upper"`
	Tags                 []string          `json:"tags" transform:"lower"`
	Meta                 map[string]string `json:"meta"`
	Any                  any               `json:"any"`
	Inner                normalizeInner    `json:"inner"`
	Items                []normalizeInner  `json:"items"`
	Data                 []byte            `json:"data"`
}

func TestNormalize(t *testing.T) {
	in := normalizeInput{
		Name:                 "  Ada  ",
		Email:                " Ada@Example.COM ",
		Password:             " secret ",
		PasswordConfirmation: " secret ",
		CurrentPassword:      ptr(" old "),
		Raw:                  "  keep  ",
		RawLower:             " KEEP ",
		Nick:                 ptr("   "),
		Bio:                  ptr(" hi "),
		Country:              " do ",
		Tags:                 []string{" Go ", "SQL"},
		Meta:                 map[string]string{"theme": " dark "},
		Any:                  " any ",
		Inner:                normalizeInner{City: " Paris ", Code: " fr "},
		Items:                []normalizeInner{{City: " Rome ", Code: "it"}},
		Data:                 []byte(" raw "),
	}
	normalize(&in)
	want := normalizeInput{
		Name:                 "Ada",
		Email:                "ada@example.com",
		Password:             " secret ",
		PasswordConfirmation: " secret ",
		CurrentPassword:      ptr(" old "),
		Raw:                  "  keep  ",
		RawLower:             " keep ",
		Bio:                  ptr("hi"),
		Country:              "DO",
		Tags:                 []string{"go", "sql"},
		Meta:                 map[string]string{"theme": "dark"},
		Any:                  "any",
		Inner:                normalizeInner{City: "Paris", Code: "FR"},
		Items:                []normalizeInner{{City: "Rome", Code: "IT"}},
		Data:                 []byte(" raw "),
	}
	if !reflect.DeepEqual(in, want) {
		t.Fatalf("got  %+v\nwant %+v", in, want)
	}
}

func TestBindTrimsBeforeValidating(t *testing.T) {
	var in bindInput
	w := bindRequest(t, "application/json", []byte(`{"firstName":"   ","age":20}`), &in)
	if w.Code != 422 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	in = bindInput{}
	w = bindRequest(t, "application/json", []byte(`{"firstName":"  Ada  ","age":20}`), &in)
	if w.Code != 200 || in.FirstName != "Ada" {
		t.Fatalf("%d %s %+v", w.Code, w.Body, in)
	}
}
