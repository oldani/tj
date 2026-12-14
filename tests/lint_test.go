package tests

import (
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func TestTestsAreBlackBox(t *testing.T) {
	t.Parallel()
	err := filepath.WalkDir("..", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel := filepath.ToSlash(strings.TrimPrefix(p, ".."+string(filepath.Separator)))
		if d.IsDir() {
			switch d.Name() {
			case ".git", "node_modules", "tmp", "bin":
				return filepath.SkipDir
			}
			return nil
		}
		name := d.Name()
		switch {
		case strings.Contains(name, ".test.") || strings.Contains(name, ".spec."):
			t.Errorf("%s: no unit tests; test through tests/", rel)
		case !strings.HasSuffix(name, "_test.go"):
		case name == "export_test.go":
			t.Errorf("%s: no test seams into production code", rel)
		case path.Dir(rel) != "tests" && path.Dir(rel) != "cmd/tj":
			t.Errorf("%s: tests live in tests/ or cmd/tj/", rel)
		case path.Dir(rel) == "cmd/tj":
			f, err := parser.ParseFile(token.NewFileSet(), p, nil, parser.PackageClauseOnly)
			if err != nil {
				return err
			}
			if f.Name.Name != "main_test" {
				t.Errorf("%s: package %s; cmd/tj tests are package main_test and run the built tj", rel, f.Name.Name)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestAgentsRoutesEveryDoc(t *testing.T) {
	t.Parallel()
	tmpl, err := os.ReadFile(filepath.Join("..", "cmd", "tj", "template", "AGENTS.md.tmpl"))
	if err != nil {
		t.Fatal(err)
	}
	var routed []string
	for _, m := range regexp.MustCompile("`([a-z-]+\\.md)`").FindAllSubmatch(tmpl, -1) {
		routed = append(routed, string(m[1]))
	}
	entries, err := os.ReadDir(filepath.Join("..", "docs"))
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
