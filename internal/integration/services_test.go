package integration_test

import (
	"net/http"
	"testing"

	"github.com/oldani/tj"
	"github.com/oldani/tj/tjtest"
)

type fakeGreeter string

func (g fakeGreeter) Greet(name string) string { return string(g) + " " + name }

func TestServicesOnContext(t *testing.T) {
	t.Parallel()
	tt := tjtest.New(t)
	if got := tt.Client.Get("/api/greet/ada").AssertStatus(http.StatusOK).Map()["greeting"]; got != "hello, ada" {
		t.Fatalf("greeting = %v", got)
	}
}

func TestServicesSwappedPerTest(t *testing.T) {
	for _, word := range []string{"hola", "bonjour", "ciao"} {
		t.Run(word, func(t *testing.T) {
			t.Parallel()
			tt := tjtest.New(t)
			tj.ServicesOf[services](tt.Ctx).Greeter = fakeGreeter(word)
			for range 3 {
				if got := tt.Client.Get("/api/greet/ada").AssertStatus(http.StatusOK).Map()["greeting"]; got != word+" ada" {
					t.Fatalf("greeting = %v", got)
				}
			}
		})
	}
}
