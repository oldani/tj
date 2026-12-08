package api

import (
	"bytes"
	"encoding/json/v2"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/oldani/tj/internal/core"
)

type formAddress struct {
	City    string `json:"city"`
	Country string `json:"country"`
}

type formItem struct {
	SKU string `json:"sku"`
	Qty int    `json:"qty"`
}

type formBase struct {
	Note string `json:"note"`
}

type formInput struct {
	formBase
	FirstName string            `json:"firstName"`
	Age       int               `json:"age"`
	Ratio     float64           `json:"ratio"`
	Subscribe bool              `json:"subscribe"`
	Nick      *string           `json:"nick"`
	Count     *int              `json:"count"`
	ID        uuid.UUID         `json:"id"`
	At        time.Time         `json:"at"`
	Tags      []string          `json:"tags"`
	Address   formAddress       `json:"address"`
	Billing   *formAddress      `json:"billing"`
	Items     []formItem        `json:"items"`
	Meta      map[string]string `json:"meta"`
	Skipped   string            `json:"-"`
	Page      int               `json:"page"`
	NoTag     string
}

func TestDecodeForm(t *testing.T) {
	q := url.Values{
		"note":           {"inline"},
		"firstName":      {"Ada"},
		"age":            {"42"},
		"ratio":          {"0.5"},
		"subscribe":      {"on"},
		"nick":           {""},
		"count":          {"3"},
		"id":             {"01937b4e-0000-7000-8000-000000000000"},
		"at":             {"2024-02-29T09:30:00Z"},
		"tags[]":         {"go", "sql"},
		"address[city]":  {"Chicago"},
		"items[1][sku]":  {"B"},
		"items[0][sku]":  {"A"},
		"items[0][qty]":  {"2"},
		"meta[theme]":    {"dark"},
		"Skipped":        {"x"},
		"-":              {"x"},
		"NoTag":          {"plain"},
		"hidden":         {"x"},
		"FirstName":      {"wrong"},
		"unknown[a][b]":  {"x"},
		"billing[city]":  {"Paris"},
		"billing[other]": {"x"},
	}
	in := formInput{Page: 1}
	var errs fieldErrors
	decodeForm(&in, q, nil, &errs)
	if !errs.empty() {
		t.Fatalf("errors: %v", errs.errs)
	}
	nick := ""
	want := formInput{
		formBase:  formBase{Note: "inline"},
		FirstName: "Ada", Age: 42, Ratio: 0.5, Subscribe: true,
		Nick:    &nick,
		Count:   ptr(3),
		ID:      uuid.MustParse("01937b4e-0000-7000-8000-000000000000"),
		At:      time.Date(2024, 2, 29, 9, 30, 0, 0, time.UTC),
		Tags:    []string{"go", "sql"},
		Address: formAddress{City: "Chicago"},
		Billing: &formAddress{City: "Paris"},
		Items:   []formItem{{SKU: "A", Qty: 2}, {SKU: "B"}},
		Meta:    map[string]string{"theme": "dark"},
		Page:    1,
		NoTag:   "plain",
	}
	if !reflect.DeepEqual(in, want) {
		t.Fatalf("got  %+v\nwant %+v", in, want)
	}
}

func TestDecodeFormCollectsEveryError(t *testing.T) {
	q := url.Values{
		"age":           {"abc"},
		"ratio":         {"x"},
		"subscribe":     {"maybe"},
		"id":            {"nope"},
		"items[0][qty]": {"two"},
		"count":         {""},
	}
	var in formInput
	var errs fieldErrors
	decodeForm(&in, q, nil, &errs)
	want := Errors{
		"age":         {"The age field must be an integer."},
		"ratio":       {"The ratio field must be a number."},
		"subscribe":   {"The subscribe field must be true or false."},
		"id":          {"The id field must be a valid UUID."},
		"items.0.qty": {"The items.0.qty field must be an integer."},
	}
	if !reflect.DeepEqual(errs.errs, want) {
		t.Fatalf("errors = %v", errs.errs)
	}
	if in.Count != nil {
		t.Errorf("blank count = %v, want nil", *in.Count)
	}
}

func TestDecodeFormSlices(t *testing.T) {
	var in struct {
		Repeated []string `json:"repeated"`
		Indexed  []int    `json:"indexed"`
		Raw      []byte   `json:"raw"`
	}
	var errs fieldErrors
	decodeForm(&in, url.Values{
		"repeated":   {"a", "b"},
		"indexed[2]": {"30"},
		"indexed[0]": {"10"},
		"raw":        {"bytes"},
	}, nil, &errs)
	if !errs.empty() || !reflect.DeepEqual(in.Repeated, []string{"a", "b"}) ||
		!reflect.DeepEqual(in.Indexed, []int{10, 30}) || string(in.Raw) != "bytes" {
		t.Fatalf("got %+v %v", in, errs.errs)
	}
}

