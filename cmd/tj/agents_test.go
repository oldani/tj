package main

import (
	"os"
	"regexp"
	"slices"
	"testing"
)

func TestAgentsRoutesEveryDoc(t *testing.T) {
	tmpl, err := templates.ReadFile("template/AGENTS.md.tmpl")
	if err != nil {
		t.Fatal(err)
	}
	var routed []string
	for _, m := range regexp.MustCompile("`([a-z-]+\\.md)`").FindAllSubmatch(tmpl, -1) {
		routed = append(routed, string(m[1]))
	}
	entries, err := os.ReadDir("../../docs")
	if err != nil {
		t.Fatal(err)
	}
	var docs []string
	for _, e := range entries {
		docs = append(docs, e.Name())
	}
	slices.Sort(routed)
	routed = slices.Compact(routed)
	if !slices.Equal(routed, docs) {
		t.Fatalf("AGENTS.md.tmpl routes to %v, docs/ has %v", routed, docs)
	}
}
