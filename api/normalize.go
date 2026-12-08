package api

import (
	"reflect"
	"strings"
)

type transform struct {
	trim, lower, upper bool
}

func fieldTransform(sf reflect.StructField, name string) transform {
	t := transform{trim: !strings.Contains(strings.ToLower(name), "password")}
	for opt := range strings.SplitSeq(sf.Tag.Get("transform"), ",") {
		switch strings.TrimSpace(opt) {
		case "raw":
			t.trim = false
		case "lower":
			t.lower = true
		case "upper":
			t.upper = true
		}
	}
	return t
}

func normalize(in any) {
	v := reflect.ValueOf(in)
	if v.Kind() == reflect.Pointer && !v.IsNil() {
		normalizeValue(v.Elem(), transform{trim: true})
	}
}

func normalizeValue(v reflect.Value, t transform) {
	switch v.Kind() {
	case reflect.String:
		if !v.CanSet() {
			return
		}
		s := v.String()
		if t.trim {
			s = strings.TrimSpace(s)
		}
		if t.lower {
			s = strings.ToLower(s)
		}
		if t.upper {
			s = strings.ToUpper(s)
		}
		v.SetString(s)
	case reflect.Pointer:
		if v.IsNil() {
			return
		}
		normalizeValue(v.Elem(), t)
		if v.Elem().Kind() == reflect.String && v.Elem().Len() == 0 && v.CanSet() {
			v.Set(reflect.Zero(v.Type()))
		}
	case reflect.Interface:
		if v.IsNil() || !v.CanSet() {
			return
		}
		if s, ok := v.Elem().Interface().(string); ok {
			e := reflect.New(reflect.TypeFor[string]()).Elem()
			e.SetString(s)
			normalizeValue(e, t)
			v.Set(e)
		}
	case reflect.Slice, reflect.Array:
		if v.Type().Elem().Kind() == reflect.Uint8 {
			return
		}
		for i := range v.Len() {
			normalizeValue(v.Index(i), t)
		}
	case reflect.Map:
		if v.IsNil() {
			return
		}
		iter := v.MapRange()
		for iter.Next() {
			e := reflect.New(v.Type().Elem()).Elem()
			e.Set(iter.Value())
			normalizeValue(e, t)
			v.SetMapIndex(iter.Key(), e)
		}
	case reflect.Struct:
		if v.CanAddr() && v.Addr().Type().Implements(textUnmarshaler) {
			return
		}
		if isOptional(v.Type()) {
			normalizeValue(v.FieldByName("Value"), t)
			return
		}
		st := v.Type()
		for i := range st.NumField() {
			sf := st.Field(i)
			name, inline, ok := jsonName(sf)
			if !ok {
				continue
			}
			f := v.Field(i)
			if inline {
				normalizeValue(f, transform{trim: true})
				continue
			}
			normalizeValue(f, fieldTransform(sf, name))
		}
	}
}
