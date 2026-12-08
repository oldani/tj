package api

import (
	"cmp"
	"encoding"
	"maps"
	"mime/multipart"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"
)

type formNode struct {
	values   []string
	files    []*multipart.FileHeader
	children map[string]*formNode
}

func (n *formNode) child(key string) *formNode {
	if n.children == nil {
		n.children = map[string]*formNode{}
	}
	c := n.children[key]
	if c == nil {
		c = &formNode{}
		n.children[key] = c
	}
	return c
}

func (n *formNode) at(key string) *formNode {
	n = n.child(formHead(key))
	for _, seg := range formSegments(key) {
		if seg == "" {
			continue
		}
		n = n.child(seg)
	}
	return n
}

func formHead(key string) string {
	if i := strings.IndexByte(key, '['); i > 0 {
		return key[:i]
	}
	return key
}

func formSegments(key string) []string {
	i := strings.IndexByte(key, '[')
	if i <= 0 {
		return nil
	}
	var segs []string
	rest := key[i:]
	for strings.HasPrefix(rest, "[") {
		end := strings.IndexByte(rest, ']')
		if end < 0 {
			break
		}
		segs = append(segs, rest[1:end])
		rest = rest[end+1:]
	}
	return segs
}

func formTree(values url.Values, files map[string][]*multipart.FileHeader) *formNode {
	root := &formNode{}
	for k, vs := range values {
		n := root.at(k)
		n.values = append(n.values, vs...)
	}
	for k, fs := range files {
		n := root.at(k)
		n.files = append(n.files, fs...)
	}
	return root
}

type fieldErrors struct {
	root  reflect.Type
	errs  Errors
	order []string
}

func newFieldErrors(in any) fieldErrors { return fieldErrors{root: reflect.TypeOf(in)} }

func (f *fieldErrors) typeError(path string, t reflect.Type) {
	f.add(path, typeMessage(label(f.root, path), t))
}

func (f *fieldErrors) add(path, msg string) {
	if f.errs == nil {
		f.errs = Errors{}
	}
	if _, seen := f.errs[path]; !seen {
		f.order = append(f.order, path)
	}
	f.errs.Add(path, msg)
}

func (f *fieldErrors) hasPrefix(path string) bool {
	for p := range f.errs {
		if p == path || strings.HasPrefix(path, p+".") {
			return true
		}
	}
	return false
}

func (f *fieldErrors) empty() bool { return len(f.errs) == 0 }

func decodeForm(dst any, values url.Values, files map[string][]*multipart.FileHeader, errs *fieldErrors) {
	v := reflect.ValueOf(dst)
	if v.Kind() != reflect.Pointer || v.IsNil() {
		return
	}
	decodeNode(formTree(values, files), v.Elem(), "", errs)
}

func joinPath(base, name string) string {
	if base == "" {
		return name
	}
	return base + "." + name
}

func decodeNode(n *formNode, v reflect.Value, path string, errs *fieldErrors) {
	if v.Type() == uploadPtrType {
		switch s, _ := n.leaf(); {
		case len(n.files) > 0:
			v.Set(reflect.ValueOf(newUpload(n.files[len(n.files)-1])))
		case s != "" || len(n.children) > 0:
			errs.typeError(path, v.Type())
		}
		return
	}
	if v.Kind() == reflect.Pointer {
		if !n.hasData() {
			return
		}
		if leaf, ok := n.leaf(); ok && leaf == "" && v.Type().Elem().Kind() != reflect.String {
			return
		}
		if v.IsNil() {
			v.Set(reflect.New(v.Type().Elem()))
		}
		decodeNode(n, v.Elem(), path, errs)
		return
	}
	if v.CanAddr() && v.CanInterface() {
		if o, ok := v.Addr().Interface().(optionalTarget); ok {
			if !n.hasData() {
				return
			}
			leaf, _ := n.leaf()
			blank := leaf == "" && len(n.files) == 0 && len(n.children) == 0
			inner := optionalInner(v.Type())
			if blank && inner.Kind() != reflect.String {
				o.present(true)
				return
			}
			decodeNode(n, o.present(false), path, errs)
			return
		}
		if u, ok := v.Addr().Interface().(encoding.TextUnmarshaler); ok {
			if s, ok := n.leaf(); ok && s != "" {
				if err := u.UnmarshalText([]byte(s)); err != nil {
					errs.typeError(path, v.Type())
				}
			}
			return
		}
	}
	switch v.Kind() {
	case reflect.Struct:
		decodeStruct(n, v, path, errs, nil)
	case reflect.Slice:
		decodeSlice(n, v, path, errs)
	case reflect.Map:
		if v.Type().Key().Kind() != reflect.String {
			return
		}
		m := reflect.MakeMap(v.Type())
		if !v.IsNil() {
			iter := v.MapRange()
			for iter.Next() {
				m.SetMapIndex(iter.Key(), iter.Value())
			}
		}
		v.Set(m)
		for _, k := range slices.Sorted(maps.Keys(n.children)) {
			e := reflect.New(v.Type().Elem()).Elem()
			decodeNode(n.children[k], e, joinPath(path, k), errs)
			v.SetMapIndex(reflect.ValueOf(k).Convert(v.Type().Key()), e)
		}
	default:
		s, ok := n.leaf()
		if !ok {
			return
		}
		if !setScalar(v, s) {
			errs.typeError(path, v.Type())
		}
	}
}

