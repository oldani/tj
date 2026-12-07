package main

import (
	"maps"
	"strings"
	"testing"
)

func TestParseDotenv(t *testing.T) {
	got, err := parseDotenv(strings.NewReader(`
# comment
A=1
export B = two words # trailing comment
C="quoted # not a comment\nnext"
D='single $literal'
E=
`))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"A": "1",
		"B": "two words",
		"C": "quoted # not a comment\nnext",
		"D": "single $literal",
		"E": "",
	}
	if !maps.Equal(got, want) {
		t.Fatalf("got %q", got)
	}
	if _, err := parseDotenv(strings.NewReader("NOEQUALS\n")); err == nil {
		t.Fatal("accepted a line without =")
	}
}

func TestOutputName(t *testing.T) {
	for in, want := range map[string]string{
		"_gitignore.tmpl":     ".gitignore",
		"main.go.tmpl":        "main.go",
		"web/src/index.tsx":   "web/src/index.tsx",
		"db/migrations/x.sql": "db/migrations/x.sql",
		".env.example.tmpl":   ".env.example",
	} {
		if got := outputName(in); got != want {
			t.Errorf("outputName(%q) = %q, want %q", in, got, want)
		}
	}
}
