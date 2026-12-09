package tests

import (
	"bytes"
	"encoding/base64"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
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
	"github.com/jackc/pgx/v5"

	. "github.com/oldani/tj/api"
)

type failBody struct {
	Message string              `json:"message"`
	Errors  map[string][]string `json:"errors"`
}

func ptr[T any](v T) *T { return &v }

func bindRequest(t *testing.T, ctype string, body []byte, in any) *httptest.ResponseRecorder {
	t.Helper()
	b := serveHandler(t, http.MethodPost, "/bind", func(c *gin.Context) Response {
		if res := Bind(c, in); res != nil {
			return res
		}
		return OK(nil)
	})
	return b.do(t.Context(), http.MethodPost, "/bind?firstName=query", ctype, body)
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

func bindForm(t *testing.T, form url.Values, in any) (int, failBody) {
	t.Helper()
	w := bindRequest(t, "application/x-www-form-urlencoded", []byte(form.Encode()), in)
	var fb failBody
	if w.Code != http.StatusOK {
		if err := json.Unmarshal(w.Body.Bytes(), &fb); err != nil {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
	}
	return w.Code, fb
}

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

func TestBindFormDecodesEveryKind(t *testing.T) {
	in := formInput{Page: 1}
	code, body := bindForm(t, url.Values{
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
	}, &in)
	if code != http.StatusOK {
		t.Fatalf("%d %v", code, body.Errors)
	}
	want := formInput{
		formBase:  formBase{Note: "inline"},
		FirstName: "Ada", Age: 42, Ratio: 0.5, Subscribe: true,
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

	in = formInput{}
	if code, body := bindForm(t, url.Values{"count": {""}}, &in); code != http.StatusOK || in.Count != nil {
		t.Fatalf("blank count: %d %v %v", code, body.Errors, in.Count)
	}
}

func TestBindFormCollectsEveryError(t *testing.T) {
	var in formInput
	code, body := bindForm(t, url.Values{
		"age":           {"abc"},
		"ratio":         {"x"},
		"subscribe":     {"maybe"},
		"id":            {"nope"},
		"items[0][qty]": {"two"},
		"count":         {""},
	}, &in)
	want := map[string][]string{
		"age":         {"The age field must be an integer."},
		"ratio":       {"The ratio field must be a number."},
		"subscribe":   {"The subscribe field must be true or false."},
		"id":          {"The id field must be a valid UUID."},
		"items.0.qty": {"The items.0.qty field must be an integer."},
	}
	if code != http.StatusUnprocessableEntity || !reflect.DeepEqual(body.Errors, want) {
		t.Fatalf("%d %v", code, body.Errors)
	}
}

func TestBindFormSlices(t *testing.T) {
	var in struct {
		Repeated []string `json:"repeated"`
		Indexed  []int    `json:"indexed"`
		Raw      []byte   `json:"raw"`
	}
	code, body := bindForm(t, url.Values{
		"repeated":   {"a", "b"},
		"indexed[2]": {"30"},
		"indexed[0]": {"10"},
		"raw":        {"bytes"},
	}, &in)
	if code != http.StatusOK || !reflect.DeepEqual(in.Repeated, []string{"a", "b"}) ||
		!reflect.DeepEqual(in.Indexed, []int{10, 30}) || string(in.Raw) != "bytes" {
		t.Fatalf("got %d %+v %v", code, in, body.Errors)
	}
}

func TestBindFormNoncanonicalIndices(t *testing.T) {
	var in struct {
		Items []formItem `json:"items"`
		Nums  []int      `json:"nums"`
	}
	code, body := bindForm(t, url.Values{
		"items[01][sku]": {"B"},
		"items[0][sku]":  {"A"},
		"nums[+1]":       {"2"},
		"nums[0]":        {"1"},
		"nums[-1]":       {"9"},
		"nums[x]":        {"9"},
	}, &in)
	if code != http.StatusOK || !reflect.DeepEqual(in.Items, []formItem{{SKU: "A"}, {SKU: "B"}}) || !reflect.DeepEqual(in.Nums, []int{1, 2}) {
		t.Fatalf("%d %+v %v", code, in, body.Errors)
	}
	var q struct {
		Tags []string `json:"tags"`
	}
	w := bindQuery(t, "tags[01]=a&tags[1]=b", &q)
	if w.Code != http.StatusOK || !reflect.DeepEqual(q.Tags, []string{"a", "b"}) {
		t.Fatalf("%d %v", w.Code, q.Tags)
	}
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
	code, body := bindForm(t, url.Values{"age": {"abc"}}, &in)
	want := map[string][]string{
		"age":       {"The age field must be an integer."},
		"firstName": {"The first name field is required."},
	}
	if code != http.StatusUnprocessableEntity || !reflect.DeepEqual(body.Errors, want) {
		t.Fatalf("%d %v", code, body.Errors)
	}
	if body.Message != "The age field must be an integer. (and 1 more error)" {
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
	if code, _ := bindForm(t, url.Values{"name": {"x"}}, &in); code != http.StatusOK || in.EmbeddedNote != nil {
		t.Fatalf("form: %d %+v", code, in.EmbeddedNote)
	}
	in = embeddingInput{}
	if code, _ := bindForm(t, url.Values{"name": {"x"}, "note": {"hi"}}, &in); code != http.StatusOK || in.EmbeddedNote == nil || in.Note != "hi" {
		t.Fatalf("form with note: %d %+v", code, in.EmbeddedNote)
	}
}

func TestRecursiveEmbeddingTerminates(t *testing.T) {
	var in Recursive
	if code, body := bindForm(t, url.Values{"x": {"1"}, "missing": {"2"}}, &in); code != http.StatusOK || in.X != 1 || in.Recursive != nil {
		t.Fatalf("form: %d %v %+v", code, body.Errors, in)
	}
	in = Recursive{}
	if code, body := bindJSON(t, `{"x":3,"missing":4}`, &in); code != http.StatusOK || in.X != 3 || in.Recursive != nil {
		t.Fatalf("json: %d %v %+v", code, body.Errors, in)
	}
	in = Recursive{}
	if w := bindQuery(t, "x=2&missing=5", &in); w.Code != http.StatusOK || in.X != 2 {
		t.Fatalf("query: %d %+v", w.Code, in)
	}
}

type pathItem struct {
	Qty int `json:"qty" binding:"gte=1"`
}

type pathBase struct {
	Nick string `json:"nick" binding:"required"`
}

type pathInput struct {
	pathBase
	Items  []pathItem          `json:"items" binding:"dive"`
	Meta   map[string]pathItem `binding:"dive"`
	Author struct {
		Slashed string `json:"na/me"`
	} `json:"author"`
	FirstName string `json:"firstName"`
	LastName  string `json:"lastName" label:"surname"`
	Nickname  string `json:"nickname" binding:"required_without_all=FirstName LastName"`
}

func TestErrorKeysAreRequestPaths(t *testing.T) {
	var in pathInput
	code, body := bindJSON(t, `{"items":[{"qty":1},{"qty":0}],"Meta":{"a.b":{"qty":0}},"author":{"na/me":5}}`, &in)
	want := map[string][]string{
		"nick":         {"The nick field is required."},
		"items.1.qty":  {"The items.1.qty field must be greater than or equal to 1."},
		"Meta.a.b.qty": {"The Meta.a.b.qty field must be greater than or equal to 1."},
		"author.na/me": {"The author.na/me field must be a string."},
		"nickname":     {"The nickname field is required when none of first name, surname are present."},
	}
	if code != http.StatusUnprocessableEntity || !reflect.DeepEqual(body.Errors, want) {
		t.Fatalf("%d %v", code, body.Errors)
	}
}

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
	want := map[string][]string{"count": {"The count field must be an integer."}}
	if code != http.StatusUnprocessableEntity || !reflect.DeepEqual(body.Errors, want) {
		t.Fatalf("%d %v", code, body.Errors)
	}
}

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

func TestBindNormalizes(t *testing.T) {
	doc := `{
		"name": "  Ada  ",
		"email": " Ada@Example.COM ",
		"password": " secret ",
		"passwordConfirmation": " secret ",
		"currentPassword": " old ",
		"raw": "  keep  ",
		"rawLower": " KEEP ",
		"nick": "   ",
		"bio": " hi ",
		"country": " do ",
		"tags": [" Go ", "SQL"],
		"meta": {"theme": " dark "},
		"any": " any ",
		"inner": {"city": " Paris ", "code": " fr "},
		"items": [{"city": " Rome ", "code": "it"}],
		"data": "` + base64.StdEncoding.EncodeToString([]byte(" raw ")) + `"
	}`
	var in normalizeInput
	if code, body := bindJSON(t, doc, &in); code != http.StatusOK {
		t.Fatalf("%d %v", code, body.Errors)
	}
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
	if code, body := bindJSON(t, `{"firstName":"   ","age":20}`, &in); code != http.StatusUnprocessableEntity ||
		!reflect.DeepEqual(body.Errors, map[string][]string{"firstName": {"The first name field is required."}}) {
		t.Fatalf("%d %v", code, body.Errors)
	}
	in = bindInput{}
	if code, body := bindJSON(t, `{"firstName":"  Ada  ","age":20}`, &in); code != http.StatusOK || in.FirstName != "Ada" {
		t.Fatalf("%d %v %+v", code, body.Errors, in)
	}
}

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
	var body failBody
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	want := map[string][]string{"target": {"The target must be a URL for HTTP monitors."}}
	if w.Code != http.StatusBadRequest || !reflect.DeepEqual(body.Errors, want) {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}
