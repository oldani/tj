package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func goProject(t *testing.T, files map[string]string) {
	t.Helper()
	dir := t.TempDir()
	files["go.mod"] = "module example.com/shop\n\ngo 1.27\n"
	for name, body := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(dir)
}

const mainGo = "package main\n\nfunc main() {}\n"

func TestMainPackages(t *testing.T) {
	goProject(t, map[string]string{
		"main.go":              mainGo,
		"cmd/agents/main.go":   mainGo,
		"cmd/tools/gen/gen.go": mainGo,
		"cmd/shared/shared.go": "package shared\n",
	})
	bins, err := mainPackages()
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, b := range bins {
		got = append(got, b.pkg+" → "+filepath.ToSlash(b.out))
	}
	want := []string{
		"example.com/shop → bin/shop",
		"example.com/shop/cmd/agents → bin/agents",
		"example.com/shop/cmd/tools/gen → bin/gen",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestMainPackagesWithoutCmd(t *testing.T) {
	goProject(t, map[string]string{"main.go": mainGo})
	bins, err := mainPackages()
	if err != nil {
		t.Fatal(err)
	}
	if len(bins) != 1 || filepath.ToSlash(bins[0].out) != "bin/shop" {
		t.Fatalf("got %v, want only bin/shop", bins)
	}
}

func TestMainPackagesNameClash(t *testing.T) {
	goProject(t, map[string]string{
		"main.go":          mainGo,
		"cmd/shop/main.go": mainGo,
	})
	_, err := mainPackages()
	if err == nil || !strings.Contains(err.Error(), "bin/shop") {
		t.Fatalf("err = %v, want a bin/shop clash", err)
	}
}
