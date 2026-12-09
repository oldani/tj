package main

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

func envProject(t *testing.T, dotenv string) (dumpFile string) {
	t.Helper()
	dir := t.TempDir()
	for name, src := range map[string]string{"go.mod": "module dumper\n\ngo 1.27\n", "main.go": envDumper, ".env": dotenv} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(dir)
	return filepath.Join(dir, "env.json")
}

func TestForwardedCommandsGetDotenv(t *testing.T) {
	keys := []string{"A", "B", "C", "D", "E", "SHELL", "TJ_UNSET"}
	t.Setenv("SHELL", "from the shell")
	for _, k := range keys[:5] {
		t.Cleanup(func() { os.Unsetenv(k) })
	}
	dump := envProject(t, `
# comment
A=1
export B = two words # trailing comment
C="quoted # not a comment\nnext"
D='single $literal'
E=
SHELL=from .env
`)
	if err := run(append([]string{dump}, keys...)); err != nil {
		t.Fatal(err)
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
	dump := envProject(t, "A=1\nNOEQUALS\n")
	t.Cleanup(func() { os.Unsetenv("A") })
	if err := run([]string{dump, "A"}); err == nil {
		t.Fatal("ran with a broken .env")
	}
	if _, err := os.Stat(dump); !os.IsNotExist(err) {
		t.Fatalf("the app ran: %v", err)
	}
}
