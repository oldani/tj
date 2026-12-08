package tjtest

import "testing"

func TestJSONPathMatchIsExact(t *testing.T) {
	body := []byte(`{"id":9007199254740993,"price":1.10,"items":[{"n":"a"}],"ok":true,"none":null,"obj":{"a":[1,2]}}`)
	for _, tc := range []struct {
		path  string
		want  any
		match bool
	}{
		{"id", int64(9007199254740993), true},
		{"id", int64(9007199254740992), false},
		{"id", uint64(9007199254740994), false},
		{"price", 1.1, true},
		{"price", "1.10", false},
		{"items.0.n", "a", true},
		{"ok", true, true},
		{"none", nil, true},
		{"obj", map[string]any{"a": []int{1, 2}}, true},
		{"obj", map[string]any{"a": []int{1}}, false},
	} {
		mismatch, _, err := jsonPathMatch(body, tc.path, tc.want)
		if err != nil {
			t.Fatalf("%s: %v", tc.path, err)
		}
		if (mismatch == "") != tc.match {
			t.Errorf("%s = %v: match = %v, want %v (got %s)", tc.path, tc.want, mismatch == "", tc.match, mismatch)
		}
	}
	if _, _, err := jsonPathMatch(body, "items.3.n", "a"); err == nil {
		t.Error("missing path matched")
	}
}
