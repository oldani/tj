package tests

import (
	"bytes"
	"encoding/base64"
	"encoding/json/v2"
	"io"
	"mime/multipart"
	"net/http"
	"reflect"
	"runtime"
	"testing"

	. "github.com/oldani/tj/api"
)

var pngBytes, _ = base64.StdEncoding.DecodeString(
	"iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg==")

var pdfBytes = []byte("%PDF-1.7\n%âãÏÓ\n1 0 obj\n<<>>\nendobj\n")

type formPart struct {
	field, filename string
	data            []byte
}

func multipartBody(t *testing.T, fields map[string]string, files ...formPart) ([]byte, string) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for k, v := range fields {
		_ = mw.WriteField(k, v)
	}
	for _, f := range files {
		fw, err := mw.CreateFormFile(f.field, f.filename)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = fw.Write(f.data)
	}
	_ = mw.Close()
	return buf.Bytes(), mw.FormDataContentType()
}

func bindMultipart(t *testing.T, body []byte, ctype string, in any) (int, failBody) {
	t.Helper()
	w := bindRequest(t, ctype, body, in)
	var fb failBody
	if w.Code != http.StatusOK {
		if err := json.Unmarshal(w.Body.Bytes(), &fb); err != nil {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
	}
	return w.Code, fb
}

type avatarForm struct {
	Name   string    `json:"name"`
	Avatar *Upload   `json:"avatar" binding:"required,image,maxsize=1KB"`
	Resume *Upload   `json:"resume" binding:"omitempty,mimes=pdf"`
	Photos []*Upload `json:"photos" binding:"max=2,dive,mimes=png jpeg"`
}

func TestBindUploads(t *testing.T) {
	body, ctype := multipartBody(t, map[string]string{"name": "Ada"},
		formPart{"avatar", "../../Taylor's photo.PNG", pngBytes},
		formPart{"resume", "cv.txt", pdfBytes},
		formPart{"photos[]", "a.png", pngBytes},
		formPart{"photos[]", "b.png", pngBytes},
	)
	var in avatarForm
	if code, fb := bindMultipart(t, body, ctype, &in); code != http.StatusOK {
		t.Fatalf("%d %v", code, fb.Errors)
	}
	a := in.Avatar
	if a.Name != "Taylor's photo.PNG" || a.Size != int64(len(pngBytes)) || a.ContentType() != "image/png" || a.Extension() != "png" {
		t.Fatalf("avatar = %+v %s %s", a, a.ContentType(), a.Extension())
	}
	if in.Resume.ContentType() != "application/pdf" || in.Resume.Extension() != "pdf" || len(in.Photos) != 2 {
		t.Fatalf("resume = %s, photos = %d", in.Resume.ContentType(), len(in.Photos))
	}
	f, err := a.Open()
	if err != nil {
		t.Fatal(err)
	}
	data, _ := io.ReadAll(f)
	f.Close()
	if !bytes.Equal(data, pngBytes) {
		t.Fatal("contents differ")
	}
}

func TestUploadRules(t *testing.T) {
	big := append(bytes.Clone(pngBytes), make([]byte, 2<<10)...)
	body, ctype := multipartBody(t, map[string]string{"resume": "not a file"},
		formPart{"avatar", "evil.png", []byte("MZ\x90\x00 not an image")},
		formPart{"photos", "a.png", pngBytes},
		formPart{"photos", "b.pdf", pdfBytes},
		formPart{"photos", "c.png", big},
	)
	var in avatarForm
	_, fb := bindMultipart(t, body, ctype, &in)
	want := map[string][]string{
		"avatar": {"The avatar field must be an image."},
		"resume": {"The resume field must be a file."},
		"photos": {"The photos field must not have more than 2 items."},
	}
	if !reflect.DeepEqual(fb.Errors, want) {
		t.Fatalf("errors = %v", fb.Errors)
	}

	body, ctype = multipartBody(t, nil, formPart{"avatar", "big.png", big}, formPart{"photos", "b.pdf", pdfBytes})
	in = avatarForm{}
	_, fb = bindMultipart(t, body, ctype, &in)
	want = map[string][]string{
		"avatar":   {"The avatar field must not be greater than 1KB."},
		"photos.0": {"The photos.0 field must be a file of type: png, jpeg."},
	}
	if !reflect.DeepEqual(fb.Errors, want) {
		t.Fatalf("errors = %v", fb.Errors)
	}

	body, ctype = multipartBody(t, map[string]string{"avatar": ""})
	in = avatarForm{}
	_, fb = bindMultipart(t, body, ctype, &in)
	if want := map[string][]string{"avatar": {"The avatar field is required."}}; !reflect.DeepEqual(fb.Errors, want) {
		t.Fatalf("errors = %v", fb.Errors)
	}
}

func TestUploadCannotComeFromJSON(t *testing.T) {
	var in avatarForm
	code, body := bindJSON(t, `{"avatar": {"name": "x.png", "size": 1}, "photos": [{"name": "y"}]}`, &in)
	want := map[string][]string{
		"avatar":   {"The avatar field must be a file."},
		"photos.0": {"The photos.0 field must be a file."},
	}
	if code != http.StatusUnprocessableEntity || !reflect.DeepEqual(body.Errors, want) {
		t.Fatalf("%d %v", code, body.Errors)
	}
}

func TestUploadSizeUnits(t *testing.T) {
	type sized struct {
		Bytes *Upload `json:"bytes" binding:"omitempty,maxsize=10B"`
		Kilo  *Upload `json:"kilo"  binding:"omitempty,maxsize=1.5kb"`
		Mega  *Upload `json:"mega"  binding:"omitempty,maxsize=2MB"`
		Min   *Upload `json:"min"   binding:"omitempty,minsize=1KB"`
	}
	for _, tc := range []struct {
		field string
		size  int
		err   string
	}{
		{"bytes", 10, ""},
		{"bytes", 11, "The bytes field must not be greater than 10B."},
		{"kilo", 1536, ""},
		{"kilo", 1537, "The kilo field must not be greater than 1.5kb."},
		{"mega", 2 << 20, ""},
		{"mega", 2<<20 + 1, "The mega field must not be greater than 2MB."},
		{"min", 1024, ""},
		{"min", 1023, "The min field must be at least 1KB."},
	} {
		body, ctype := multipartBody(t, nil, formPart{tc.field, "f.bin", make([]byte, tc.size)})
		var in sized
		code, fb := bindMultipart(t, body, ctype, &in)
		var want map[string][]string
		if tc.err != "" {
			want = map[string][]string{tc.field: {tc.err}}
		}
		if !reflect.DeepEqual(fb.Errors, want) || (tc.err == "") != (code == http.StatusOK) {
			t.Errorf("%s %d bytes: %d %v", tc.field, tc.size, code, fb.Errors)
		}
	}
}

func TestUploadSizeWithoutUnitPanics(t *testing.T) {
	var in struct {
		File *Upload `json:"file" binding:"maxsize=2"`
	}
	body, ctype := multipartBody(t, nil, formPart{"file", "f.bin", []byte("x")})
	defer func() {
		r := recover()
		if _, isRuntime := r.(runtime.Error); r == nil || isRuntime {
			t.Fatalf("recovered %v, want a panic about the size", r)
		}
	}()
	bindRequest(t, ctype, body, &in)
}
