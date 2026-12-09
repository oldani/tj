package queue

import (
	"context"
	"strings"
	"testing"
)

func TestDefineRejects(t *testing.T) {
	handler := func(context.Context, struct{}) error { return nil }
	for name, define := range map[string]func(){
		"nil handler": func() { Define[struct{}]("nil", nil) },
		"two Options": func() { Define("two", handler, Options{}, Options{}) },
		"bad name":    func() { Define("send welcome", handler) },
		"bad queue":   func() { Define("long-queue", handler, Options{Queue: strings.Repeat("q", 101)}) },
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("%s did not panic", name)
				}
			}()
			define()
		}()
	}
}

func TestOnFailReturnsACopy(t *testing.T) {
	j := Define("welcome", func(context.Context, struct{}) error { return nil })
	failing := j.OnFail(func(context.Context, struct{}, error) error { return nil })
	if Definition(failing) == Definition(j) || failing.Name() != "welcome" {
		t.Fatal("OnFail returned the same definition or lost its name")
	}
}
