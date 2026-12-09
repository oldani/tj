package tests

import (
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/oldani/tj/tjtest"
)

var exactBody = []byte(`{"id":9007199254740993,"price":1.10,"items":[{"n":"a"}],"ok":true,"none":null,"obj":{"a":[1,2]}}`)

var jsonPathCases = []struct {
	name  string
	path  string
	want  any
	match bool
}{
	{"big_int", "id", int64(9007199254740993), true},
	{"big_int_off_by_one", "id", int64(9007199254740992), false},
	{"big_uint_off_by_one", "id", uint64(9007199254740994), false},
	{"decimal", "price", 1.1, true},
	{"decimal_as_string", "price", "1.10", false},
	{"array_index", "items.0.n", "a", true},
	{"bool", "ok", true, true},
	{"null", "none", nil, true},
	{"object", "obj", map[string]any{"a": []int{1, 2}}, true},
	{"object_short_array", "obj", map[string]any{"a": []int{1}}, false},
	{"missing_index", "items.3.n", "a", false},
	{"missing_key", "nope", nil, false},
}

func TestAssertJSONPathFixture(t *testing.T) {
	if os.Getenv("TJ_JSONPATH_FIXTURE") == "" {
		t.Skip("run by TestAssertJSONPath")
	}
	for _, tc := range jsonPathCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			tjtest.New(t).Client.Get("/api/exact").AssertJSONPath(tc.path, tc.want)
		})
	}
}

func TestAssertJSONPath(t *testing.T) {
	if testing.Short() {
		t.Skip("the fixture needs Postgres")
	}
	t.Parallel()
	cmd := exec.Command(os.Args[0], "-test.run=^TestAssertJSONPathFixture$", "-test.v", "-test.count=1")
	cmd.Env = append(os.Environ(), "TJ_JSONPATH_FIXTURE=1")
	out, _ := cmd.CombinedOutput()
	for _, tc := range jsonPathCases {
		result := "--- FAIL: TestAssertJSONPathFixture/" + tc.name + " "
		if tc.match {
			result = "--- PASS: TestAssertJSONPathFixture/" + tc.name + " "
		}
		if !strings.Contains(string(out), result) {
			t.Errorf("%s = %v: want %s", tc.path, tc.want, strings.TrimSpace(result))
		}
	}
	if t.Failed() {
		t.Logf("fixture output:\n%s", out)
	}
}
