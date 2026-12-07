package api

import (
	"encoding"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"reflect"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/gin-gonic/gin/binding"
	"github.com/go-playground/validator/v10"

	"github.com/oldani/tj/internal/core"
)

// Bind decodes the request body into in and validates it with the `binding`
// struct tags. It returns nil on success, or the error response to return:
//
//	var in CreatePost
//	if res := Bind(c, &in); res != nil {
//		return res
//	}
//
// JSON bodies (Content-Type: application/json) are decoded with
// encoding/json/v2 and limited to MaxBodySize. Multipart and URL-encoded
// forms use gin's form binding (`form` tags). Any other media type is
// answered with 415.
func Bind(c *gin.Context, in any) Response {
	ctype, _, _ := mime.ParseMediaType(c.ContentType())
	switch {
	case ctype == "multipart/form-data" || ctype == "application/x-www-form-urlencoded":
		b := binding.Form
		if ctype == "multipart/form-data" {
			b = binding.FormMultipart
		}
		if err := c.ShouldBindWith(in, b); err != nil {
			return bindError(err)
		}
		return nil
	case ctype == "application/json" || strings.HasSuffix(ctype, "+json"):
	default:
		return Abort(http.StatusUnsupportedMediaType, "Content-Type must be application/json.")
	}

	body := http.MaxBytesReader(c.Writer, c.Request.Body, core.From(c).MaxBodySize)
	if err := json.UnmarshalRead(body, in); err != nil {
		return decodeError(err)
	}
	if err := binding.Validator.ValidateStruct(in); err != nil {
		return bindError(err)
	}
	return nil
}

// FormFile returns an uploaded file, or the error response to return: 422
// when the field is missing, 413 when the request exceeds MaxUploadSize.
// tj caps multipart bodies at MaxUploadSize before any parsing, so an
// oversized upload is rejected without being buffered.
//
//	fh, res := FormFile(c, "avatar")
//	if res != nil {
//		return res
//	}
//	if err := storage.PutFile(c, key, fh); err != nil { … }
func FormFile(c *gin.Context, field string) (*multipart.FileHeader, Response) {
	fh, err := c.FormFile(field)
	var tooLarge *http.MaxBytesError
	switch {
	case errors.As(err, &tooLarge):
		return nil, Abort(http.StatusRequestEntityTooLarge)
	case errors.Is(err, http.ErrMissingFile) || errors.Is(err, http.ErrNotMultipart):
		return nil, Fail(Errors{field: {"The " + attribute(field) + " field is required."}})
	case err != nil:
		return nil, Abort(http.StatusBadRequest, "The request body could not be read.")
	}
	if fh.Size > core.From(c).MaxUploadSize {
		return nil, Abort(http.StatusRequestEntityTooLarge)
	}
	return fh, nil
}

func decodeError(err error) Response {
	var tooLarge *http.MaxBytesError
	var syn *jsontext.SyntacticError
	var sem *json.SemanticError
	switch {
	case errors.As(err, &tooLarge):
		return Abort(http.StatusRequestEntityTooLarge)
	case errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF):
		return Abort(http.StatusBadRequest, "The request body must be a JSON object.")
	case errors.As(err, &syn):
		return Abort(http.StatusBadRequest, "The request body is not valid JSON.")
	case errors.As(err, &sem):
		field := pointerPath(sem.JSONPointer)
		if field == "" {
			return Abort(http.StatusBadRequest, "The request body must be a JSON object.")
		}
		msg := "The " + attribute(field) + " field is invalid."
		if sem.GoType != nil {
			if kind := typeName(sem.GoType); kind != "" {
				msg = "The " + attribute(field) + " field must be " + kind + "."
			}
		}
		return Fail(Errors{field: {msg}})
	default:
		return Abort(http.StatusBadRequest, "The request body is not valid JSON.")
	}
}

func bindError(err error) Response {
	var verrs validator.ValidationErrors
	if errors.As(err, &verrs) {
		errs := Errors{}
		var order []string
		for _, fe := range verrs {
			field := fieldPath(fe.Namespace())
			if _, seen := errs[field]; !seen {
				order = append(order, field)
			}
			errs.Add(field, messageFor(fe, field))
		}
		return JSON(http.StatusUnprocessableEntity, errs.body(order))
	}
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		return Abort(http.StatusRequestEntityTooLarge)
	}
	return Abort(http.StatusBadRequest, "The request body could not be read.")
}

// pointerPath turns /items/0/qty into items.0.qty.
func pointerPath(p jsontext.Pointer) string {
	s := strings.TrimPrefix(string(p), "/")
	if s == "" {
		return ""
	}
	parts := strings.Split(s, "/")
	for i, t := range parts {
		parts[i] = strings.NewReplacer("~1", "/", "~0", "~").Replace(t)
	}
	return strings.Join(parts, ".")
}

// fieldPath turns the validator namespace Input.items[0].qty into items.0.qty.
func fieldPath(ns string) string {
	if i := strings.IndexByte(ns, '.'); i >= 0 {
		ns = ns[i+1:]
	}
	ns = strings.ReplaceAll(ns, "[", ".")
	return strings.ReplaceAll(ns, "]", "")
}

var textUnmarshaler = reflect.TypeFor[encoding.TextUnmarshaler]()

func typeName(t reflect.Type) string {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if reflect.PointerTo(t).Implements(textUnmarshaler) {
		return "" // uuid.UUID, time.Time, …: "is invalid" reads better
	}
	switch t.Kind() {
	case reflect.String:
		return "a string"
	case reflect.Bool:
		return "true or false"
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return "an integer"
	case reflect.Float32, reflect.Float64:
		return "a number"
	case reflect.Slice, reflect.Array:
		return "an array"
	case reflect.Map, reflect.Struct:
		return "an object"
	}
	return ""
}
