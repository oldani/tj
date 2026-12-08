package api

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"reflect"
	"slices"
	"strconv"
)

type Optional[T any] struct {
	Value T
	Set   bool
	null  bool
}

func Some[T any](v T) Optional[T] { return Optional[T]{Value: v, Set: true} }

func (o Optional[T]) Get() (T, bool) { return o.Value, o.Set }

func (o Optional[T]) IsZero() bool { return !o.Set }

func (o Optional[T]) ValidatorValue() any { return o.Value }

func (o Optional[T]) MarshalJSONTo(enc *jsontext.Encoder) error {
	return json.MarshalEncode(enc, o.Value)
}

func (o *Optional[T]) UnmarshalJSONFrom(dec *jsontext.Decoder) error {
	o.Set = true
	var zero T
	o.Value = zero
	if dec.PeekKind() == 'n' {
		o.null = true
		_, err := dec.ReadToken()
		return err
	}
	o.null = false
	return json.UnmarshalDecode(dec, &o.Value)
}

func (o Optional[T]) optionalState() (set, null bool) { return o.Set, o.null }

func (o *Optional[T]) present(null bool) reflect.Value {
	o.Set, o.null = true, null
	return reflect.ValueOf(&o.Value).Elem()
}

type optionalValue interface {
	optionalState() (set, null bool)
}

type optionalTarget interface {
	present(null bool) reflect.Value
}

var optionalValueType = reflect.TypeFor[optionalValue]()

func isOptional(t reflect.Type) bool {
	return t.Kind() == reflect.Struct && t.Implements(optionalValueType)
}

func optionalInner(t reflect.Type) reflect.Type {
	if isOptional(t) {
		f, _ := t.FieldByName("Value")
		return f.Type
	}
	return t
}

func nullable(t reflect.Type) bool {
	switch t.Kind() {
	case reflect.Pointer, reflect.Interface, reflect.Slice, reflect.Map:
		return true
	}
	return false
}

type optionalStates struct {
	unset []string
	nulls []string
}

func (s *optionalStates) skips(path string) bool {
	return slices.ContainsFunc(s.unset, func(p string) bool { return covers(p, path) }) ||
		slices.ContainsFunc(s.nulls, func(p string) bool { return covers(p, path) })
}

func covers(prefix, path string) bool {
	return path == prefix || len(path) > len(prefix) && path[len(prefix)] == '.' && path[:len(prefix)] == prefix
}

func collectOptionals(in any) optionalStates {
	var s optionalStates
	v := reflect.ValueOf(in)
	if v.Kind() == reflect.Pointer && !v.IsNil() {
		walkOptionals(v.Elem(), "", &s)
	}
	return s
}

func walkOptionals(v reflect.Value, path string, s *optionalStates) {
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface:
		if !v.IsNil() {
			walkOptionals(v.Elem(), path, s)
		}
	case reflect.Slice, reflect.Array:
		if v.Type().Elem().Kind() == reflect.Uint8 {
			return
		}
		for i := range v.Len() {
			walkOptionals(v.Index(i), joinPath(path, strconv.Itoa(i)), s)
		}
	case reflect.Map:
		if v.Type().Key().Kind() != reflect.String {
			return
		}
		iter := v.MapRange()
		for iter.Next() {
			walkOptionals(iter.Value(), joinPath(path, iter.Key().String()), s)
		}
	case reflect.Struct:
		if isOptional(v.Type()) && v.CanInterface() {
			set, null := v.Interface().(optionalValue).optionalState()
			inner := v.FieldByName("Value")
			switch {
			case !set:
				s.unset = append(s.unset, path)
			case null && !nullable(inner.Type()):
				s.nulls = append(s.nulls, path)
			default:
				walkOptionals(inner, path, s)
			}
			return
		}
		eachField(v, func(name string, f reflect.Value) {
			if name == "" {
				walkOptionals(f, path, s)
				return
			}
			walkOptionals(f, joinPath(path, name), s)
		})
	}
}