func bindRequest(t *testing.T, ctype string, body []byte, in any) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	c, e := gin.CreateTestContext(w)
	e.ContextWithFallback = true
	r := httptest.NewRequest(http.MethodPost, "/?firstName=query", bytes.NewReader(body))
	r.Header.Set("Content-Type", ctype)
	c.Request = r.WithContext(core.WithSettings(r.Context(), &core.Settings{MaxBodySize: 1 << 20}))
	Limit(Limits{})(c)
	if res := Bind(c, in); res != nil {
		res.Render(c)
	}
	return w
}

type bindInput struct {
	FirstName string `json:"firstName" binding:"required,max=5"`
	Age       int    `json:"age"       binding:"gte=18"`
}

func TestBindFormUsesJSONNames(t *testing.T) {
	var in bindInput
	w := bindRequest(t, "application/x-www-form-urlencoded", []byte("firstName=Ada&age=30"), &in)
	if w.Code != http.StatusOK || in.FirstName != "Ada" || in.Age != 30 {
		t.Fatalf("%d %s %+v", w.Code, w.Body, in)
	}

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("firstName", "Grace")
	_ = mw.WriteField("age", "40")
	_ = mw.Close()
	in = bindInput{}
	w = bindRequest(t, mw.FormDataContentType(), buf.Bytes(), &in)
	if w.Code != http.StatusOK || in.FirstName != "Grace" || in.Age != 40 {
		t.Fatalf("multipart: %d %s %+v", w.Code, w.Body, in)
	}
}

func TestBindFormMergesTypeAndRuleErrors(t *testing.T) {
	var in bindInput
	w := bindRequest(t, "application/x-www-form-urlencoded", []byte("age=abc"), &in)
	var body failBody
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	want := map[string][]string{
		"age":       {"The age field must be an integer."},
		"firstName": {"The first name field is required."},
	}
	if w.Code != http.StatusUnprocessableEntity || !reflect.DeepEqual(body.Errors, want) {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if !strings.HasPrefix(body.Message, "The age field must be an integer.") {
		t.Errorf("message = %q", body.Message)
	}
}

func TestBindFormTooLarge(t *testing.T) {
	var in bindInput
	w := bindRequest(t, "application/x-www-form-urlencoded", []byte("firstName="+strings.Repeat("a", 2<<20)), &in)
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

func ptr[T any](v T) *T { return &v }

func TestDecodeFormNoncanonicalIndices(t *testing.T) {
	var in struct {
		Items []formItem `json:"items"`
		Nums  []int      `json:"nums"`
	}
	var errs fieldErrors
	decodeForm(&in, url.Values{
		"items[01][sku]": {"B"},
		"items[0][sku]":  {"A"},
		"nums[+1]":       {"2"},
		"nums[0]":        {"1"},
		"nums[-1]":       {"9"},
		"nums[x]":        {"9"},
	}, nil, &errs)
	if !errs.empty() || !reflect.DeepEqual(in.Items, []formItem{{SKU: "A"}, {SKU: "B"}}) || !reflect.DeepEqual(in.Nums, []int{1, 2}) {
		t.Fatalf("%+v %v", in, errs.errs)
	}
	var q struct {
		Tags []string `json:"tags"`
	}
	w := bindQuery(t, "tags[01]=a&tags[1]=b", &q)
	if w.Code != 200 || !reflect.DeepEqual(q.Tags, []string{"a", "b"}) {
		t.Fatalf("%d %v", w.Code, q.Tags)
	}
}

type EmbeddedNote struct {
	Note string `json:"note"`
}

type embeddingInput struct {
	*EmbeddedNote
	Name string `json:"name"`
}

type Recursive struct {
	*Recursive
	X int `json:"x"`
}

func TestEmbeddedPointerAllocatedOnlyForMatchingInput(t *testing.T) {
	var in embeddingInput
	if code, _ := bindJSON(t, `{"name":"x"}`, &in); code != http.StatusOK || in.EmbeddedNote != nil {
		t.Fatalf("json: %d %+v", code, in.EmbeddedNote)
	}
	in = embeddingInput{}
	w := bindRequest(t, "application/x-www-form-urlencoded", []byte("name=x"), &in)
	if w.Code != http.StatusOK || in.EmbeddedNote != nil {
		t.Fatalf("form: %d %+v", w.Code, in.EmbeddedNote)
	}
	in = embeddingInput{}
	w = bindRequest(t, "application/x-www-form-urlencoded", []byte("name=x&note=hi"), &in)
	if w.Code != http.StatusOK || in.EmbeddedNote == nil || in.Note != "hi" {
		t.Fatalf("form with note: %d %+v", w.Code, in.EmbeddedNote)
	}
}

func TestRecursiveEmbeddingTerminates(t *testing.T) {
	var in Recursive
	w := bindRequest(t, "application/x-www-form-urlencoded", []byte("x=1"), &in)
	if w.Code != http.StatusOK || in.X != 1 || in.Recursive != nil {
		t.Fatalf("%d %s %+v", w.Code, w.Body, in)
	}
	in = Recursive{}
	if w := bindQuery(t, "x=2", &in); w.Code != http.StatusOK || in.X != 2 {
		t.Fatalf("query: %d %+v", w.Code, in)
	}
	if _, ok := jsonField(reflect.TypeFor[Recursive](), "missing"); ok {
		t.Fatal("found a missing field")
	}
}
