package core

import (
	"context"
	"fmt"
	"reflect"
)

type Jobs struct {
	kinds map[string]reflect.Type
	names map[reflect.Type]string
}

func NewJobs() *Jobs {
	return &Jobs{kinds: map[string]reflect.Type{}, names: map[reflect.Type]string{}}
}

func (j *Jobs) Add(kind string, t reflect.Type) error {
	if prev, ok := j.kinds[kind]; ok {
		if prev == t {
			return nil
		}
		return fmt.Errorf("job kind %q is used by both %v and %v; give one a Kind() method", kind, prev, t)
	}
	j.kinds[kind] = t
	j.names[deref(t)] = kind
	return nil
}

func (j *Jobs) Type(kind string) (reflect.Type, bool) {
	t, ok := j.kinds[kind]
	return t, ok
}

func (j *Jobs) Kind(t reflect.Type) (string, bool) {
	k, ok := j.names[deref(t)]
	return k, ok
}

func (j *Jobs) Len() int { return len(j.kinds) }

func deref(t reflect.Type) reflect.Type {
	if t.Kind() == reflect.Pointer {
		return t.Elem()
	}
	return t
}

type jobsKey struct{}

func WithJobs(ctx context.Context, j *Jobs) context.Context {
	return context.WithValue(ctx, jobsKey{}, j)
}

func JobsOf(ctx context.Context) *Jobs {
	if j, ok := ctx.Value(jobsKey{}).(*Jobs); ok {
		return j
	}
	return NewJobs()
}
