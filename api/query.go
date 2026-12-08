package api

import (
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"

	"github.com/gin-gonic/gin"
)

func BindQuery(c *gin.Context, in any) Response {
	v := reflect.ValueOf(in)
	if v.Kind() != reflect.Pointer || v.IsNil() || v.Elem().Kind() != reflect.Struct {
		return Error(fmt.Errorf("api.BindQuery: want a pointer to a struct, got %T", in))
	}
	t := v.Elem().Type()
	query := c.Request.URL.Query()

	sent := map[string]bool{}
	for key := range query {
		sent[formHead(key)] = true
	}

	parsed := reflect.New(t)
	decoded := newFieldErrors(in)
	decodeForm(parsed.Interface(), query, nil, &decoded)
	normalize(parsed.Interface())

	final := reflect.New(t)
	final.Elem().Set(v.Elem())
	rejected := map[string]bool{}
	for name := range sent {
		src, sf, ok := topField(parsed.Elem(), name, false)
		if !ok {
			continue
		}
		if !isRequired(sf) && slices.ContainsFunc(decoded.order, func(p string) bool { return covers(name, p) }) {
			rejected[name] = true
			continue
		}
		dst, _, _ := topField(final.Elem(), name, true)
		dst.Set(src)
	}

	var kept fieldErrors
	for range t.NumField() + len(sent) + 1 {
		kept = newFieldErrors(in)
		for _, path := range decoded.order {
			if _, sf, ok := topField(parsed.Elem(), topName(path), false); !ok || isRequired(sf) {
				for _, msg := range decoded.errs[path] {
					kept.add(path, msg)
				}
			}
		}
		if err := validate(final.Interface(), &kept); err != nil {
			return Error(err)
		}
		var blame []string
		unexplained := false
		for _, path := range kept.order {
			name := topName(path)
			_, sf, ok := topField(final.Elem(), name, false)
			switch {
			case !ok || isRequired(sf) || rejected[name]:
			case sent[name]:
				blame = append(blame, name)
			default:
				unexplained = true
			}
		}
		if len(blame) == 0 && unexplained {
			for name := range sent {
				if _, sf, ok := topField(final.Elem(), name, false); ok && !isRequired(sf) && !rejected[name] {
					blame = append(blame, name)
				}
			}
		}
		if len(blame) == 0 {
			break
		}
		for _, name := range blame {
			rejected[name] = true
			dst, _, _ := topField(final.Elem(), name, true)
			if def, _, ok := topField(v.Elem(), name, false); ok {
				dst.Set(def)
			} else {
				dst.SetZero()
			}
		}
	}

	required := newFieldErrors(in)
	for _, path := range kept.order {
		if _, sf, ok := topField(final.Elem(), topName(path), false); !ok || isRequired(sf) {
			for _, msg := range kept.errs[path] {
				required.add(path, msg)
			}
		}
	}
	if err := runHook(c, final.Interface(), &required); err != nil {
		return Error(err)
	}
	if !required.empty() {
		return JSON(http.StatusBadRequest, required.errs.body(required.order))
	}
	v.Elem().Set(final.Elem())
	return nil
}

func topName(path string) string {
	name, _, _ := strings.Cut(path, ".")
	return name
}

func topField(v reflect.Value, name string, alloc bool) (reflect.Value, reflect.StructField, bool) {
	return topFieldIn(v, name, alloc, nil)
}

func topFieldIn(v reflect.Value, name string, alloc bool, inlined []reflect.Type) (reflect.Value, reflect.StructField, bool) {
	t := v.Type()
	for i := range t.NumField() {
		sf := t.Field(i)
		n, inline, ok := jsonName(sf)
		if !ok {
			continue
		}
		f := v.Field(i)
		if !inline {
			if n == name && f.CanSet() {
				return f, sf, true
			}
			continue
		}
		et := deref(sf.Type)
		if et.Kind() != reflect.Struct || et == t || slices.Contains(inlined, et) {
			continue
		}
		if f.Kind() == reflect.Pointer {
			switch {
			case alloc && f.CanSet():
				if _, found := jsonField(et, name); !found {
					continue
				}
				fresh := reflect.New(et)
				if !f.IsNil() {
					fresh.Elem().Set(f.Elem())
				}
				f.Set(fresh)
			case f.IsNil():
				continue
			}
			f = f.Elem()
		}
		if got, gsf, ok := topFieldIn(f, name, alloc, append(inlined, t)); ok {
			return got, gsf, true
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