func decodeStruct(n *formNode, v reflect.Value, path string, errs *fieldErrors, inlined []reflect.Type) {
	t := v.Type()
	for i := range t.NumField() {
		sf := t.Field(i)
		name, inline, ok := jsonName(sf)
		if !ok {
			continue
		}
		f := v.Field(i)
		if !inline {
			if c, ok := n.children[name]; ok {
				decodeNode(c, f, joinPath(path, name), errs)
			}
			continue
		}
		et := deref(sf.Type)
		if et.Kind() != reflect.Struct || et == t || slices.Contains(inlined, et) {
			continue
		}
		if f.Kind() == reflect.Pointer {
			if f.IsNil() {
				if !f.CanSet() || !nodeMatches(n, et) {
					continue
				}
				f.Set(reflect.New(et))
			}
			f = f.Elem()
		}
		decodeStruct(n, f, path, errs, append(inlined, t))
	}
}

func nodeMatches(n *formNode, t reflect.Type) bool {
	for k := range n.children {
		if _, ok := jsonField(t, k); ok {
			return true
		}
	}
	return false
}

func decodeSlice(n *formNode, v reflect.Value, path string, errs *fieldErrors) {
	if v.Type().Elem().Kind() == reflect.Uint8 && len(n.children) == 0 {
		if s, ok := n.leaf(); ok {
			v.SetBytes([]byte(s))
		}
		return
	}
	var items []*formNode
	if len(n.children) > 0 {
		type indexed struct {
			i    int
			key  string
			node *formNode
		}
		var pairs []indexed
		for k, c := range n.children {
			if i, err := strconv.Atoi(k); err == nil && i >= 0 {
				pairs = append(pairs, indexed{i, k, c})
			}
		}
		slices.SortFunc(pairs, func(a, b indexed) int {
			return cmp.Or(cmp.Compare(a.i, b.i), strings.Compare(a.key, b.key))
		})
		for _, p := range pairs {
			items = append(items, p.node)
		}
	} else {
		for _, s := range n.values {
			items = append(items, &formNode{values: []string{s}})
		}
		for _, f := range n.files {
			items = append(items, &formNode{files: []*multipart.FileHeader{f}})
		}
	}
	if items == nil && !n.hasData() {
		return
	}
	out := reflect.MakeSlice(v.Type(), len(items), len(items))
	for i, item := range items {
		decodeNode(item, out.Index(i), joinPath(path, strconv.Itoa(i)), errs)
	}
	v.Set(out)
}

func (n *formNode) hasData() bool {
	return len(n.values) > 0 || len(n.files) > 0 || len(n.children) > 0
}

func (n *formNode) leaf() (string, bool) {
	if len(n.values) == 0 {
		return "", false
	}
	return n.values[len(n.values)-1], true
}

func setScalar(v reflect.Value, s string) bool {
	switch v.Kind() {
	case reflect.String:
		v.SetString(s)
	case reflect.Bool:
		if s == "" {
			return true
		}
		b, ok := parseBool(s)
		if !ok {
			return false
		}
		v.SetBool(b)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		if s == "" {
			return true
		}
		i, err := strconv.ParseInt(s, 10, v.Type().Bits())
		if err != nil {
			return false
		}
		v.SetInt(i)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		if s == "" {
			return true
		}
		u, err := strconv.ParseUint(s, 10, v.Type().Bits())
		if err != nil {
			return false
		}
		v.SetUint(u)
	case reflect.Float32, reflect.Float64:
		if s == "" {
			return true
		}
		f, err := strconv.ParseFloat(s, v.Type().Bits())
		if err != nil {
			return false
		}
		v.SetFloat(f)
	case reflect.Interface:
		if v.NumMethod() != 0 {
			return false
		}
		v.Set(reflect.ValueOf(s))
	default:
		return false
	}
	return true
}

func parseBool(s string) (bool, bool) {
	switch strings.ToLower(s) {
	case "1", "true", "on", "yes":
		return true, true
	case "0", "false", "off", "no":
		return false, true
	}
	return false, false
}

func eachField(v reflect.Value, fn func(name string, f reflect.Value)) {
	t := v.Type()
	for i := range t.NumField() {
		sf := t.Field(i)
		name, inline, ok := jsonName(sf)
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
			if f.Kind() == reflect.Struct {
				fn("", f)
			}
			continue
		}
		fn(name, f)
	}
}

func jsonName(sf reflect.StructField) (name string, inline, ok bool) {
	tag := sf.Tag.Get("json")
	if tag == "-" {
		return "", false, false
	}
	name, opts, _ := strings.Cut(tag, ",")
	if strings.Contains(","+opts+",", ",inline,") {
		return "", true, true
	}
	if sf.Anonymous && name == "" {
		t := sf.Type
		if t.Kind() == reflect.Pointer {
			t = t.Elem()
		}
		if t.Kind() == reflect.Struct {
			return "", true, true
		}
	}
	if !sf.IsExported() {
		return "", false, false
	}
	if name == "" {
		name = sf.Name
	}
	return name, false, true
}

var (
	uploadType    = reflect.TypeFor[Upload]()
	uploadPtrType = reflect.TypeFor[*Upload]()
)

func typeMessage(attr string, t reflect.Type) string {
	if kind := typeName(t); kind != "" {
		return "The " + attr + " field must be " + kind + "."
	}
	return "The " + attr + " field is invalid."
}
