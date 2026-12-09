package queue

import (
	"context"
	"strings"
	"testing"

	"github.com/oldani/tj/internal/jobs"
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

func TestRegisteringAJobValueMatchesItsPointer(t *testing.T) {
	j := Define("welcome", func(context.Context, struct{}) error { return nil })
	r := jobs.NewRegistry()
	if err := r.Add(*j); err != nil {
		t.Fatal(err)
	}
	if err := r.Add(j); err != nil {
		t.Fatalf("adding the pointer after the value: %v", err)
	}
	if !r.Has(j) || !r.Has(*j) {
		t.Fatal("a registered job is reported as unregistered")
	}
	if failing := j.OnFail(func(context.Context, struct{}, error) error { return nil }); r.Has(failing) || r.Add(failing) == nil {
		t.Fatal("an OnFail copy counts as the registered job")
	}
}

func TestOnFailReturnsACopy(t *testing.T) {
	j := Define("welcome", func(context.Context, struct{}) error { return nil })
	failing := j.OnFail(func(context.Context, struct{}, error) error { return nil })
	if Definition(failing) == Definition(j) || failing.Name() != "welcome" {
		t.Fatal("OnFail returned the same definition or lost its name")
	}
}
