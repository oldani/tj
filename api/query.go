package api

import (
	"fmt"
	"net/http"
	"reflect"
	"strings"

	"github.com/gin-gonic/gin"
)

func BindQuery(c *gin.Context, in any) Response {
	v := reflect.ValueOf(in)
	if v.Kind() != reflect.Pointer || v.IsNil() || v.Elem().Kind() != reflect.Struct {
		return Error(fmt.Errorf("api.BindQuery: want a pointer to a struct, got %T", in))
	}
	start := reflect.New(v.Elem().Type()).Elem()
	start.Set(v.Elem())

	errs := newFieldErrors(in)
	decodeForm(in, c.Request.URL.Query(), nil, &errs)
	normalize(in)
	if err := validate(in, &errs); err != nil {
		return Error(err)
	}

	kept := newFieldErrors(in)
	for _, path := range errs.order {
		name, _, _ := strings.Cut(path, ".")
		field, sf, ok := topField(v.Elem(), name)
		if ok && !isRequired(sf) {
			orig, _, _ := topField(start, name)
			field.Set(orig)
			continue
		}
		for _, msg := range errs.errs[path] {
			kept.add(path, msg)
		}
	}
	if err := runHook(c, in, &kept); err != nil {
		return Error(err)
	}
	if !kept.empty() {
		return JSON(http.StatusBadRequest, kept.errs.body(kept.order))
	}
	return nil
}

func topField(v reflect.Value, name string) (reflect.Value, reflect.StructField, bool) {
	t := v.Type()
	for i := range t.NumField() {
		sf := t.Field(i)
		n, inline, ok := jsonName(sf)
		if !ok {
			continue
		}
		f := v.Field(i)
		if inline {
			if f.Kind() == reflect.Pointer {
				if f.IsNil() {
					continue
				}
				f = f.Elem()
			}
			if f.Kind() != reflect.Struct {
				continue
			}
			if got, gsf, ok := topField(f, name); ok {
				return got, gsf, true
			}
			continue
		}
		if n == name && f.CanSet() {
			return f, sf, true
		}
	}
	return reflect.Value{}, reflect.StructField{}, false
}

func isRequired(sf reflect.StructField) bool {
	for rule := range strings.SplitSeq(sf.Tag.Get("binding"), ",") {
		rule = strings.TrimSpace(rule)
		if rule == "dive" {
			return false
		}
		if strings.HasPrefix(rule, "required") {
			return true
		}
	}
	return false
}
