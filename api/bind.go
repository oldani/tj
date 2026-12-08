package api

import (
	"encoding"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"maps"
	"mime"
	"mime/multipart"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync"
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
		files := 0
		for _, fs := range form.File {
			files += len(fs)
		}
		if limit := core.LimitsOf(c).Files; limit > 0 && files > limit {
			return Abort(http.StatusRequestEntityTooLarge, fmt.Sprintf("Upload at most %d files at once.", limit))
		}
		decodeForm(in, form.Value, form.File, errs)
	case ctype == "application/x-www-form-urlencoded":
		if err := r.ParseForm(); err != nil {
			return readError(err)
		}
		decodeForm(in, r.PostForm, nil, errs)
	case ctype == "application/json" || strings.HasSuffix(ctype, "+json"):
		var opts []json.Options
		if !hasValueOptions(errs.root) {
			opts = append(opts, json.WithUnmarshalers(collectTypeErrors(errs)))
		}
		if err := json.UnmarshalRead(r.Body, in, opts...); err != nil {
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
		returned, ok := errors.AsType[Errors](err)
		if !ok {
			return err
		}
		for field, msgs := range returned {
			for _, msg := range msgs {
				found.Add(field, msg)
			}
		}
	}
	for _, field := range slices.Sorted(maps.Keys(found)) {
		for _, msg := range found[field] {
			errs.add(field, msg)
		}
	}
	return nil
}

func validate(in any, errs *fieldErrors) error {
	opts := collectOptionals(in)
	var err error
	if eng, ok := binding.Validator.Engine().(*validator.Validate); ok && isStructPointer(in) {
		err = eng.StructFiltered(in, func(ns []byte) bool {
			return opts.skips(structPath(errs.root, string(ns)))
		})
	} else {
		err = binding.Validator.ValidateStruct(in)
	}
	var verrs validator.ValidationErrors
	if err != nil && !errors.As(err, &verrs) {
		return err
	}
	for _, fe := range verrs {
		field := structPath(errs.root, fe.StructNamespace())
		if !errs.hasPrefix(field) {
			errs.add(field, messageFor(fe, field, errs.root))
		}
	}
	for _, field := range opts.nulls {
		if !errs.hasPrefix(field) {
			errs.add(field, "The "+label(errs.root, field)+" field is required.")
		}
	}
	return nil
}

func isStructPointer(in any) bool {
	t := reflect.TypeOf(in)
	return t != nil && t.Kind() == reflect.Pointer && t.Elem().Kind() == reflect.Struct
}

func readError(err error) Response {
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) || errors.Is(err, multipart.ErrMessageTooLarge) {
		return Abort(http.StatusRequestEntityTooLarge)
	}
	return Abort(http.StatusBadRequest, "The request body could not be read.")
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
		t := reflect.TypeOf(v).Elem()
		kind := dec.PeekKind()
		if deref(t) == uploadType && kind != 'n' {
			return skipTypeError(dec, errs, t)
		}
		switch kind {
		case '{', '[':
			if jsonContainerFits(kind, t) {
				return errors.ErrUnsupported
			}
			return skipTypeError(dec, errs, t)
		}
		raw, err := dec.ReadValue()
		if err != nil {
			return err
		}
		if err := json.Unmarshal(raw, v); err != nil {
			var sem *json.SemanticError
			if !errors.As(err, &sem) {
				return err
			}
			errs.typeError(pointerPath(dec.StackPointer()), t)
		}
		return nil
	})
}

func skipTypeError(dec *jsontext.Decoder, errs *fieldErrors, t reflect.Type) error {
	if err := dec.SkipValue(); err != nil {
		return err
	}
	errs.typeError(pointerPath(dec.StackPointer()), t)
	return nil
}

func jsonContainerFits(kind jsontext.Kind, t reflect.Type) bool {
	for {
		pt := reflect.PointerTo(t)
		if pt.Implements(jsonUnmarshaler) || pt.Implements(jsonUnmarshalerFrom) {
			return true
		}
		if t.Kind() != reflect.Pointer {
			break
		}
		t = t.Elem()
	}
	switch t.Kind() {
	case reflect.Interface:
		return true
	case reflect.Slice, reflect.Array:
		return kind == '['
	case reflect.Map, reflect.Struct:
		return kind == '{'
	}
	return false
}

var valueOptions sync.Map

func hasValueOptions(t reflect.Type) bool {
	if t == nil {
		return false
	}
	if v, ok := valueOptions.Load(t); ok {
		return v.(bool)
	}
	found := scanValueOptions(t, map[reflect.Type]bool{})
	valueOptions.Store(t, found)
	return found
}

func scanValueOptions(t reflect.Type, seen map[reflect.Type]bool) bool {
	t = deref(t)
	if seen[t] {
		return false
	}
	seen[t] = true
	switch t.Kind() {
	case reflect.Slice, reflect.Array, reflect.Map:
		return scanValueOptions(t.Elem(), seen)
	case reflect.Struct:
		for i := range t.NumField() {
			sf := t.Field(i)
			_, opts, _ := strings.Cut(sf.Tag.Get("json"), ",")
			for opt := range strings.SplitSeq(opts, ",") {
				if opt == "string" || strings.HasPrefix(opt, "format:") {
					return true
				}
			}
			if scanValueOptions(sf.Type, seen) {
				return true
			}
		}
	}
	return false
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

var textUnmarshaler = reflect.TypeFor[encoding.TextUnmarshaler]()

var (
	uuidType = reflect.TypeFor[uuid.UUID]()
	timeType = reflect.TypeFor[time.Time]()
)

func typeName(t reflect.Type) string {
	t = deref(optionalInner(deref(t)))
	switch t {
	case uuidType:
		return "a valid UUID"
	case timeType:
		return "a valid RFC 3339 date and time"
	case uploadType:
		return "a file"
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
