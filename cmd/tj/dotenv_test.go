package main_test

import (
	"encoding/json/v2"
	"os"
	"path/filepath"
	"testing"
)

const envDumper = `package main

import (
	"encoding/json"
	"os"
)

func main() {
	out := map[string]string{}
	for _, k := range os.Args[2:] {
		if v, ok := os.LookupEnv(k); ok {
			out[k] = v
		}
	}
	data, _ := json.Marshal(out)
	_ = os.WriteFile(os.Args[1], data, 0o644)
}
`

func TestForwardedCommandsGetDotenv(t *testing.T) {
	t.Parallel()
	dir := project(t, map[string]string{"main.go": envDumper, ".env": `
# comment
A=1
export B = two words # trailing comment
C="quoted # not a comment\nnext"
D='single $literal'
E=
SHELL=from .env
`})
	dump := filepath.Join(dir, "env.json")
	env := []string{"SHELL=from the shell", "A", "B", "C", "D", "E", "TJ_UNSET"}
	if out, err := tj(t, dir, env, dump, "A", "B", "C", "D", "E", "SHELL", "TJ_UNSET"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	data, err := os.ReadFile(dump)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]string
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"A":     "1",
		"B":     "two words",
		"C":     "quoted # not a comment\nnext",
		"D":     "single $literal",
		"E":     "",
		"SHELL": "from the shell",
	}
	if len(got) != len(want) {
		t.Errorf("got %q, want %q", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %q, want %q", k, got[k], v)
		}
	}
}

func TestBrokenDotenvStopsBeforeTheApp(t *testing.T) {
	t.Parallel()
	dir := project(t, map[string]string{"main.go": envDumper, ".env": "A=1\nNOEQUALS\n"})
	dump := filepath.Join(dir, "env.json")
	if out, err := tj(t, dir, []string{"A"}, dump, "A"); err == nil {
		t.Fatalf("ran with a broken .env:\n%s", out)
	}
	if _, err := os.Stat(dump); !os.IsNotExist(err) {
		t.Fatalf("the app ran: %v", err)
	}
}
