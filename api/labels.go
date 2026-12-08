package api

import (
	"reflect"
	"slices"
	"strings"
)

func deref(t reflect.Type) reflect.Type {
	for t != nil && t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	return t
}

func jsonField(t reflect.Type, name string) (reflect.StructField, bool) {
	return jsonFieldIn(t, name, nil)
}

func jsonFieldIn(t reflect.Type, name string, seen []reflect.Type) (reflect.StructField, bool) {
	if slices.Contains(seen, t) {
		return reflect.StructField{}, false
	}
	seen = append(seen, t)
	for i := range t.NumField() {
		sf := t.Field(i)
		n, inline, ok := jsonName(sf)
		switch {
		case !ok:
		case inline:
			if it := deref(sf.Type); it.Kind() == reflect.Struct {
				if got, ok := jsonFieldIn(it, name, seen); ok {
					return got, true
				}
			}
		case n == name:
			return sf, true
		}
	}
	return reflect.StructField{}, false
}

func walkPath(root reflect.Type, path string) (t reflect.Type, sf reflect.StructField, isField bool) {
	t = deref(root)
	if path == "" {
		return t, sf, false
	}
	for seg := range strings.SplitSeq(path, ".") {
		t = deref(optionalInner(deref(t)))
		isField = false
		switch {
		case t == nil:
			return nil, sf, false
		case t.Kind() == reflect.Struct:
			f, ok := jsonField(t, seg)
			if !ok {
				return nil, sf, false
			}
			sf, t, isField = f, f.Type, true
		case t.Kind() == reflect.Slice || t.Kind() == reflect.Array || t.Kind() == reflect.Map:
			t = t.Elem()
		default:
			return nil, sf, false
		}
	}
	return t, sf, isField
}

func label(root reflect.Type, path string) string {
	if root != nil {
		if _, sf, ok := walkPath(root, path); ok {
			if l := sf.Tag.Get("label"); l != "" {
				return l
			}
		}
	}
	return attribute(path)
}

func paramLabels(root reflect.Type, path, param string) string {
	parent := ""
	if i := strings.LastIndexByte(path, '.'); i >= 0 {
		parent = path[:i]
	}
	var st reflect.Type
	if root != nil {
		st, _, _ = walkPath(root, parent)
		if st != nil {
			st = deref(optionalInner(deref(st)))
		}
	}
	parts := strings.Fields(param)
	for i, p := range parts {
		if st != nil && st.Kind() == reflect.Struct {
			if sf, ok := st.FieldByName(p); ok {
				if l := sf.Tag.Get("label"); l != "" {
					parts[i] = l
					continue
				}
				if n, _, ok := jsonName(sf); ok && n != "" {
					parts[i] = humanize(n)
					continue
				}
			}
		}
		parts[i] = humanize(p)
	}
	return strings.Join(parts, ", ")
}

func structPath(root reflect.Type, ns string) string {
	t := deref(root)
	if t != nil && t.Name() != "" {
		ns = strings.TrimPrefix(ns, t.Name())
		ns = strings.TrimPrefix(ns, ".")
	}
	var parts []string
	for ns != "" {
		var seg string
		bracket := strings.HasPrefix(ns, "[")
		if bracket {
			end := strings.IndexByte(ns, ']')
			if end < 0 {
				end = len(ns) - 1
			}
			seg, ns = ns[1:end], ns[end+1:]
		} else {
			end := strings.IndexAny(ns, ".[")
			if end < 0 {
				end = len(ns)
			}
			seg, ns = ns[:end], ns[end:]
		}
		ns = strings.TrimPrefix(ns, ".")
		if t != nil {
			t = deref(optionalInner(deref(t)))
		}
		switch {
		case bracket:
			parts = append(parts, seg)
			if t != nil && (t.Kind() == reflect.Slice || t.Kind() == reflect.Array || t.Kind() == reflect.Map) {
				t = t.Elem()
			} else {
				t = nil
			}
		case t != nil && t.Kind() == reflect.Struct:
			sf, ok := t.FieldByName(seg)
			if !ok || len(sf.Index) != 1 {
				parts, t = append(parts, seg), nil
				continue
			}
			name, inline, ok := jsonName(sf)
			if !inline {
				if !ok {
					name = seg
				}
				parts = append(parts, name)
			}
			t = sf.Type
		default:
			parts = append(parts, seg)
		}
	}
	return strings.Join(parts, ".")
}
