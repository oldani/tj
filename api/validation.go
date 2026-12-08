package api

import (
	"reflect"
	"strings"
	"sync"
	"unicode"

	"github.com/gin-gonic/gin/binding"
	"github.com/go-playground/validator/v10"
)

var (
	messagesMu sync.RWMutex
	messages   = map[string]string{
		"required":             "The :attribute field is required.",
		"required_if":          "The :attribute field is required.",
		"required_unless":      "The :attribute field is required.",
		"required_with":        "The :attribute field is required when :param is present.",
		"required_with_all":    "The :attribute field is required when :param are present.",
		"required_without":     "The :attribute field is required when :param is not present.",
		"required_without_all": "The :attribute field is required when none of :param are present.",
		"email":                "The :attribute field must be a valid email address.",
		"url":                  "The :attribute field must be a valid URL.",
		"http_url":             "The :attribute field must be a valid URL.",
		"uuid":                 "The :attribute field must be a valid UUID.",
		"uuid4":                "The :attribute field must be a valid UUID.",
		"uuid7":                "The :attribute field must be a valid UUID.",
		"alpha":                "The :attribute field must only contain letters.",
		"alphanum":             "The :attribute field must only contain letters and numbers.",
		"numeric":              "The :attribute field must be a number.",
		"number":               "The :attribute field must be a number.",
		"boolean":              "The :attribute field must be true or false.",
		"oneof":                "The selected :attribute is invalid.",
		"eqfield":              "The :attribute field must match :param.",
		"nefield":              "The :attribute field and :param must be different.",
		"datetime":             "The :attribute field must match the format :param.",
		"ip":                   "The :attribute field must be a valid IP address.",
		"lowercase":            "The :attribute field must be lowercase.",
		"uppercase":            "The :attribute field must be uppercase.",
		"startswith":           "The :attribute field must start with :param.",
		"endswith":             "The :attribute field must end with :param.",
		"contains":             "The :attribute field must contain :param.",
		"unique":               "The :attribute field has a duplicate value.",
		"image":                "The :attribute field must be an image.",
		"mimes":                "The :attribute field must be a file of type: :param.",
		"maxsize":              "The :attribute field must not be greater than :param.",
		"minsize":              "The :attribute field must be at least :param.",
		"min.string":           "The :attribute field must be at least :param characters.",
		"min.numeric":          "The :attribute field must be at least :param.",
		"min.array":            "The :attribute field must have at least :param items.",
		"max.string":           "The :attribute field must not be greater than :param characters.",
		"max.numeric":          "The :attribute field must not be greater than :param.",
		"max.array":            "The :attribute field must not have more than :param items.",
		"len.string":           "The :attribute field must be :param characters.",
		"len.numeric":          "The :attribute field must be :param.",
		"len.array":            "The :attribute field must contain :param items.",
		"gte.string":           "The :attribute field must be at least :param characters.",
		"gte.numeric":          "The :attribute field must be greater than or equal to :param.",
		"gte.array":            "The :attribute field must have :param items or more.",
		"lte.string":           "The :attribute field must not be greater than :param characters.",
		"lte.numeric":          "The :attribute field must be less than or equal to :param.",
		"lte.array":            "The :attribute field must not have more than :param items.",
		"gt.string":            "The :attribute field must be greater than :param characters.",
		"gt.numeric":           "The :attribute field must be greater than :param.",
		"gt.array":             "The :attribute field must have more than :param items.",
		"lt.string":            "The :attribute field must be less than :param characters.",
		"lt.numeric":           "The :attribute field must be less than :param.",
		"lt.array":             "The :attribute field must have less than :param items.",
	}
)

func init() {
	v, ok := binding.Validator.Engine().(*validator.Validate)
	if !ok {
		return
	}

	v.RegisterTagNameFunc(func(f reflect.StructField) string {
		name, inline, ok := jsonName(f)
		switch {
		case !ok:
			return ""
		case inline:
			return f.Name
		}
		return name
	})
	for tag, fn := range map[string]validator.Func{
		"image": func(fl validator.FieldLevel) bool { return isImage(fl.Field().Interface()) },
		"mimes": func(fl validator.FieldLevel) bool { return hasMime(fl.Field().Interface(), fl.Param()) },
		"maxsize": func(fl validator.FieldLevel) bool {
			n, ok := uploadSize(fl.Field().Interface())
			return ok && n <= parseSize(fl.Param())
		},
		"minsize": func(fl validator.FieldLevel) bool {
			n, ok := uploadSize(fl.Field().Interface())
			return ok && n >= parseSize(fl.Param())
		},
	} {
		if err := v.RegisterValidation(tag, fn); err != nil {
			panic(err)
		}
	}
}

func RegisterRule(tag string, fn validator.Func, message string) error {
	v, ok := binding.Validator.Engine().(*validator.Validate)
	if !ok {
		return nil
	}
	if err := v.RegisterValidation(tag, fn); err != nil {
		return err
	}
	RegisterMessage(tag, message)
	return nil
}

func RegisterMessage(tag, message string) {
	messagesMu.Lock()
	messages[tag] = message
	messagesMu.Unlock()
}

func messageFor(fe validator.FieldError, field string, root reflect.Type) string {
	messagesMu.RLock()
	tpl, ok := messages[fe.Tag()+"."+kindOf(fe.Kind())]
	if !ok {
		tpl, ok = messages[fe.Tag()]
	}
	messagesMu.RUnlock()
	if !ok {
		tpl = "The :attribute field is invalid."
	}
	param := fe.Param()
	if fe.Tag() == "mimes" {
		param = strings.Join(strings.Fields(param), ", ")
	}
	if strings.HasSuffix(fe.Tag(), "field") || strings.HasPrefix(fe.Tag(), "required_") {
		param = paramLabels(root, field, param)
	}
	return strings.NewReplacer(":attribute", label(root, field), ":param", param).Replace(tpl)
}

func kindOf(k reflect.Kind) string {
	switch k {
	case reflect.String:
		return "string"
	case reflect.Slice, reflect.Array, reflect.Map:
		return "array"
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
		reflect.Float32, reflect.Float64:
		return "numeric"
	}
	return ""
}

func attribute(field string) string {
	if strings.Contains(field, ".") {
		return field
	}
	return humanize(field)
}

func humanize(s string) string {
	var b strings.Builder
	for i, r := range s {
		switch {
		case r == '_' || r == '-':
			b.WriteByte(' ')
		case unicode.IsUpper(r):
			if i > 0 {
				b.WriteByte(' ')
			}
			b.WriteRune(unicode.ToLower(r))
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}
