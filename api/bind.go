package api

import (
	"encoding"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"io"
	"maps"
	"mime"
	"mime/multipart"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gin-gonic/gin/binding"
	"github.com/go-playground/validator/v10"
	"github.com/google/uuid"

	"github.com/oldani/tj/internal/core"
)

func Bind(c *gin.Context, in any) Response {
	errs := newFieldErrors(in)
	if res := decodeBody(c, in, &errs); res != nil {
		return res
	}
	return check(c, in, &errs)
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
		if err := json.UnmarshalRead(body, in, json.WithUnmarshalers(collectTypeErrors(errs))); err != nil {
			return decodeError(err, errs)
		}
	default:
		return Abort(http.StatusUnsupportedMediaType, "Content-Type must be application/json.")
	}
	return nil
}

func check(c *gin.Context, in any, errs *fieldErrors) Response {
	normalize(in)
	if err := validate(in, errs); err != nil {
		return Error(err)
	}
	if err := runHook(c, in, errs); err != nil {
		return Error(err)
	}
	if !errs.empty() {
		return JSON(http.StatusUnprocessableEntity, errs.errs.body(errs.order))
	}
	return nil
}

type validatable interface {
	Validate(c *gin.Context, errs Errors) error
}

func runHook(c *gin.Context, in any, errs *fieldErrors) error {
	v, ok := in.(validatable)
	if !ok || !errs.empty() {
		return nil
	}
	found := Errors{}
	if err := v.Validate(c, found); err != nil {
		return err
	}
	for _, field := range slices.Sorted(maps.Keys(found)) {
		for _, msg := range found[field] {
			errs.add(field, msg)
		}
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
			errs.add(field, messageFor(fe, field, errs.root))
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
		if sem.GoType != nil {
			errs.typeError(field, sem.GoType)
		} else {
			errs.add(field, "The "+label(errs.root, field)+" field is invalid.")
		}
		return JSON(http.StatusUnprocessableEntity, errs.errs.body(errs.order))
	default:
		return Abort(http.StatusBadRequest, "The request body is not valid JSON.")
	}
}

var (
	jsonUnmarshaler     = reflect.TypeFor[json.Unmarshaler]()
	jsonUnmarshalerFrom = reflect.TypeFor[json.UnmarshalerFrom]()
)

func collectTypeErrors(errs *fieldErrors) *json.Unmarshalers {
	return json.UnmarshalFromFunc(func(dec *jsontext.Decoder, v any) error {
		if dec.StackDepth() == 0 {
			return errors.ErrUnsupported
		}
		kind := dec.PeekKind()
		if kind == 'n' {
			return errors.ErrUnsupported
		}
		ptr := reflect.TypeOf(v)
		t := ptr.Elem()
		custom := ptr.Implements(jsonUnmarshaler) || ptr.Implements(jsonUnmarshalerFrom)
		if tu, ok := v.(encoding.TextUnmarshaler); ok && (!custom || t == timeType) {
			if kind != '"' {
				return skipTypeError(dec, errs, t)
			}
			tok, err := dec.ReadToken()
			if err != nil {
				return err
			}
			if err := tu.UnmarshalText([]byte(tok.String())); err != nil {
				errs.typeError(pointerPath(dec.StackPointer()), t)
			}
			return nil
		}
		if !custom && kind == '"' && isNumber(t) {
			tok, err := dec.ReadToken()
			if err != nil {
				return err
			}
			if !setScalar(reflect.ValueOf(v).Elem(), strings.TrimSpace(tok.String())) {
				errs.typeError(pointerPath(dec.StackPointer()), t)
			}
			return nil
		}
		if custom || jsonCompatible(kind, deref(t)) {
			return errors.ErrUnsupported
		}
		return skipTypeError(dec, errs, t)
	})
}

func isNumber(t reflect.Type) bool {
	switch t.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
		reflect.Float32, reflect.Float64:
		return true
	}
	return false
}

func skipTypeError(dec *jsontext.Decoder, errs *fieldErrors, t reflect.Type) error {
	if err := dec.SkipValue(); err != nil {
		return err
	}
	errs.typeError(pointerPath(dec.StackPointer()), t)
	return nil
}

func jsonCompatible(kind jsontext.Kind, t reflect.Type) bool {
	if reflect.PointerTo(t).Implements(textUnmarshaler) || reflect.PointerTo(t).Implements(jsonUnmarshaler) ||
		reflect.PointerTo(t).Implements(jsonUnmarshalerFrom) {
		return true
	}
	switch t.Kind() {
	case reflect.Interface:
		return true
	case reflect.String:
		return kind == '"'
	case reflect.Bool:
		return kind == 't' || kind == 'f'
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
		reflect.Float32, reflect.Float64:
		return kind == '0'
	case reflect.Slice:
		return kind == '[' || kind == '"' && t.Elem().Kind() == reflect.Uint8
	case reflect.Array:
		return kind == '['
	case reflect.Map, reflect.Struct:
		return kind == '{'
	}
	return true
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

var (
	uuidType = reflect.TypeFor[uuid.UUID]()
	timeType = reflect.TypeFor[time.Time]()
)

func typeName(t reflect.Type) string {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	switch t {
	case uuidType:
		return "a valid UUID"
	case timeType:
		return "a valid RFC 3339 date and time"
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
