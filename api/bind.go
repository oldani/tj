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

func Bind(c *gin.Context, in any) Response {
	var errs fieldErrors
	if res := decodeBody(c, in, &errs); res != nil {
		return res
	}
	return check(in, &errs)
}

func decodeBody(c *gin.Context, in any, errs *fieldErrors) Response {
	r := c.Request
	ctype, _, _ := mime.ParseMediaType(c.ContentType())
	switch {
	case ctype == "multipart/form-data":
		form, err := c.MultipartForm()
		if err != nil {
			return readError(err)
		}
		decodeForm(in, form.Value, form.File, errs)
	case ctype == "application/x-www-form-urlencoded":
		r.Body = http.MaxBytesReader(c.Writer, r.Body, core.From(c).MaxBodySize)
		if err := r.ParseForm(); err != nil {
			return readError(err)
		}
		decodeForm(in, r.PostForm, nil, errs)
	case ctype == "application/json" || strings.HasSuffix(ctype, "+json"):
		body := http.MaxBytesReader(c.Writer, r.Body, core.From(c).MaxBodySize)
		if err := json.UnmarshalRead(body, in); err != nil {
			return decodeError(err, errs)
		}
	default:
		return Abort(http.StatusUnsupportedMediaType, "Content-Type must be application/json.")
	}
	return nil
}

func check(in any, errs *fieldErrors) Response {
	normalize(in)
	if err := validate(in, errs); err != nil {
		return Error(err)
	}
	if !errs.empty() {
		return JSON(http.StatusUnprocessableEntity, errs.errs.body(errs.order))
	}
	return nil
}

func validate(in any, errs *fieldErrors) error {
	err := binding.Validator.ValidateStruct(in)
	if err == nil {
		return nil
	}
	var verrs validator.ValidationErrors
	if !errors.As(err, &verrs) {
		return err
	}
	for _, fe := range verrs {
		field := fieldPath(fe.Namespace())
		if !errs.hasPrefix(field) {
			errs.add(field, messageFor(fe, field))
		}
	}
	return nil
}

func readError(err error) Response {
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) || errors.Is(err, multipart.ErrMessageTooLarge) {
		return Abort(http.StatusRequestEntityTooLarge)
	}
	return Abort(http.StatusBadRequest, "The request body could not be read.")
}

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

func decodeError(err error, errs *fieldErrors) Response {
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
			msg = typeMessage(field, sem.GoType)
		}
		errs.add(field, msg)
		return JSON(http.StatusUnprocessableEntity, errs.errs.body(errs.order))
	default:
		return Abort(http.StatusBadRequest, "The request body is not valid JSON.")
	}
}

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
		return ""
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
