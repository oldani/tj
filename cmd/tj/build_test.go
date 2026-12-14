package main_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const mainGo = "package main\n\nfunc main() {}\n"

func TestBuildMakesABinaryPerMainPackage(t *testing.T) {
	t.Parallel()
	dir := project(t, map[string]string{
		"main.go":              mainGo,
		"cmd/agents/main.go":   mainGo,
		"cmd/tools/gen/gen.go": mainGo,
		"cmd/shared/shared.go": "package shared\n",
	})
	if out, err := tj(t, dir, nil, "build"); err != nil {
		t.Fatalf("tj build: %v\n%s", err, out)
	}
	entries, err := os.ReadDir(filepath.Join(dir, "bin"))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range entries {
		got = append(got, e.Name())
	}
	if strings.Join(got, " ") != "agents gen shop" {
		t.Fatalf("bin/ has %v, want agents, gen and shop", got)
	}
}

func TestBuildWithoutCmd(t *testing.T) {
	t.Parallel()
	dir := project(t, map[string]string{"main.go": mainGo})
	if out, err := tj(t, dir, nil, "build"); err != nil {
		t.Fatalf("tj build: %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(dir, "bin", "shop")); err != nil {
		t.Fatal(err)
	}
}

func TestBuildRefusesBinariesWithTheSameName(t *testing.T) {
	t.Parallel()
	dir := project(t, map[string]string{"main.go": mainGo, "cmd/shop/main.go": mainGo})
	out, err := tj(t, dir, nil, "build")
	if err == nil || !strings.Contains(out, "bin/shop") {
		t.Fatalf("tj build = %v\n%s\nwant a bin/shop clash", err, out)
	}
	if _, err := os.Stat(filepath.Join(dir, "bin")); err == nil {
		t.Fatal("tj build wrote binaries before refusing")
	}
}
