package tests

import (
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/oldani/tj/tjtest"
)

var exactBody = []byte(`{"id":9007199254740993,"price":1.10,"items":[{"n":"a"}],"ok":true,"none":null,"obj":{"a":[1,2]}}`)

func exact(path string, want any) func(*tjtest.T) {
	return func(tt *tjtest.T) { tt.Client.Get("/api/exact").AssertJSONPath(path, want) }
}

func invalidPost(tt *tjtest.T) *tjtest.Response {
	return tt.Client.Post("/api/posts", map[string]any{"title": "far too long a title", "password": "a"})
}

var assertionCases = []struct {
	name  string
	check func(*tjtest.T)
	pass  bool
}{
	{"big_int", exact("id", int64(9007199254740993)), true},
	{"big_int_off_by_one", exact("id", int64(9007199254740992)), false},
	{"big_uint_off_by_one", exact("id", uint64(9007199254740994)), false},
	{"decimal", exact("price", 1.1), true},
	{"decimal_as_string", exact("price", "1.10"), false},
	{"array_index", exact("items.0.n", "a"), true},
	{"bool", exact("ok", true), true},
	{"null", exact("none", nil), true},
	{"object", exact("obj", map[string]any{"a": []int{1, 2}}), true},
	{"object_short_array", exact("obj", map[string]any{"a": []int{1}}), false},
	{"missing_index", exact("items.3.n", "a"), false},
	{"missing_key", exact("nope", nil), false},

	{"valid_body", func(tt *tjtest.T) { tt.Client.Get("/api/exact").AssertValid() }, true},
	{"valid_body_with_errors", func(tt *tjtest.T) { invalidPost(tt).AssertValid() }, false},
	{"valid_field", func(tt *tjtest.T) { invalidPost(tt).AssertValid("password") }, true},
	{"valid_field_with_error", func(tt *tjtest.T) { invalidPost(tt).AssertValid("password", "title") }, false},
	{"invalid_fields", func(tt *tjtest.T) { invalidPost(tt).AssertInvalid("title", "author.name") }, true},
	{"invalid_field_without_error", func(tt *tjtest.T) { invalidPost(tt).AssertInvalid("title", "password") }, false},
	{"invalid_without_errors", func(tt *tjtest.T) { tt.Client.Get("/api/exact").AssertInvalid() }, false},
	{"invalid_message", func(tt *tjtest.T) { invalidPost(tt).AssertInvalidMessage("title", "greater than 10 characters") }, true},
	{"invalid_message_mismatch", func(tt *tjtest.T) { invalidPost(tt).AssertInvalidMessage("title", "is required") }, false},

	{"stream_ended", func(tt *tjtest.T) { tt.Client.Stream("/api/feed?n=0").AssertEnded() }, true},
	{"stream_ended_with_events_left", func(tt *tjtest.T) { tt.Client.Stream("/api/feed?n=1").AssertEnded() }, false},
	{"stream_broken_is_not_ended", func(tt *tjtest.T) {
		s := tt.Client.Stream("/api/feed/abort")
		s.Next()
		s.AssertEnded()
	}, false},
	{"stream_not_a_stream", func(tt *tjtest.T) { tt.Client.Stream("/api/exact") }, false},
	{"stream_never_answers", func(tt *tjtest.T) { tt.Client.Stream("/api/feed/slow") }, false},
}

func TestAssertionsFixture(t *testing.T) {
	if os.Getenv("TJ_ASSERTIONS_FIXTURE") == "" {
		t.Skip("run by TestAssertions")
	}
	for _, tc := range assertionCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			tc.check(tjtest.New(t))
		})
	}
}

func TestAssertions(t *testing.T) {
	if testing.Short() {
		t.Skip("the fixture needs Postgres")
	}
	t.Parallel()
	cmd := exec.Command(os.Args[0], "-test.run=^TestAssertionsFixture$", "-test.v", "-test.count=1")
	cmd.Env = append(os.Environ(), "TJ_ASSERTIONS_FIXTURE=1")
	out, _ := cmd.CombinedOutput()
	for _, tc := range assertionCases {
		result := "--- FAIL: TestAssertionsFixture/" + tc.name + " "
		if tc.pass {
			result = "--- PASS: TestAssertionsFixture/" + tc.name + " "
		}
		if !strings.Contains(string(out), result) {
			t.Errorf("want %s", strings.TrimSpace(result))
		}
	}
	if t.Failed() {
		t.Logf("fixture output:\n%s", out)
	}
}
